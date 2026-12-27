import type { Draft, Message } from '../types'
import { api, ApiError } from './client'
import { startUploadTrace, type UploadTrace } from './uploadTrace'

export interface UploadProgress {
  sent: number
  total: number
  bytesPerSecond: number
  phase: 'starting' | 'reading' | 'sending' | 'confirming' | 'checking' | 'saving' | 'failed'
  retry: number
  diagnostic?: { number: number; count: number; recent: string; reason: string }
}

const diagnosticTimeout = 12_000
const confirmationTimeout = 12_000
const maxRetries = 2

async function withDeadline<T>(
  signal: AbortSignal, ms: number, message: string, run: (signal: AbortSignal) => Promise<T>,
) {
  signal.throwIfAborted()
  const controller = new AbortController()
  const cancel = () => controller.abort(signal.reason)
  signal.addEventListener('abort', cancel, { once: true })
  const timer = window.setTimeout(() => controller.abort(new Error(message)), ms)
  // A Blob read doesn't take an AbortSignal. Stop waiting but never retry a pending read.
  const stopped = new Promise<never>((_, reject) => {
    controller.signal.addEventListener('abort', () => reject(controller.signal.reason), { once: true })
  })
  try {
    return await Promise.race([run(controller.signal), stopped])
  } finally {
    window.clearTimeout(timer)
    signal.removeEventListener('abort', cancel)
  }
}

function headerOffset(xhr: XMLHttpRequest) {
  const header = xhr.getResponseHeader('Upload-Offset')
  return header && /^(0|[1-9]\d{0,14})$/.test(header) ? Number(header) : -1
}

function confirmedOffset(xhr: XMLHttpRequest) {
  if (xhr.status === 204) return headerOffset(xhr)
  const header = xhr.getResponseHeader('Upload-Offset')
  try {
    const offset = JSON.parse(xhr.responseText)?.offset
    if (typeof offset === 'number' && Number.isSafeInteger(offset) &&
      (header === null || header === String(offset))) return offset
  } catch { /* A malformed acknowledgement cannot advance the upload. */ }
  return -1
}

// Some iOS uploads stay in LOADING even with the full reply. Require both
// post-Sync offsets and the exact byte count before bypassing onload.
function canFastConfirm(xhr: XMLHttpRequest, expected: number) {
  return xhr.readyState === 3 && xhr.status === 200 &&
    xhr.getResponseHeader('Upload-Offset') === String(expected) &&
    xhr.getResponseHeader('Content-Length') === String(new TextEncoder().encode(xhr.responseText).byteLength) &&
    confirmedOffset(xhr) === expected
}

function chunk(
  path: string, offset: number, data: ArrayBuffer, signal: AbortSignal, trace: UploadTrace | undefined,
  progress: (bytes: number, recent?: string) => void,
) {
  return new Promise<'confirmed' | 'check'>((resolve, reject) => {
    signal.throwIfAborted()
    const xhr = new XMLHttpRequest()
    const expected = offset + data.byteLength
    const start = performance.now()
    const duration = () => Math.round(performance.now() - start)
    const snapshot = () => ({ readyState: xhr.readyState, status: xhr.status, durationMs: duration() })
    const responseInfo = () => ({ ...snapshot(), ack: headerOffset(xhr), responseLength: xhr.responseText.length })
    // loadend may run after the next chunk's microtasks. Keep the original metadata.
    if (trace) {
      const meta = { ...trace.meta }
      xhr.onloadend = () => trace.emit('chunk_xhr_loadend', { ...meta, ...snapshot() })
    }
    let sent = 0
    let timer: number
    let pendingConfirm: number | undefined
    const cleanup = () => {
      window.clearTimeout(timer)
      window.clearTimeout(pendingConfirm)
      signal.removeEventListener('abort', cancel)
      xhr.onreadystatechange = null
      xhr.upload.onprogress = xhr.upload.onload = null
      xhr.onload = xhr.onabort = xhr.onerror = xhr.ontimeout = null
    }
    const fail = (error: unknown) => {
      cleanup()
      reject(error)
    }
    const cancel = () => {
      trace?.emit('chunk_xhr_abort', { detail: 'cancel', durationMs: duration() })
      fail(signal.reason)
      xhr.abort()
    }
    const timeout = () => {
      const confirming = sent === data.byteLength
      trace?.emit('chunk_xhr_timeout', { detail: confirming ? 'confirm' : 'send', ...snapshot() })
      trace?.emit('chunk_xhr_abort', { detail: 'timeout' })
      if (confirming) {
        cleanup()
        resolve('check')
      } else {
        fail(new ApiError(0, '分片发送超时'))
      }
      xhr.abort()
    }
    const watch = () => {
      window.clearTimeout(timer)
      const delay = sent === data.byteLength ? confirmationTimeout : (trace ? diagnosticTimeout : 20_000)
      timer = window.setTimeout(timeout, delay)
    }
    const advance = (bytes: number) => {
      if (bytes <= sent) return
      sent = Math.min(bytes, data.byteLength)
      watch()
      if (sent === data.byteLength) {
        trace?.emit('chunk_xhr_upload_progress_end', { durationMs: duration() })
        progress(sent, '发送耗时 ' + duration() + ' ms')
      } else {
        progress(sent)
      }
    }
    xhr.upload.onprogress = event => advance(event.loaded)
    xhr.upload.onload = () => advance(data.byteLength)
    xhr.onreadystatechange = () => {
      if (xhr.readyState !== 2 && xhr.readyState !== 3) return
      if (xhr.readyState === 2) {
        trace?.emit('chunk_xhr_headers_received', responseInfo())
        progress(sent, '收到响应头 ' + xhr.status + ' · ' + duration() + ' ms')
      } else {
        trace?.emit('chunk_xhr_loading', responseInfo())
      }
      if (pendingConfirm !== undefined || !canFastConfirm(xhr, expected)) return
      // Let a normal DONE/load finish first. Partial replies keep the progress probe timeout.
      pendingConfirm = window.setTimeout(() => {
        pendingConfirm = undefined
        if (!canFastConfirm(xhr, expected)) return
        trace?.emit('fast_confirm', responseInfo())
        cleanup()
        xhr.abort()
        resolve('confirmed')
      }, 0)
    }
    xhr.onload = () => {
      const ack = confirmedOffset(xhr)
      trace?.emit('chunk_xhr_onload', { ...responseInfo(), ack })
      if (xhr.status === 200 || xhr.status === 204) {
        if (ack !== expected) {
          trace?.emit('chunk_xhr_error', { detail: 'offset', status: xhr.status })
          fail(new ApiError(0, '服务器确认的分片位置不匹配'))
          return
        }
        cleanup()
        resolve('confirmed')
        return
      }
      trace?.emit('chunk_xhr_error', { detail: 'http', status: xhr.status })
      let message = '分片上传失败'
      try { message = JSON.parse(xhr.responseText).error ?? message } catch { /* Use default. */ }
      fail(new ApiError(xhr.status, message))
    }
    xhr.onerror = () => {
      trace?.emit('chunk_xhr_error', { detail: 'network', durationMs: duration() })
      fail(new ApiError(0, '上传连接中断'))
    }
    xhr.onabort = () => {
      trace?.emit('chunk_xhr_abort', { detail: 'abort', durationMs: duration() })
      fail(new ApiError(0, '分片发送被中止'))
    }
    xhr.ontimeout = timeout
    try {
      xhr.open('PUT', path)
      xhr.setRequestHeader('Upload-Offset', String(offset))
      xhr.setRequestHeader('Content-Type', 'application/octet-stream')
      xhr.timeout = 180_000 // Absolute cap below the server's 190s request read deadline.
      signal.addEventListener('abort', cancel, { once: true })
      watch()
      trace?.emit('chunk_xhr_open_send')
      xhr.send(data)
    } catch (error) {
      trace?.emit('chunk_xhr_error', { detail: 'send', durationMs: duration() })
      fail(error)
    }
  })
}

async function checkProgress(
  id: string, file: number, total: number, offset: number, end: number,
  signal: AbortSignal, trace: UploadTrace | undefined,
) {
  trace?.emit('progress_start')
  const start = performance.now()
  const duration = () => Math.round(performance.now() - start)
  try {
    const result = await withDeadline(signal, 5_000, '查询上传进度超时', s => api.uploadProgress(id, file, s))
    if (result?.total !== total || (result.offset !== offset && result.offset !== end)) {
      throw new ApiError(409, '服务器上传进度与当前文件不匹配')
    }
    trace?.emit('progress_done', { ack: result.offset, durationMs: duration() })
    return result.offset === end
  } catch (error) {
    trace?.emit('progress_error', { durationMs: duration(), status: error instanceof ApiError ? error.status : 0 })
    signal.throwIfAborted()
    if (error instanceof ApiError) throw error
    throw new ApiError(0, '无法查询上传进度')
  }
}

async function retry<T>(
  signal: AbortSignal, action: (attempt: number) => Promise<T>, onRetry: (attempt: number, reason: string) => void,
): Promise<T> {
  for (let attempt = 0; ; attempt++) {
    signal.throwIfAborted()
    try {
      return await action(attempt)
    } catch (error) {
      signal.throwIfAborted()
      const transient = error instanceof TypeError ||
        (error instanceof ApiError && [0, 408, 429, 500, 502, 503, 504].includes(error.status))
      if (attempt >= maxRetries || !transient) throw error
      onRetry(attempt + 1, error instanceof ApiError ? error.message : '网络连接异常')
      await new Promise(resolve => window.setTimeout(resolve, 350 * 2 ** attempt))
    }
  }
}

export async function uploadFiles(
  draft: Draft, files: File[], signal: AbortSignal, progress: (value: UploadProgress) => void,
): Promise<Message> {
  const total = files.reduce((size, file) => size + file.size, 0)
  const upload = await withDeadline(signal, 30_000, '准备上传超时，请检查网络后重试',
    s => api.initUpload(draft, files, s))
  const start = performance.now()
  const count = files.reduce((n, file) => n + Math.ceil(file.size / upload.chunk_size), 0)
  const trace = upload.trace ? startUploadTrace(upload.id, files, count, start) : undefined
  let completed = 0
  let number = 0
  let recent = ''
  let reason = ''
  let sampleTime = start
  let sampleBytes = 0
  let bytesPerSecond = 0
  const report = (phase: UploadProgress['phase'], attempt = 0, sent = completed) => {
    const now = performance.now()
    const elapsed = now - sampleTime
    if (sent < sampleBytes || phase === 'checking') {
      sampleTime = now
      sampleBytes = sent
      bytesPerSecond = 0
    } else if (elapsed >= 250 || (!bytesPerSecond && elapsed >= 50 && sent > sampleBytes)) {
      const rate = (sent - sampleBytes) * 1000 / elapsed
      bytesPerSecond = bytesPerSecond && elapsed < 1000 ? (bytesPerSecond + rate) / 2 : rate
      sampleTime = now
      sampleBytes = sent
    }
    progress({
      sent, total, bytesPerSecond, phase, retry: attempt,
      diagnostic: trace ? { number, count, recent, reason } : undefined,
    })
  }
  try {
    for (const [index, file] of files.entries()) {
      const path = '/api/uploads/' + upload.id + '/chunk/' + index
      for (let offset = 0; offset < file.size; offset += upload.chunk_size) {
        number++
        reason = ''
        if (trace) Object.assign(trace.meta, { fileIndex: index, offset, chunkIndex: number - 1, attempt: 0 })
        report('reading')
        const readStart = performance.now()
        trace?.emit('chunk_read_start')
        const readTimeout = '文件读取超时，请确认文件已下载到本机后重试'
        let data: ArrayBuffer
        try {
          // Read a single slice and reuse those bytes until the server confirms it.
          const blob = file.slice(offset, offset + upload.chunk_size)
          data = await withDeadline(signal, trace ? diagnosticTimeout : 30_000, readTimeout, () => blob.arrayBuffer())
          if (data.byteLength !== blob.size) throw new Error('文件读取不完整，请重新选择文件')
        } catch (error) {
          const timedOut = error instanceof Error && error.message === readTimeout
          trace?.emit(timedOut ? 'chunk_read_timeout' : 'chunk_read_error', {
            detail: signal.aborted ? 'cancel' : 'read', durationMs: Math.round(performance.now() - readStart),
          })
          if (!signal.aborted && !timedOut && trace) throw new Error('文件读取失败，请重新选择文件')
          throw error
        }
        const durationMs = Math.round(performance.now() - readStart)
        trace?.emit('chunk_read_done', { durationMs })
        recent = '读取耗时 ' + durationMs + ' ms'
        report('sending')
        // A failed probe retries the GET, never the PUT, until the offset is known.
        let checking = false
        await retry(signal, async attempt => {
          const sentAt = performance.now()
          if (!checking) {
            const result = await chunk(path, offset, data, signal, trace, (sent, detail) => {
              if (detail) recent = detail
              report(sent === data.byteLength ? 'confirming' : 'sending', attempt, completed + sent)
            })
            checking = result === 'check'
          }
          if (checking) {
            reason = '等待服务器确认超时'
            report('checking', attempt, completed + data.byteLength)
            const stored = await checkProgress(upload.id, index, file.size, offset, offset + data.byteLength, signal, trace)
            if (!stored) {
              checking = false
              throw new ApiError(0, '确认超时，服务器尚未保存此片')
            }
            reason = ''
          }
          recent = '上片已确认 · ' + Math.round(performance.now() - sentAt) + ' ms'
        }, (attempt, error) => {
          reason = error
          if (trace) trace.meta.attempt = attempt
          trace?.emit('retry')
          report(checking ? 'checking' : 'sending', attempt, checking ? completed + data.byteLength : completed)
        })
        completed += data.byteLength
      }
    }
    signal.throwIfAborted()
    reason = ''
    report('saving')
    const result = await retry(signal, attempt => {
      if (trace) trace.meta.attempt = attempt
      trace?.emit('complete_start')
      return withDeadline(signal, 90_000, '保存超时，请先检查消息列表', s => api.completeUpload(upload.id, s))
    }, (attempt, error) => {
      reason = error
      trace?.emit('retry', { detail: 'save' })
      report('saving', attempt)
    })
    trace?.emit('complete_done')
    return result
  } catch (error) {
    trace?.emit(signal.aborted ? 'upload_cancelled' : 'upload_failed')
    void api.abortUpload(upload.id).catch(() => {})
    throw error
  } finally {
    trace?.close()
  }
}
