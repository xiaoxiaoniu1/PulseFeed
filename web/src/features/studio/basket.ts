import { useSyncExternalStore } from 'react'
import { getSession, type Post } from '../../lib/api'
import { toast } from '../../lib/toast'

export type Source = Pick<Post, 'id' | 'handle' | 'body'>

const listeners = new Set<() => void>()
function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

function basketKey() {
  const handle = getSession()?.handle
  return handle ? `pulsefeed.basket.${handle}` : null
}

function parse(raw: string | null): Source[] {
  if (!raw) return []
  try {
    const posts = JSON.parse(raw)
    if (!Array.isArray(posts)) return []
    return posts
      .filter(
        (p, i) =>
          Number.isSafeInteger(p?.id) &&
          p.id > 0 &&
          typeof p.handle === 'string' &&
          typeof p.body === 'string' &&
          posts.findIndex((other) => other?.id === p.id) === i,
      )
      .slice(0, 3)
  } catch {
    return []
  }
}

// Every post and the navigation badge share one stable snapshot.
let previous: string | null = null
let items: Source[] = []
function snapshot() {
  const key = basketKey()
  const raw = key && localStorage.getItem(key)
  if (raw !== previous) {
    previous = raw
    items = parse(raw)
  }
  return items
}

function write(next: Source[]) {
  const key = basketKey()
  if (!key) return
  if (next.length) localStorage.setItem(key, JSON.stringify(next))
  else localStorage.removeItem(key)
  listeners.forEach((listener) => listener())
}

function remove(id: number) {
  write(snapshot().filter((p) => p.id !== id))
}

function toggle({ id, handle, body }: Source) {
  const current = snapshot()
  if (current.some((p) => p.id === id)) return remove(id)
  if (current.length === 3) {
    toast('Up to 3 posts can be selected for Studio.')
    return
  }
  write([...current, { id, handle, body }])
}

export function useBasket() {
  const items = useSyncExternalStore(subscribe, snapshot)
  return {
    items,
    has: (id: number) => items.some((p) => p.id === id),
    toggle,
    remove,
    clear: () => write([]),
  }
}
