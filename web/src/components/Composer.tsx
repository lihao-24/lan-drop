import { useEffect, useRef, useState } from 'react'
import { ArrowUp, Image, Paperclip, X } from 'lucide-react'
import type { useTransfers } from '../hooks/useTransfers'
import { formatBytes } from '../lib/display'

function Preview({ file }: { file: File }) {
  const [url, setURL] = useState<string>()
  useEffect(() => {
    if (!file.type.startsWith('image/')) return
    const url = URL.createObjectURL(file)
    setURL(url)
    return () => URL.revokeObjectURL(url)
  }, [file])
  return url ? <img src={url} alt="" /> : <Paperclip size={17} />
}

export function Composer({ transfers }: { transfers: ReturnType<typeof useTransfers> }) {
  const imageInput = useRef<HTMLInputElement>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  const textarea = useRef<HTMLTextAreaElement>(null)
  const { files, text, setText, sending, progress } = transfers
  const hasDraft = !!text.trim() || files.length > 0
  const percent = progress ? Math.round(100 * (progress.total ? progress.sent / progress.total : 1)) : 0

  useEffect(() => {
    const input = textarea.current
    if (!input) return
    input.style.height = 'auto'
    input.style.height = Math.min(input.scrollHeight, 128) + 'px'
  }, [text])

  return (
    <div className="composer-shell">
      <form className="composer" onSubmit={event => { event.preventDefault(); transfers.submit() }}>
        {progress && <div className="upload-progress" role="status">
          <div className="upload-meta">
            <span>{progress.finishing ? '正在保存附件…' : '上传中 · ' + percent + '%'}</span>
            <span>{!progress.finishing && formatBytes(progress.bytesPerSecond) + '/秒'}</span>
            {!progress.finishing && <button type="button" className="text-button" onClick={transfers.cancel}>取消</button>}
          </div>
          <progress value={percent} max={100} aria-label="上传进度" />
        </div>}
        {!!files.length && <div className="staged">
          {files.map((file, index) => <div className="staged-item" key={file.name + ':' + index}>
            <span className="staged-preview"><Preview file={file} /></span>
            <span className="staged-name" title={file.name}>{file.name}</span>
            <button type="button" className="icon-button" aria-label={'移除 ' + file.name}
              onClick={() => transfers.remove(index)}><X size={15} /></button>
          </div>)}
        </div>}
        <div className="composer-row">
          <div className="composer-attach">
            <input ref={imageInput} className="sr-only" type="file" accept="image/*" multiple tabIndex={-1}
              aria-label="选择图片" onChange={event => {
                transfers.stage(Array.from(event.target.files ?? []))
                event.target.value = ''
              }} />
            <input ref={fileInput} className="sr-only" type="file" multiple tabIndex={-1}
              aria-label="选择文件" onChange={event => {
                transfers.stage(Array.from(event.target.files ?? []))
                event.target.value = ''
              }} />
            <button type="button" className="icon-button" title="添加图片" aria-label="添加图片"
              onClick={() => imageInput.current?.click()}><Image size={20} /></button>
            <button type="button" className="icon-button" title="添加文件" aria-label="添加文件"
              onClick={() => fileInput.current?.click()}><Paperclip size={20} /></button>
          </div>
          <textarea ref={textarea} rows={1} value={text} onChange={event => setText(event.target.value)}
            placeholder="输入文字或粘贴图片" aria-label="消息" enterKeyHint="send"
            onKeyDown={event => {
              if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && event.keyCode !== 229) {
                event.preventDefault()
                transfers.submit()
              }
            }} />
          <button type="submit" className="button primary send-button" disabled={!hasDraft || sending}>
            <ArrowUp size={18} aria-hidden="true" /><span>发送</span>
          </button>
        </div>
      </form>
    </div>
  )
}
