import assert from 'node:assert/strict'
import { after, test } from 'node:test'
import { setImmediate as tick } from 'node:timers/promises'
import { createServer } from 'vite'

const vite = await createServer({
  configFile: false, server: { middlewareMode: true, hmr: false, watch: null },
  optimizeDeps: { noDiscovery: true },
})
after(() => vite.close())
const { uploadFiles } = await vite.ssrLoadModule('/src/api/upload.ts')
const { api } = await vite.ssrLoadModule('/src/api/client.ts')

function setup(t, file = new File(['abcdef'], 'video.mov'), trace = false) {
  const requests = [], states = [], timers = new Map()
  const controller = new AbortController()
  t.mock.method(api, 'initUpload', async () => ({ id: 'abcd1234private', chunk_size: 4, trace }))
  t.mock.method(api, 'uploadProgress', async () => ({ offset: 0, total: file.size }))
  t.mock.method(api, 'completeUpload', async () => 'done')
  t.mock.method(api, 'abortUpload', async () => {})
  globalThis.window = {
    setTimeout(fn, delay) { timers.set(fn, delay); return fn },
    clearTimeout(fn) { timers.delete(fn) },
  }
  const events = []
  if (trace) {
    Object.setPrototypeOf(window, new EventTarget())
    globalThis.document = Object.assign(new EventTarget(), { visibilityState: 'visible' })
    Object.defineProperty(navigator, 'sendBeacon', { configurable: true, value(path, body) {
      events.push(JSON.parse(body))
      return true
    } })
    t.after(() => { delete globalThis.document; delete navigator.sendBeacon })
  }
  globalThis.XMLHttpRequest = class {
    upload = {}
    readyState = 1
    status = 0
    open(method) { assert.equal(method, 'PUT') }
    setRequestHeader(name, value) { if (name === 'Upload-Offset') this.offset = Number(value) }
    send(data) { this.data = data; requests.push(this) }
    abort() { this.aborted = true; this.onabort?.(); this.onloadend?.() }
    headers(offset, status = 200, length = 12) {
      this.status = status
      this.responseText = ''
      this.getResponseHeader = name => {
        if (name === 'Upload-Offset') return offset === null ? null : String(offset)
        return name === 'Content-Length' && length !== null ? String(length) : null
      }
      this.readyState = 2
      this.onreadystatechange?.()
    }
    loading(text) {
      this.responseText = text
      this.readyState = 3
      this.onreadystatechange?.()
    }
    confirm(offset, status = 204, body = { offset }) {
      this.headers(offset, status)
      this.responseText = status === 200 ? JSON.stringify(body) : ''
      this.readyState = 4
      this.onload()
      this.onloadend?.()
    }
  }
  t.after(() => {
    delete globalThis.window
    delete globalThis.XMLHttpRequest
    assert.equal(timers.size, 0)
  })
  async function advance(ms) {
    const entry = [...timers].find(([, delay]) => delay === ms)
    assert.ok(entry, 'expected timer ' + ms)
    timers.delete(entry[0])
    entry[0]()
    await tick()
  }
  const result = uploadFiles({}, [file], controller.signal, state => states.push(state))
  return { requests, states, result, controller, advance, events, timers }
}

test('sends one ArrayBuffer at a time and waits for the correct offset', async t => {
  const file = new File(['abcdef'], 'video.mov')
  t.mock.method(file, 'slice')
  const { requests, states, result, advance } = setup(t, file)
  await tick()
  const first = requests[0]
  assert.ok(first.data instanceof ArrayBuffer)
  assert.equal(new TextDecoder().decode(first.data), 'abcd')
  first.upload.onprogress({ loaded: 2 })
  assert.equal(states.at(-1).phase, 'sending')
  first.upload.onload()
  assert.equal(states.at(-1).phase, 'confirming')
  assert.equal(file.slice.mock.callCount(), 1)
  await advance(12_000)
  assert.equal(first.aborted, true)
  assert.equal(states.at(-1).retry, 1)
  await advance(350)
  assert.equal(requests[1].offset, 0)
  assert.equal(requests[1].data, first.data)
  requests[1].confirm(3)
  await tick()
  await advance(700)
  assert.equal(requests[2].offset, 0)
  assert.equal(file.slice.mock.callCount(), 1)
  requests[2].confirm(4)
  await tick()
  assert.equal(requests[3].offset, 4)
  assert.equal(new TextDecoder().decode(requests[3].data), 'ef')
  requests[3].confirm(6)
  assert.equal(await result, 'done')
  assert.equal(states.at(-1).phase, 'saving')
  assert.equal(states.at(-1).sent, 6)
  assert.equal(api.completeUpload.mock.callCount(), 1)
})

test('no upload progress stops after two retries and aborts staging', async t => {
  const { result, requests, advance } = setup(t)
  const failure = assert.rejects(result, /分片发送超时/)
  await tick()
  for (const delay of [20_000, 350, 20_000, 700, 20_000]) await advance(delay)
  await failure
  assert.deepEqual(requests.map(r => r.offset), [0, 0, 0])
  assert.ok(requests.every(r => r.aborted))
  assert.equal(api.abortUpload.mock.callCount(), 1)
  assert.equal(api.completeUpload.mock.callCount(), 0)
})

test('cancel while waiting for server confirmation never retries', async t => {
  const { result, requests, controller } = setup(t)
  await tick()
  requests[0].upload.onload()
  controller.abort()
  await assert.rejects(result, { name: 'AbortError' })
  assert.equal(requests.length, 1)
  assert.equal(requests[0].aborted, true)
  assert.equal(api.abortUpload.mock.callCount(), 1)
})

test('stalled file read times out without another read or PUT', async t => {
  const file = { size: 1, slice: t.mock.fn(() => ({ arrayBuffer: () => new Promise(() => {}) })) }
  const { result, requests, advance } = setup(t, file)
  const failure = assert.rejects(result, /文件读取超时/)
  await tick()
  await advance(30_000)
  await failure
  assert.equal(file.slice.mock.callCount(), 1)
  assert.equal(requests.length, 0)
  assert.equal(api.abortUpload.mock.callCount(), 1)
})

test('preview traces ordered phases, visibility, timeout and a same-offset retry', async t => {
  const { result, requests, events, states, advance } = setup(t, undefined, true)
  await tick()
  requests[0].upload.onprogress({ loaded: 4, total: 4 })
  requests[0].upload.onload()
  document.dispatchEvent(new Event('visibilitychange'))
  window.dispatchEvent(new Event('pagehide'))
  await advance(12_000)
  assert.match(states.at(-1).diagnostic.reason, /确认超时/)
  await advance(350)
  requests[1].confirm(4)
  await tick()
  assert.equal(states.at(-1).diagnostic.number, 2)
  requests[2].confirm(6)
  assert.equal(await result, 'done')
  window.dispatchEvent(new Event('pagehide'))
  assert.deepEqual(events.map(e => e.phase), [
    'upload_start', 'chunk_read_start', 'chunk_read_done', 'chunk_xhr_open_send',
    'chunk_xhr_upload_progress_end', 'visibilitychange', 'pagehide', 'chunk_xhr_timeout', 'chunk_xhr_abort',
    'chunk_xhr_loadend', 'progress_start', 'progress_done', 'retry', 'chunk_xhr_open_send',
    'chunk_xhr_headers_received', 'chunk_xhr_onload', 'chunk_xhr_loadend',
    'chunk_read_start', 'chunk_read_done', 'chunk_xhr_open_send', 'chunk_xhr_headers_received',
    'chunk_xhr_onload', 'chunk_xhr_loadend', 'complete_start', 'complete_done',
  ])
  assert.equal(events[0].chunks, 2)
  assert.equal(events[7].detail, 'confirm')
  assert.equal(events[7].readyState, 1)
  assert.equal(events[7].status, 0)
  assert.equal(events[0].version, 4)
  assert.equal(events.find(e => e.phase === 'chunk_xhr_onload').ack, 4)
  assert.equal(events.find(e => e.chunkIndex === 1).offset, 4)
  assert.ok(events.every((e, i) => e.seq === i + 1 && e.uploadId === 'abcd1234'))
  assert.ok(!JSON.stringify(events).includes('video.mov'))
})

test('preview emits read timeout after 12s and no PUT', async t => {
  const file = { size: 1, slice: () => ({ arrayBuffer: () => new Promise(() => {}) }) }
  const { result, requests, events, advance } = setup(t, file, true)
  const failure = assert.rejects(result, /文件读取超时/)
  await tick()
  await advance(12_000)
  await failure
  assert.equal(requests.length, 0)
  assert.deepEqual(events.map(e => e.phase), ['upload_start', 'chunk_read_start', 'chunk_read_timeout', 'upload_failed'])
})

test('lost first and final acknowledgements use per-file progress without resending', async t => {
  const { result, requests, states, advance, events } = setup(t, undefined, true)
  api.uploadProgress.mock.mockImplementationOnce(async () => ({ offset: 4, total: 6 }))
  api.uploadProgress.mock.mockImplementationOnce(async () => ({ offset: 6, total: 6 }), 1)
  await tick()
  for (let i = 0; i < 2; i++) {
    requests[i].upload.onload()
    await advance(12_000)
  }
  assert.equal(await result, 'done')
  assert.deepEqual(requests.map(r => r.offset), [0, 4])
  assert.deepEqual(api.uploadProgress.mock.calls.map(c => c.arguments.slice(0, 2)),
    [['abcd1234private', 0], ['abcd1234private', 0]])
  assert.equal(states.filter(s => s.phase === 'checking').length, 2)
  assert.deepEqual(events.filter(e => e.phase === 'progress_done').map(e => e.ack), [4, 6])
  assert.equal(api.completeUpload.mock.callCount(), 1)
})

test('progress query timeout retries the probe only, then accepts a 200 JSON confirmation', async t => {
  const { result, requests, advance } = setup(t)
  api.uploadProgress.mock.mockImplementationOnce(() => new Promise(() => {}))
  api.uploadProgress.mock.mockImplementationOnce(async () => ({ offset: 4, total: 6 }), 1)
  await tick()
  requests[0].upload.onload()
  for (const delay of [12_000, 5_000, 350]) await advance(delay)
  assert.deepEqual(requests.map(r => r.offset), [0, 4])
  assert.equal(api.uploadProgress.mock.callCount(), 2)
  requests[1].confirm(6, 200)
  assert.equal(await result, 'done')
})

test('200 JSON body and header must agree before advancing', async t => {
  const { requests, result, advance } = setup(t)
  await tick()
  requests[0].confirm(4, 200, { offset: 3 })
  await tick()
  await advance(350)
  requests[1].confirm(3, 200, { offset: 4 })
  await tick()
  await advance(700)
  requests[2].confirm(4, 200)
  await tick()
  assert.deepEqual(requests.map(r => r.offset), [0, 0, 0, 4])
  requests[3].confirm(6, 200)
  assert.equal(await result, 'done')
})

test('unexpected offset or file size cannot skip bytes', async t => {
  for (const probe of [{ offset: 6, total: 6 }, { offset: 4, total: 7 }]) {
    await t.test(JSON.stringify(probe), async t => {
      const { result, requests, advance } = setup(t)
      api.uploadProgress.mock.mockImplementationOnce(async () => probe)
      const failure = assert.rejects(result, /上传进度与当前文件不匹配/)
      await tick()
      requests[0].upload.onload()
      await advance(12_000)
      await failure
      assert.equal(requests.length, 1)
      assert.equal(api.completeUpload.mock.callCount(), 0)
    })
  }
})

test('cancel during the progress check aborts the GET without another PUT', async t => {
  const { result, requests, controller, advance } = setup(t)
  api.uploadProgress.mock.mockImplementationOnce(() => new Promise(() => {}))
  await tick()
  requests[0].upload.onload()
  await advance(12_000)
  controller.abort()
  await assert.rejects(result, { name: 'AbortError' })
  assert.equal(api.uploadProgress.mock.calls[0].arguments[2].aborted, true)
  assert.equal(requests.length, 1)
  assert.equal(api.abortUpload.mock.callCount(), 1)
})

test('late loadend still identifies the completed chunk', async t => {
  const { requests, events, result } = setup(t, undefined, true)
  await tick()
  const first = requests[0]
  const loadend = first.onloadend
  first.onloadend = null
  first.confirm(4, 200)
  await tick()
  assert.equal(requests[1].offset, 4)
  loadend()
  assert.equal(events.at(-1).phase, 'chunk_xhr_loadend')
  assert.equal(events.at(-1).chunkIndex, 0)
  assert.equal(events.at(-1).offset, 0)
  requests[1].confirm(6, 200)
  assert.equal(await result, 'done')
})

test('a complete stalled 200 advances once on the next turn for each chunk', async t => {
  const { result, requests, advance, events, timers } = setup(t, undefined, true)
  await tick()
  for (const [index, offset] of [4, 6].entries()) {
    const xhr = requests[index]
    xhr.upload.onload()
    xhr.headers(offset)
    xhr.loading('{"offset":')
    assert.deepEqual([...timers.values()], [12_000])
    xhr.loading(JSON.stringify({ offset }))
    xhr.loading(JSON.stringify({ offset }))
    assert.deepEqual([...timers.values()], [12_000, 0])
    assert.equal(requests.length, index + 1)
    await advance(0)
    assert.equal(xhr.aborted, true)
    assert.equal(xhr.onload, null)
  }
  assert.deepEqual(requests.map(r => r.offset), [0, 4])
  assert.equal(await result, 'done')
  assert.equal(api.uploadProgress.mock.callCount(), 0)
  assert.equal(api.completeUpload.mock.callCount(), 1)
  assert.deepEqual(events.filter(e => e.phase === 'fast_confirm').map(e =>
    [e.readyState, e.ack, e.responseLength]), [[3, 4, 12], [3, 6, 12]])
  assert.equal(events.find(e => e.phase === 'chunk_xhr_headers_received').ack, 4)
  assert.ok(!events.some(e => ['retry', 'chunk_xhr_abort', 'chunk_xhr_timeout'].includes(e.phase)))
})

test('normal onload cancels the pending confirmation', async t => {
  const { result, requests, events, timers } = setup(t, new File(['xyz'], 'tiny.bin'), true)
  await tick()
  const xhr = requests[0]
  xhr.headers(3)
  xhr.loading('{"offset":3}')
  xhr.readyState = 4
  xhr.onload()
  xhr.onloadend()
  assert.equal(await result, 'done')
  assert.equal(timers.size, 0)
  assert.equal(xhr.aborted, undefined)
  assert.ok(events.some(e => e.phase === 'chunk_xhr_onload' && e.ack === 3))
  assert.ok(!events.some(e => e.phase === 'fast_confirm'))
})

test('DONE before the next tick waits for load without aborting', async t => {
  const { result, requests, advance } = setup(t, new File(['x'], 'x'))
  await tick()
  const xhr = requests[0]
  xhr.headers(1)
  xhr.loading('{"offset":1}')
  xhr.readyState = 4
  await advance(0)
  assert.equal(api.completeUpload.mock.callCount(), 0)
  assert.equal(xhr.aborted, undefined)
  xhr.onload()
  assert.equal(await result, 'done')
})

test('without tracing a complete UTF-8 response can fast confirm', async t => {
  const { result, requests, advance } = setup(t, new File(['x'], 'x'))
  await tick()
  const body = '{"offset":1,"note":"已存"}'
  requests[0].headers(1, 200, Buffer.byteLength(body))
  requests[0].loading(body)
  await advance(0)
  assert.equal(await result, 'done')
  assert.equal(api.uploadProgress.mock.callCount(), 0)
})

test('incomplete or conflicting replies require the progress probe', async t => {
  const valid = '{"offset":4}'
  for (const [status, header, body, length] of [
    [200, 4, '{"offset":3}'], [200, 3, valid], [500, 4, valid], [200, '04', valid],
    [200, null, valid], [200, 4, valid, null], [200, 4, valid, 13], [200, 4, valid, 11],
    [200, 4, '{"offset":x}'], [200, 4, '{"offset":'], [200, 4, null],
  ]) {
    await t.test(JSON.stringify([status, header, body, length]), async t => {
      const { requests, advance, result, timers } = setup(t, new File(['abcd'], 'x'))
      api.uploadProgress.mock.mockImplementationOnce(async () => ({ offset: 4, total: 4 }))
      await tick()
      const xhr = requests[0]
      xhr.upload.onload()
      xhr.headers(header, status, length)
      if (body !== null) xhr.loading(body)
      assert.deepEqual([...timers.values()], [12_000])
      assert.equal(xhr.aborted, undefined)
      assert.equal(api.completeUpload.mock.callCount(), 0)
      await advance(12_000)
      assert.equal(api.uploadProgress.mock.callCount(), 1)
      assert.equal(await result, 'done')
    })
  }
})

test('cancelling a pending fast confirmation prevents late completion', async t => {
  const { result, requests, controller, events } = setup(t, undefined, true)
  await tick()
  requests[0].headers(4)
  requests[0].loading('{"offset":4}')
  controller.abort()
  await assert.rejects(result, { name: 'AbortError' })
  assert.equal(requests.length, 1)
  assert.ok(!events.some(e => e.phase === 'fast_confirm'))
})
