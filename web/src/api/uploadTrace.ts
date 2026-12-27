type Phase = 'upload_start' | 'chunk_read_start' | 'chunk_read_done' | 'chunk_read_timeout' | 'chunk_read_error'
  | 'chunk_xhr_open_send' | 'chunk_xhr_upload_progress_end' | 'chunk_xhr_headers_received' | 'chunk_xhr_onload'
  | 'chunk_xhr_loading' | 'fast_confirm'
  | 'chunk_xhr_error' | 'chunk_xhr_timeout' | 'chunk_xhr_abort' | 'chunk_xhr_loadend'
  | 'progress_start' | 'progress_done' | 'progress_error' | 'visibilitychange' | 'pagehide'
  | 'retry' | 'complete_start' | 'complete_done' | 'upload_failed' | 'upload_cancelled'

type Detail = 'read' | 'send' | 'confirm' | 'cancel' | 'network' | 'offset' | 'http' | 'save' | 'timeout' | 'abort'
type Fields = { detail?: Detail; durationMs?: number; status?: number; ack?: number; readyState?: number; responseLength?: number }

const endpoint = '/api/debug/upload-trace'
export const traceVersion = 4

export function startUploadTrace(id: string, files: File[], chunks: number, started: number) {
  const meta = {
    uploadId: id.slice(0, 8), version: traceVersion, chunks, bytes: files.reduce((n, f) => n + f.size, 0),
    mime: files.length === 1 ? files[0].type : 'multiple',
    chunkIndex: -1, fileIndex: -1, offset: 0, attempt: 0,
  }
  let seq = 0
  function emit(phase: Phase, fields: Fields = {}) {
    try {
      const body = JSON.stringify({
        ...meta, phase, seq: ++seq, elapsedMs: Math.round(performance.now() - started),
        visibilityState: document.visibilityState, ...fields,
      })
      if (!navigator.sendBeacon?.(endpoint, body)) {
        void fetch(endpoint, { method: 'POST', body, keepalive: true }).catch(() => {})
      }
    } catch { /* Diagnostics must never interrupt the upload. */ }
  }
  const visibility = () => emit('visibilitychange')
  const hide = () => emit('pagehide')
  document.addEventListener('visibilitychange', visibility)
  window.addEventListener('pagehide', hide)
  emit('upload_start')
  return {
    meta, emit,
    close() {
      document.removeEventListener('visibilitychange', visibility)
      window.removeEventListener('pagehide', hide)
    },
  }
}

export type UploadTrace = ReturnType<typeof startUploadTrace>
