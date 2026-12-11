import { useCallback, useDeferredValue, useEffect, useRef, useState } from 'react'
import { api, ApiError, socketURL } from '../api/client'
import type { Filter, LiveEvent, Message, ServerInfo } from '../types'

export function useLiveFeed(filter: Filter, rawQuery: string) {
  const query = useDeferredValue(rawQuery.trim())
  const [access, setAccess] = useState<'loading' | 'ready' | 'locked' | 'offline'>('loading')
  const [info, setInfo] = useState<ServerInfo>()
  const [messages, setMessages] = useState<Message[]>([])
  const [connected, setConnected] = useState(false)
  const [listError, setListError] = useState('')
  const request = useRef<AbortController | null>(null)
  const invalidate = useRef(0)

  const checkAccess = useCallback(async (signal?: AbortSignal) => {
    try {
      const next = await api.info(signal)
      if (signal?.aborted) return
      setInfo(next)
      setAccess('ready')
    } catch (error) {
      if (signal?.aborted) return
      setAccess(error instanceof ApiError && error.status === 401 ? 'locked' : 'offline')
    }
  }, [])

  useEffect(() => {
    const check = new AbortController()
    void checkAccess(check.signal)
    const online = () => void checkAccess(check.signal)
    window.addEventListener('online', online)
    return () => {
      check.abort()
      window.removeEventListener('online', online)
    }
  }, [checkAccess])

  const refresh = useCallback(async () => {
    if (access !== 'ready') return
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    try {
      const next = await api.list(filter, query, controller.signal)
      if (controller.signal.aborted) return
      setMessages(next)
      setListError('')
    } catch (error) {
      if (controller.signal.aborted) return
      if (error instanceof ApiError && error.status === 401) setAccess('locked')
      else setListError('消息暂时无法加载')
    }
  }, [access, filter, query])
  const refreshRef = useRef(refresh)

  useEffect(() => {
    refreshRef.current = refresh
    void refresh()
    return () => request.current?.abort()
  }, [refresh])

  useEffect(() => {
    if (access !== 'ready') {
      setConnected(false)
      return
    }
    let socket: WebSocket | undefined
    let retryTimer = 0
    let handshakeTimer = 0
    let retries = 0
    let stopped = false
    const infoRequest = new AbortController()
    const reload = () => {
      window.clearTimeout(invalidate.current)
      invalidate.current = window.setTimeout(() => void refreshRef.current(), 40)
    }
    const connect = () => {
      if (stopped) return
      window.clearTimeout(retryTimer)
      window.clearTimeout(handshakeTimer)
      socket?.close()
      const ws = new WebSocket(socketURL())
      socket = ws
      handshakeTimer = window.setTimeout(() => ws.close(), 8000)
      ws.onopen = () => {
        if (socket !== ws || stopped) return
        window.clearTimeout(handshakeTimer)
        setConnected(true)
        retries = 0
        reload()
        void checkAccess(infoRequest.signal)
      }
      ws.onmessage = event => {
        if (socket !== ws || stopped) return
        const update = JSON.parse(event.data) as LiveEvent
        switch (update.type) {
          case 'online.updated':
            setInfo(current => current && { ...current, online_count: update.online_count })
            break
          case 'storage.updated':
            setInfo(current => current && { ...current, ...update.storage })
            break
          default:
            reload()
        }
      }
      ws.onclose = () => {
        if (socket !== ws || stopped) return
        window.clearTimeout(handshakeTimer)
        setConnected(false)
        const retry = Math.min(15_000, 500 * 2 ** Math.min(retries++, 5))
        retryTimer = window.setTimeout(connect, retry)
        if (retries === 2) void api.info(infoRequest.signal).catch(error => {
          if (!stopped && error instanceof ApiError && error.status === 401) setAccess('locked')
        })
      }
    }
    const resume = () => {
      if (document.visibilityState !== 'visible') return
      retries = 0
      reload()
      connect()
    }
    connect()
    document.addEventListener('visibilitychange', resume)
    window.addEventListener('online', resume)
    window.addEventListener('pageshow', resume)
    return () => {
      stopped = true
      infoRequest.abort()
      window.clearTimeout(retryTimer)
      window.clearTimeout(handshakeTimer)
      window.clearTimeout(invalidate.current)
      socket?.close()
      document.removeEventListener('visibilitychange', resume)
      window.removeEventListener('online', resume)
      window.removeEventListener('pageshow', resume)
    }
  }, [access, checkAccess])

  const login = async (pin: string) => {
    await api.login(pin)
    await checkAccess()
  }
  return { access, info, messages, connected, listError, login, refresh, checkAccess }
}
