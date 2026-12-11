import { useEffect, useState } from 'react'

function useStored<T extends string>(key: string, initial: T) {
  const [value, setValue] = useState<T>(() => {
    try { return (localStorage.getItem('lan-drop:' + key) as T | null) ?? initial }
    catch { return initial }
  })
  useEffect(() => {
    try { localStorage.setItem('lan-drop:' + key, value) } catch { /* Storage can be unavailable. */ }
  }, [key, value])
  return [value, setValue] as const
}

export function defaultName() {
  const ua = navigator.userAgent
  if (/iPhone/i.test(ua)) return 'iPhone'
  if (/iPad/i.test(ua) || (/Mac/i.test(ua) && navigator.maxTouchPoints > 1)) return 'iPad'
  if (/Windows/i.test(ua)) return 'Windows'
  if (/Android/i.test(ua)) return 'Android'
  return /Mac/i.test(ua) ? 'Mac' : '设备'
}

export type Theme = 'system' | 'light' | 'dark'

export function usePreferences() {
  const [name, setName] = useStored<string>('name', defaultName())
  const [theme, setTheme] = useStored<Theme>('theme', 'system')
  const [paste, setPaste] = useStored<'instant' | 'preview'>('paste', 'preview')
  useEffect(() => {
    document.documentElement.dataset.theme = theme
  }, [theme])
  return { name, setName, theme, setTheme, paste, setPaste }
}
