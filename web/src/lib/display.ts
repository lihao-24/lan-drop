const bytes = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 1 })
const time = new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
const date = new Intl.DateTimeFormat('zh-CN', { year: 'numeric', month: 'long', day: 'numeric' })

export function formatBytes(size: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let unit = 0
  while (size >= 1024 && unit < units.length - 1) {
    size /= 1024
    unit++
  }
  return bytes.format(size) + ' ' + units[unit]
}

export const dateLabel = (timestamp: string) => {
  const day = date.format(new Date(timestamp))
  return day === date.format(new Date()) ? '今天' : day
}
export const timeLabel = (timestamp: string) => time.format(new Date(timestamp))

export async function copyText(value: string) {
  if (window.isSecureContext && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(value)
      return
    } catch { /* Fall back for denied permissions. */ }
  }
  const previous = document.activeElement
  const box = document.createElement('textarea')
  box.value = value
  box.readOnly = true
  box.className = 'clipboard-buffer'
  const parent = document.querySelector('dialog[open]') ?? document.body
  parent.append(box)
  try {
    box.focus({ preventScroll: true })
    box.select()
    box.setSelectionRange(0, value.length)
    if (!document.execCommand('copy')) throw new Error('复制失败')
  } finally {
    box.remove()
    if (previous instanceof HTMLElement) previous.focus({ preventScroll: true })
  }
}
