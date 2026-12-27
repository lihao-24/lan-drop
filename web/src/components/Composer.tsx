import { useEffect, useRef, useState } from 'react'
import { ArrowUp, Image, Paperclip, X } from 'lucide-react'
import type { useTransfers } from '../hooks/useTransfers'
import { formatBytes } from '../lib/display'
import { traceVersion } from '../api/uploadTrace'

const uploadLabel = {
  starting: '正在准备上传',
  reading: '读取中',
  sending: '上传中',
  confirming: '等待确认',
  checking: '核对进度中',
  saving: '正在保存附件',
  failed: '上传失败',
}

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
  const mediaInput = useRef<HTMLInputElement>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  const textarea = useRef<HTMLTextAreaElement>(null)
  const { files, text, setText, sending, progress } = transfers
  const diagnostic = progress?.diagnostic
  const hasDraft = !!text.trim() || files.length > 0
  const percent = progress?.total ? 100 * progress.sent / progress.total : progress?.phase === 'saving' ? 100 : 0
  const showRate = progress && progress.bytesPerSecond > 0 &&
    (progress.phase === 'reading' || progress.phase === 'sending' || progress.phase === 'confirming')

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
            <span>{diagnostic && diagnostic.count > 0 && progress.phase !== 'saving' &&
              '第 ' + diagnostic.number + '/' + diagnostic.count + ' 片 · '}{uploadLabel[progress.phase]} · {Math.floor(percent)}%</span>
            <span>{progress.retry > 0 ? '第 ' + progress.retry + ' 次重试'
              : showRate && formatBytes(progress.bytesPerSecond) + '/秒'}</span>
            {progress.phase === 'failed'
              ? <button type="button" className="text-button" onClick={transfers.dismissFailure}>关闭</button>
              : progress.phase !== 'saving' && <button type="button" className="text-button" onClick={transfers.cancel}>取消</button>}
          </div>
          <progress value={percent} max={100} aria-label="上传进度" />
          {diagnostic && <div className="upload-meta">
            <span>{diagnostic.reason || diagnostic.recent || '等待首次读取'}</span>
            <span>诊断 v{traceVersion}</span>
          </div>}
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
            <input ref={mediaInput} className="sr-only" type="file" accept="image/*,video/*" multiple tabIndex={-1}
              aria-label="选择照片和视频" onChange={event => {
                transfers.stage(Array.from(event.target.files ?? []))
                event.target.value = ''
              }} />
            <input ref={fileInput} className="sr-only" type="file" multiple tabIndex={-1}
              aria-label="选择文件" onChange={event => {
                transfers.stage(Array.from(event.target.files ?? []))
                event.target.value = ''
              }} />
            <button type="button" className="icon-button" title="添加照片和视频" aria-label="添加照片和视频"
              onClick={() => mediaInput.current?.click()}><Image size={20} /></button>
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
