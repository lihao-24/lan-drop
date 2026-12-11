export type Kind = 'text' | 'image' | 'file' | 'mixed'
export type Filter = 'all' | 'text' | 'image' | 'file' | 'pinned'

export interface Attachment {
  id: string
  filename: string
  mime_type: string
  size: number
  storage_path: string
  thumb_path?: string
  width?: number
  height?: number
}

export interface Message {
  id: string
  kind: Kind
  content?: string
  sender_name: string
  pinned: boolean
  created_at: string
  attachments: Attachment[]
}

export interface StorageInfo {
  used_bytes: number
  max_bytes: number
  retention_days: number
}

export interface ServerInfo extends StorageInfo {
  lan_url: string
  online_count: number
}

export type LiveEvent =
  | { type: 'message.created' | 'message.updated'; message: Message }
  | { type: 'message.deleted'; id: string }
  | { type: 'storage.updated'; storage: StorageInfo }
  | { type: 'online.updated'; online_count: number }

export interface Draft {
  content: string
  sender_name: string
}
