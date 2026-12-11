import type { Draft, Message } from '../types'
import { api, ApiError } from './client'

export interface UploadProgress {
  sent: number
  total: number
  bytesPerSecond: number
  finishing: boolean
}

function chunk(path: string, offset: number, data: Blob, signal: AbortSignal, progress: (bytes: number) => void) {
  return new Promise<void>((resolve, reject) => {
    signal.throwIfAborted()
    const xhr = new XMLHttpRequest()
    const abort = () => xhr.abort()
    const cleanup = () => signal.removeEventListener('abort', abort)
    xhr.upload.onprogress = event => progress(event.loaded)
    xhr.onload = () => {
      cleanup()
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve()
        return
      }
      let message = '分片上传失败'
      try { message = JSON.parse(xhr.responseText).error ?? message } catch { /* Use default. */ }
      reject(new ApiError(xhr.status, message))
    }
    xhr.onerror = xhr.ontimeout = () => {
      cleanup()
      reject(new ApiError(0, '上传连接中断'))
    }
    xhr.onabort = () => {
      cleanup()
      reject(signal.reason)
    }
    xhr.open('PUT', path)
    xhr.timeout = 180_000
    xhr.setRequestHeader('Upload-Offset', String(offset))
    xhr.setRequestHeader('Content-Type', 'application/octet-stream')
    signal.addEventListener('abort', abort, { once: true })
    xhr.send(data)
  })
}

async function retry<T>(signal: AbortSignal, action: () => Promise<T>): Promise<T> {
  for (let attempt = 0; ; attempt++) {
    signal.throwIfAborted()
    try {
      return await action()
    } catch (error) {
      signal.throwIfAborted()
      const transient = error instanceof TypeError ||
        (error instanceof ApiError && [0, 408, 429, 500, 502, 503, 504].includes(error.status))
      if (attempt >= 2 || !transient) throw error
      await new Promise(resolve => window.setTimeout(resolve, 350 * 2 ** attempt))
    }
  }
}

export async function uploadFiles(
  draft: Draft, files: File[], signal: AbortSignal, progress: (value: UploadProgress) => void,
): Promise<Message> {
  const total = files.reduce((size, file) => size + file.size, 0)
  const upload = await api.initUpload(draft, files, signal)
  const start = performance.now()
  let completed = 0
  const report = (sent: number, finishing = false) => progress({
    sent, total, bytesPerSecond: sent * 1000 / Math.max(1, performance.now() - start), finishing,
  })
  try {
    for (const [index, file] of files.entries()) {
      for (let offset = 0; offset < file.size; offset += upload.chunk_size) {
        const data = file.slice(offset, offset + upload.chunk_size)
        const path = '/api/uploads/' + upload.id + '/chunk/' + index
        await retry(signal, () => chunk(path, offset, data, signal, sent => report(completed + sent)))
        completed += data.size
        report(completed)
      }
    }
    signal.throwIfAborted()
    report(total, true)
    return await retry(signal, () => api.completeUpload(upload.id, signal))
  } catch (error) {
    void api.abortUpload(upload.id).catch(() => {})
    throw error
  }
}
