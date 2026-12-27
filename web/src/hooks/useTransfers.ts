import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../api/client'
import { uploadFiles, type UploadProgress } from '../api/upload'
import type { Message } from '../types'

export const errorText = (error: unknown) => error instanceof Error ? error.message : '操作失败，请重试'

export function useTransfers(name: string, instantPaste: boolean, active: boolean,
  onSent: (message: Message) => void, notify: (message: string) => void) {
  const [text, setText] = useState('')
  const [files, setFiles] = useState<File[]>([])
  const [progress, setProgress] = useState<UploadProgress>()
  const [sending, setSending] = useState(false)
  const [dragging, setDragging] = useState(false)
  const pending = useRef(false)
  const upload = useRef<AbortController | null>(null)

  const stage = useCallback((picked: File[]) => {
    if (picked.length === 0) return
    setFiles(current => [...current, ...picked])
  }, [])

  const send = useCallback(async (content: string, attachments: File[], fromComposer = false) => {
    if (pending.current) {
      if (!fromComposer) notify('已有发送任务，请等待完成')
      return
    }
    if (!content.trim() && !attachments.length) return
    if (attachments.length > 64) {
      notify('每条消息最多可发送 64 个文件')
      return
    }
    pending.current = true
    setSending(true)
    setProgress(undefined)
    const draft = { content: content.trim() ? content : '', sender_name: name }
    try {
      let message: Message
      if (attachments.length) {
        const controller = new AbortController()
        upload.current = controller
        setProgress({
          sent: 0, total: attachments.reduce((sum, file) => sum + file.size, 0),
          bytesPerSecond: 0, phase: 'starting', retry: 0,
        })
        message = await uploadFiles(draft, attachments, controller.signal, setProgress)
      } else {
        message = await api.send(draft)
      }
      if (fromComposer) {
        setText(current => current === content ? '' : current)
        setFiles(current => current.filter(file => !attachments.includes(file)))
      }
      onSent(message)
    } catch (error) {
      const cancelled = upload.current?.signal.aborted
      const message = cancelled ? '上传已取消' : errorText(error)
      if (!cancelled) {
        setProgress(p => p?.diagnostic ? {
          ...p, phase: 'failed', retry: 0, diagnostic: { ...p.diagnostic, reason: message },
        } : undefined)
      }
      notify(message)
    } finally {
      pending.current = false
      upload.current = null
      setProgress(p => p?.phase === 'failed' ? p : undefined)
      setSending(false)
    }
  }, [name, notify, onSent])

  useEffect(() => {
    if (!active) return
    let dragDepth = 0
    const hasFiles = (event: DragEvent) => event.dataTransfer?.types.includes('Files')
    const enter = (event: DragEvent) => {
      if (!hasFiles(event)) return
      event.preventDefault()
      dragDepth++
      setDragging(true)
    }
    const over = (event: DragEvent) => {
      if (!hasFiles(event)) return
      event.preventDefault()
      if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy'
    }
    const leave = () => {
      dragDepth = Math.max(0, dragDepth - 1)
      if (!dragDepth) setDragging(false)
    }
    const drop = (event: DragEvent) => {
      const dropped = Array.from(event.dataTransfer?.files ?? [])
      if (!hasFiles(event) && !dropped.length) return
      event.preventDefault()
      dragDepth = 0
      setDragging(false)
      if (dropped.length) void send('', dropped)
    }
    const paste = (event: ClipboardEvent) => {
      if (document.querySelector('dialog[open]')) return
      const clipboard = event.clipboardData
      if (!clipboard) return
      const pasted = Array.from(clipboard.files).filter(file => file.type.startsWith('image/'))
      if (!pasted.length) {
        for (const item of clipboard.items) {
          if (item.kind === 'file' && item.type.startsWith('image/')) {
            const file = item.getAsFile()
            if (file) pasted.push(file)
          }
        }
      }
      if (!pasted.length) return
      event.preventDefault()
      const images = pasted.map((file, i) => {
        if (file.name && file.name !== 'image.png') return file
        const stamp = new Date().toISOString().slice(0, 23).replace(/[T:.]/g, '-')
        const subtype = file.type.split('/')[1] || 'png'
        const ext = subtype.split('+')[0]
        return new File([file], '截图-' + stamp + (i ? '-' + (i + 1) : '') + '.' + ext, { type: file.type })
      })
      if (instantPaste && !pending.current) void send('', images)
      else stage(images)
    }
    window.addEventListener('dragenter', enter)
    window.addEventListener('dragover', over)
    window.addEventListener('dragleave', leave)
    window.addEventListener('drop', drop)
    window.addEventListener('paste', paste)
    return () => {
      window.removeEventListener('dragenter', enter)
      window.removeEventListener('dragover', over)
      window.removeEventListener('dragleave', leave)
      window.removeEventListener('drop', drop)
      window.removeEventListener('paste', paste)
    }
  }, [active, instantPaste, send, stage])

  return {
    text, setText, files, stage, progress, sending, dragging,
    remove: (index: number) => setFiles(current => current.filter((_, i) => i !== index)),
    submit: () => void send(text, files, true),
    cancel: () => upload.current?.abort(),
    dismissFailure: () => setProgress(undefined),
  }
}
