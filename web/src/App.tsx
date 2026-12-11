import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowDownUp, HardDrive, Image, List, LoaderCircle, LockKeyhole, Paperclip, Pin, QrCode, Search, Settings2, Type, UploadCloud, X } from 'lucide-react'
import { api, ApiError } from './api/client'
import { Composer } from './components/Composer'
import { DeleteDialog, ImageDialog, SettingsDialog, ShareDialog } from './components/Dialogs'
import { Feed } from './components/Feed'
import { useLiveFeed } from './hooks/useLiveFeed'
import { defaultName, usePreferences } from './hooks/usePreferences'
import { errorText, useTransfers } from './hooks/useTransfers'
import { copyText, formatBytes } from './lib/display'
import type { Attachment, Filter, Message } from './types'

const filters = [
  { value: 'all', label: '全部', Icon: List },
  { value: 'text', label: '文字', Icon: Type },
  { value: 'image', label: '图片', Icon: Image },
  { value: 'file', label: '文件', Icon: Paperclip },
  { value: 'pinned', label: '已置顶', Icon: Pin },
] as const

function AccessForm({ login }: { login: (pin: string) => Promise<void> }) {
  const [pin, setPIN] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async (event: React.FormEvent) => {
    event.preventDefault()
    setBusy(true)
    setError('')
    try { await login(pin) }
    catch (error) { setError(errorText(error)) }
    finally { setBusy(false) }
  }
  return <main className="access-screen">
    <form className="access-card" onSubmit={submit}>
      <div className="brand-icon"><LockKeyhole size={23} /></div>
      <h1>文件传输助手</h1>
      <label className="field">访问 PIN<input type="password" autoComplete="current-password"
        value={pin} onChange={event => setPIN(event.target.value)} required /></label>
      {error && <p className="error-text" role="alert">{error}</p>}
      <button type="submit" className="button primary" disabled={busy || !pin}>进入</button>
    </form>
  </main>
}

export default function App() {
  const prefs = usePreferences()
  const [filter, setFilter] = useState<Filter>('all')
  const [query, setQuery] = useState('')
  const [modal, setModal] = useState<'share' | 'settings'>()
  const [image, setImage] = useState<Attachment>()
  const [deleting, setDeleting] = useState<Message>()
  const [notice, setNotice] = useState('')
  const [follow, setFollow] = useState(0)
  const toastTimer = useRef(0)
  const feed = useLiveFeed(filter, query)
  const { access, info, refresh, checkAccess } = feed
  const name = prefs.name || defaultName()
  const notify = useCallback((value: string) => {
    setNotice(value)
    window.clearTimeout(toastTimer.current)
    toastTimer.current = window.setTimeout(() => setNotice(''), 2800)
  }, [])
  useEffect(() => () => window.clearTimeout(toastTimer.current), [])

  const sent = useCallback(() => {
    setFollow(value => value + 1)
    void refresh()
  }, [refresh])
  const transfers = useTransfers(name, prefs.paste === 'instant', access === 'ready', sent, notify)
  const copy = (value: string) => void copyText(value).then(() => notify('已复制'), () => notify('复制失败'))
  const mutate = async (action: () => Promise<unknown>) => {
    try {
      await action()
      await refresh()
    } catch (error) {
      notify(errorText(error))
      if (error instanceof ApiError && error.status === 401) void checkAccess()
    }
  }

  if (access === 'locked') return <AccessForm login={feed.login} />
  if (access !== 'ready') return <main className="access-screen">
    <div className="access-card status-card">
      <div className="brand-icon">{access === 'loading' ? <LoaderCircle size={23} className="animate-spin" /> : <ArrowDownUp size={23} />}</div>
      <h1>{access === 'loading' ? '正在连接' : '暂时无法连接'}</h1>
      {access === 'offline' && <button className="button primary" onClick={() => void checkAccess()}>重试</button>}
    </div>
  </main>

  const loopback = ['localhost', '127.0.0.1', '[::1]', '0.0.0.0'].includes(window.location.hostname)
  const lanURL = loopback ? info?.lan_url ?? window.location.origin : window.location.origin
  return (
    <div className="app-shell">
      <header className="app-header">
        <div className="header-inner">
          <div className="brand"><div className="brand-icon"><ArrowDownUp size={23} strokeWidth={2.35} /></div>
            <div className="brand-text"><h1>文件传输助手</h1>
              <p><i className={feed.connected ? 'online-dot connected' : 'online-dot'} />
                {feed.connected ? (info?.online_count ?? 0) + ' 台在线' : '正在重连…'}
                {info && <span className="mobile-storage">· {formatBytes(info.used_bytes)} / {formatBytes(info.max_bytes)}</span>}
              </p>
            </div>
          </div>
          <div className="header-actions">
            {info && <div className="storage-indicator" title={'保留 ' + info.retention_days + ' 天'}>
              <HardDrive size={16} /><span>{formatBytes(info.used_bytes)} / {formatBytes(info.max_bytes)}<small> · {info.retention_days} 天</small></span>
            </div>}
            <button className="button header-button" onClick={() => setModal('settings')} aria-label={'设备设置，当前设备 ' + name}>
              <Settings2 size={17} /><span className="device-name">{name}</span>
            </button>
            <button className="button header-button share-button" onClick={() => setModal('share')} aria-label="扫码连接">
              <QrCode size={18} /><span>扫码连接</span>
            </button>
          </div>
        </div>
      </header>
      <div className="workspace">
        <div className="toolbar">
          <nav className="filters" aria-label="筛选消息">
            {filters.map(({ value, label, Icon }) => <button key={value} className="filter"
              aria-pressed={filter === value} onClick={() => setFilter(value)}>
              <Icon size={15} aria-hidden="true" /><span>{label}</span>
            </button>)}
          </nav>
          <label className="search">
            <Search size={17} aria-hidden="true" />
            <input value={query} onChange={event => setQuery(event.target.value)} placeholder="搜索消息或文件名" aria-label="搜索消息或文件名" />
            {query && <button className="icon-button" aria-label="清空搜索" onClick={() => setQuery('')}><X size={15} /></button>}
          </label>
        </div>
        <Feed messages={feed.messages} filtered={filter !== 'all' || !!query.trim()}
          viewKey={filter + ':' + query} follow={follow} error={feed.listError} reload={() => void refresh()}
          copy={copy} pin={message => void mutate(() => api.pin(message.id, !message.pinned))}
          remove={setDeleting} open={setImage} />
        <Composer transfers={transfers} />
      </div>
      {transfers.dragging && <div className="drop-overlay" aria-hidden="true">
        <div><UploadCloud size={42} /><p>松开即可发送文件</p></div>
      </div>}
      {modal === 'share' && <ShareDialog url={lanURL} onClose={() => setModal(undefined)} />}
      {modal === 'settings' && <SettingsDialog name={name} setName={prefs.setName} theme={prefs.theme}
        setTheme={prefs.setTheme} instant={prefs.paste === 'instant'} setInstant={checked => prefs.setPaste(checked ? 'instant' : 'preview')}
        info={info} onClose={() => setModal(undefined)} />}
      {image && <ImageDialog item={image} onClose={() => setImage(undefined)} />}
      {deleting && <DeleteDialog onClose={() => setDeleting(undefined)} onDelete={() => {
        setDeleting(undefined)
        void mutate(() => api.remove(deleting.id))
      }} />}
      {notice && <div className="toast" role="status">{notice}</div>}
    </div>
  )
}
