import type { Attachment, Draft, Filter, Message, ServerInfo } from '../types'

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message)
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch('/api' + path, init)
  if (!response.ok) {
    const body = await response.json().catch(() => null)
    throw new ApiError(response.status, body?.error ?? '请求失败，请稍后再试')
  }
  return response.status === 204 ? undefined as T : response.json()
}

function json(method: string, body: unknown, signal?: AbortSignal): RequestInit {
  return { method, body: JSON.stringify(body), signal, headers: { 'Content-Type': 'application/json' } }
}

export const api = {
  info: (signal?: AbortSignal) => request<ServerInfo>('/info', { signal }),
  login: (pin: string) => request<void>('/auth', json('POST', { pin })),
  list: (filter: Filter, query: string, signal: AbortSignal) =>
    request<Message[]>('/messages?' + new URLSearchParams({ kind: filter, q: query }), { signal }),
  send: (draft: Draft) => request<Message>('/messages', json('POST', draft)),
  pin: (id: string, pinned: boolean) => request<Message>('/messages/' + id, json('PATCH', { pinned })),
  remove: (id: string) => request<void>('/messages/' + id, { method: 'DELETE' }),
  initUpload: (draft: Draft, files: File[], signal: AbortSignal) =>
    request<{ id: string; chunk_size: number; trace?: boolean }>('/uploads/init', json('POST', {
      ...draft,
      files: files.map(file => ({ filename: file.name, size: file.size, mime_type: file.type })),
    }, signal)),
  uploadProgress: (id: string, index: number, signal: AbortSignal) =>
    request<{ offset: number; total: number }>('/uploads/' + id + '/progress/' + index, { signal, cache: 'no-store' }),
  completeUpload: (id: string, signal: AbortSignal) =>
    request<Message>('/uploads/' + id + '/complete', { method: 'POST', signal }),
  abortUpload: (id: string) => request<void>('/uploads/' + id + '/abort', { method: 'DELETE' }),
}

export const attachmentURL = (item: Attachment, mode?: 'thumb' | 'download') =>
  '/api/attachments/' + item.id + (mode ? '?' + mode + '=1' : '')
export const zipURL = (id: string) => '/api/messages/' + id + '/zip'
export const socketURL = () => {
  const url = new URL('/api/ws', window.location.href)
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
  return url.href
}
