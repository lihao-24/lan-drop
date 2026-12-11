import { Fragment, useLayoutEffect, useRef, useState } from 'react'
import { ArrowDown, ArrowUpRight, Copy, Download, File, FileArchive, Image, Inbox, Pin, PinOff, SearchX, Trash2 } from 'lucide-react'
import { attachmentURL, zipURL } from '../api/client'
import { dateLabel, formatBytes, timeLabel } from '../lib/display'
import type { Attachment, Message } from '../types'

function MessageText({ content }: { content: string }) {
  const [expanded, setExpanded] = useState(false)
  const long = content.length > 600 || content.split('\n').length > 8
  const pieces = content.split(/(https?:\/\/[^\s<>"'，。！？、；：]+|www\.[^\s<>"'，。！？、；：]+)/gi)
  return <>
    <p className={'message-text ' + (long && !expanded ? 'clamped' : '')}>
      {pieces.map((piece, i) => {
        if (i % 2 === 0) return <Fragment key={i}>{piece}</Fragment>
        const link = piece.replace(/[.,!?;:)\]}]+$/, '')
        return <Fragment key={i}><a href={/^https?:\/\//i.test(link) ? link : 'https://' + link}
          target="_blank" rel="noreferrer">{link}</a>{piece.slice(link.length)}</Fragment>
      })}
    </p>
    {long && <button className="text-button" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      {expanded ? '收起' : '展开全文'}
    </button>}
  </>
}

function AttachmentView({ item, open }: { item: Attachment; open: (item: Attachment) => void }) {
  const [broken, setBroken] = useState(false)
  const image = item.mime_type.startsWith('image/')
  const video = item.mime_type.startsWith('video/')
  const pdf = item.mime_type === 'application/pdf'
  const original = attachmentURL(item)
  return (
    <div className="attachment">
      {image && !broken && <button type="button" className="image-preview" onClick={() => open(item)}
        aria-label={'查看原图 ' + item.filename}>
        <img src={attachmentURL(item, 'thumb')} alt={item.filename} loading="lazy" onError={() => setBroken(true)}
          width={item.width} height={item.height} />
      </button>}
      {video && <video className="video-preview" controls playsInline preload="metadata" src={original} aria-label={item.filename} />}
      <div className="file-row">
        <span className="file-icon">{image ? <Image size={18} /> : <File size={18} />}</span>
        <div className="file-meta"><span title={item.filename}>{item.filename}</span><small>{formatBytes(item.size)}</small></div>
        {pdf && <a className="icon-button" href={original} target="_blank" rel="noreferrer"
          title="打开 PDF" aria-label={'打开 ' + item.filename}><ArrowUpRight size={18} /></a>}
        <a className="icon-button" href={attachmentURL(item, 'download')} title="下载" aria-label={'下载 ' + item.filename}>
          <Download size={17} />
        </a>
      </div>
    </div>
  )
}

interface FeedProps {
  messages: Message[]
  filtered: boolean
  viewKey: string
  follow: number
  error: string
  reload: () => void
  copy: (value: string) => void
  pin: (message: Message) => void
  remove: (message: Message) => void
  open: (item: Attachment) => void
}

export function Feed({ messages, filtered, viewKey, follow, error, reload, copy, pin, remove, open }: FeedProps) {
  const scroller = useRef<HTMLElement>(null)
  const nearBottom = useRef(true)
  const [canJump, setCanJump] = useState(false)
  const previousView = useRef(viewKey)
  const previousFollow = useRef(follow)
  const toBottom = () => {
    if (scroller.current) scroller.current.scrollTop = scroller.current.scrollHeight
    nearBottom.current = true
    setCanJump(false)
  }
  useLayoutEffect(() => {
    if (nearBottom.current || viewKey !== previousView.current || follow !== previousFollow.current) toBottom()
    previousView.current = viewKey
    previousFollow.current = follow
  }, [messages, viewKey, follow])

  return <div className="feed-wrap">
    <main ref={scroller} className="feed" aria-label="消息记录" onScroll={event => {
      const el = event.currentTarget
      nearBottom.current = el.scrollHeight - el.clientHeight - el.scrollTop < 110
      setCanJump(!nearBottom.current)
    }}>
      {error && <div className="feed-error">{error}<button className="text-button" onClick={reload}>重试</button></div>}
      {!messages.length && !error && <div className="empty-state">
        <div className="empty-icon">{filtered ? <SearchX size={29} strokeWidth={1.55} /> : <Inbox size={30} strokeWidth={1.55} />}</div>
        <h2>{filtered ? '没有匹配的消息' : '还没有消息'}</h2>
        {!filtered && <p>输入文字、粘贴图片，或将文件拖到这里。</p>}
      </div>}
      <div className="timeline">
        {[...messages].reverse().map((message, index, ordered) => (
          <Fragment key={message.id}>
            {(index === 0 || dateLabel(ordered[index - 1].created_at) !== dateLabel(message.created_at)) &&
              <div className="date-divider"><span>{dateLabel(message.created_at)}</span></div>}
            <article className="message-card">
              <header className="message-header">
                <div className="message-byline"><span className="sender">{message.sender_name}</span>
                  <time dateTime={message.created_at}>{timeLabel(message.created_at)}</time>
                  {message.pinned && <span className="pin-mark"><Pin size={13} />已置顶</span>}
                </div>
                <div className="message-actions">
                  {message.content && <button className="icon-button" title="复制文字" aria-label="复制文字"
                    onClick={() => copy(message.content ?? '')}><Copy size={16} /></button>}
                  <button className="icon-button" title={message.pinned ? '取消置顶' : '置顶'}
                    aria-label={message.pinned ? '取消置顶' : '置顶'} onClick={() => pin(message)}>
                    {message.pinned ? <PinOff size={16} /> : <Pin size={16} />}
                  </button>
                  <button className="icon-button delete-icon" title="删除" aria-label="删除消息"
                    onClick={() => remove(message)}><Trash2 size={16} /></button>
                </div>
              </header>
              {message.content && <MessageText content={message.content} />}
              {!!message.attachments.length && <div className="attachments">
                {message.attachments.map(item => <AttachmentView key={item.id} item={item} open={open} />)}
              </div>}
              {message.attachments.length > 1 && <a className="text-button zip-link" href={zipURL(message.id)}>
                <FileArchive size={16} /> 下载 ZIP
              </a>}
            </article>
          </Fragment>
        ))}
      </div>
    </main>
    {canJump && <button className="button jump-button" onClick={toBottom}><ArrowDown size={16} />最新消息</button>}
  </div>
}
