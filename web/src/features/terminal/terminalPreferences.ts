import { storage } from '../../shared/storage'

const activeTabs = new Map<string, string>()

function storageKey(owner: string, session: string) {
  return 'shinona.terminal-tab.' + owner + '.' + session
}

export function activeTerminalTab(owner: string | undefined, session: string) {
  if (!owner) return null
  const key = storageKey(owner, session)
  return storage.get(key, activeTabs.get(key) ?? null)
}

export function rememberTerminalTab(owner: string | undefined, session: string, tab: string | null) {
  if (!owner) return
  const key = storageKey(owner, session)
  const saved = tab ? storage.set(key, tab) : storage.remove(key)
  if (!saved && tab) activeTabs.set(key, tab)
  else activeTabs.delete(key)
}
