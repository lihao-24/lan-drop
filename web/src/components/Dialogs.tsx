import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Download, Link2, Moon, Settings2, Sun, SunMoon, X } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { attachmentURL } from '../api/client'
import type { Theme } from '../hooks/usePreferences'
import { copyText, formatBytes } from '../lib/display'
import type { Attachment, ServerInfo } from '../types'

function Dialog({ title, onClose, children, wide = false }: {
  title: string; onClose: () => void; children: ReactNode; wide?: boolean
}) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = ref.current
    dialog?.showModal()
    return () => dialog?.close()
  }, [])
  return (
    <dialog ref={ref} aria-label={title} className={'dialog ' + (wide ? 'dialog-wide' : '')}
      onCancel={event => { event.preventDefault(); onClose() }}
      onClick={event => { if (event.target === event.currentTarget) onClose() }}>
      <div className="dialog-inner">
        <div className="dialog-title">
          <h2>{title}</h2>
          <button type="button" className="icon-button" onClick={onClose} aria-label="关闭"><X size={19} /></button>
        </div>
        {children}
      </div>
    </dialog>
  )
}

export function ShareDialog({ url, onClose }: { url: string; onClose: () => void }) {
  const [notice, setNotice] = useState('')
  const copy = () => void copyText(url).then(() => setNotice('已复制链接'), () => setNotice('复制失败'))
  return (
    <Dialog title="连接其他设备" onClose={onClose}>
      <div className="share-content">
        <div className="qr"><QRCodeSVG value={url} size={192} marginSize={3} level="M" title="局域网访问二维码" /></div>
        <p>在同一局域网的设备上扫码或打开链接。</p>
        <button type="button" className="button share-link" onClick={copy}>
          <Link2 size={17} /><span>{url}</span>
        </button>
        {notice && <p role="status">{notice}</p>}
      </div>
    </Dialog>
  )
}

export function SettingsDialog({ name, setName, theme, setTheme, instant, setInstant, info, onClose }: {
  name: string; setName: (value: string) => void; theme: Theme; setTheme: (value: Theme) => void;
  instant: boolean; setInstant: (checked: boolean) => void; info?: ServerInfo; onClose: () => void
}) {
  const [value, setValue] = useState(name)
  const themes = [
    { value: 'system', label: '跟随系统', Icon: SunMoon },
    { value: 'light', label: '浅色', Icon: Sun },
    { value: 'dark', label: '深色', Icon: Moon },
  ] as const
  return (
    <Dialog title="设备设置" onClose={onClose}>
      <form className="settings" onSubmit={event => { event.preventDefault(); setName(value.trim()); onClose() }}>
        <label className="field">设备名称<input value={value} onChange={event => setValue(event.target.value)}
          maxLength={40} placeholder="输入设备名称" /></label>
        <fieldset className="field">
          <legend>外观</legend>
          <div className="theme-options">
            {themes.map(({ value, label, Icon }) => (
              <button key={value} type="button" className="button" aria-pressed={theme === value} onClick={() => setTheme(value)}>
                <Icon size={16} />{label}
              </button>
            ))}
          </div>
        </fieldset>
        <label className="toggle"><Settings2 size={17} />粘贴图片直接发送
          <input type="checkbox" checked={instant} onChange={event => setInstant(event.target.checked)} />
        </label>
        {info && <p className="storage-detail">已用 {formatBytes(info.used_bytes)} / {formatBytes(info.max_bytes)} · 保留 {info.retention_days} 天</p>}
        <button className="button primary" type="submit">完成</button>
      </form>
    </Dialog>
  )
}

export function ImageDialog({ item, onClose }: { item: Attachment; onClose: () => void }) {
  const [broken, setBroken] = useState(false)
  return (
    <Dialog title={item.filename} onClose={onClose} wide>
      <div className="lightbox">
        {broken ? <p>当前设备无法预览这张图片。</p> :
          <img src={attachmentURL(item)} alt={item.filename} onError={() => setBroken(true)} />}
      </div>
      <div className="dialog-actions">
        <a className="button primary" href={attachmentURL(item, 'download')}><Download size={16} />下载原图</a>
      </div>
    </Dialog>
  )
}

export function DeleteDialog({ onClose, onDelete }: { onClose: () => void; onDelete: () => void }) {
  return (
    <Dialog title="删除这条消息？" onClose={onClose}>
      <p className="confirm-text">消息及其附件会从所有设备的记录中移除。</p>
      <div className="dialog-actions">
        <button className="button" onClick={onClose}>取消</button>
        <button className="button danger" onClick={onDelete}>删除</button>
      </div>
    </Dialog>
  )
}
