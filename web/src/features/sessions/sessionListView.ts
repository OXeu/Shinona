import { storage } from '../../shared/storage'
import { sessionTitle } from './presentation'
import type { SessionSummary } from './sessionModels'

export type SessionGroupBy = 'status' | 'project' | 'none'
export type SessionSortBy = 'updated' | 'title' | 'turns'
export type SessionActivityWindow = 'all' | '24h' | '7d' | '30d'
export type SessionSubtitleMode = 'both' | 'project' | 'time' | 'none'

export interface SessionListViewOptions {
  groupBy: SessionGroupBy
  sortBy: SessionSortBy
  activityWindow: SessionActivityWindow
  unreadOnly: boolean
  pinnedOnly: boolean
  hideEmpty: boolean
  subtitle: SessionSubtitleMode
  pinnedFirst: boolean
}

export interface SessionGroup {
  id: string
  label: string
  entries: SessionSummary[]
}

export const defaultSessionListView: Readonly<SessionListViewOptions> = {
  groupBy: 'status',
  sortBy: 'updated',
  activityWindow: 'all',
  unreadOnly: false,
  pinnedOnly: false,
  hideEmpty: false,
  subtitle: 'both',
  pinnedFirst: true,
} as const

const storageKey = 'shinona.sessionListView'
const groupValues: readonly SessionGroupBy[] = ['status', 'project', 'none']
const sortValues: readonly SessionSortBy[] = ['updated', 'title', 'turns']
const activityValues: readonly SessionActivityWindow[] = ['all', '24h', '7d', '30d']
const subtitleValues: readonly SessionSubtitleMode[] = ['both', 'project', 'time', 'none']

const activityLimitsMs: Record<Exclude<SessionActivityWindow, 'all'>, number> = {
  '24h': 24 * 60 * 60 * 1000,
  '7d': 7 * 24 * 60 * 60 * 1000,
  '30d': 30 * 24 * 60 * 60 * 1000,
}

function pick<T extends string>(value: unknown, allowed: readonly T[], fallback: T): T {
  return typeof value === 'string' && (allowed as readonly string[]).includes(value) ? (value as T) : fallback
}

export function readSessionListView(): SessionListViewOptions {
  try {
    const raw: unknown = JSON.parse(storage.get(storageKey) ?? 'null')
    if (!raw || typeof raw !== 'object') return { ...defaultSessionListView }
    const saved = raw as Record<string, unknown>
    return {
      groupBy: pick(saved.groupBy, groupValues, defaultSessionListView.groupBy),
      sortBy: pick(saved.sortBy, sortValues, defaultSessionListView.sortBy),
      activityWindow: pick(saved.activityWindow, activityValues, defaultSessionListView.activityWindow),
      unreadOnly: typeof saved.unreadOnly === 'boolean' ? saved.unreadOnly : defaultSessionListView.unreadOnly,
      pinnedOnly: typeof saved.pinnedOnly === 'boolean' ? saved.pinnedOnly : defaultSessionListView.pinnedOnly,
      hideEmpty: typeof saved.hideEmpty === 'boolean' ? saved.hideEmpty : defaultSessionListView.hideEmpty,
      subtitle: pick(saved.subtitle, subtitleValues, defaultSessionListView.subtitle),
      pinnedFirst: typeof saved.pinnedFirst === 'boolean' ? saved.pinnedFirst : defaultSessionListView.pinnedFirst,
    }
  } catch {
    return { ...defaultSessionListView }
  }
}

export function writeSessionListView(options: SessionListViewOptions) {
  storage.set(storageKey, JSON.stringify(options))
}

export function activeSessionFilterCount(options: SessionListViewOptions): number {
  let count = 0
  if (options.activityWindow !== 'all') count++
  if (options.unreadOnly) count++
  if (options.pinnedOnly) count++
  if (options.hideEmpty) count++
  return count
}

function compareSessions(a: SessionSummary, b: SessionSummary, options: SessionListViewOptions, language: string): number {
  if (options.pinnedFirst && a.pinned !== b.pinned) {
    return Number(b.pinned) - Number(a.pinned)
  }
  if (options.sortBy === 'title') {
    return sessionTitle(a).localeCompare(sessionTitle(b), language) || b.updatedAt.localeCompare(a.updatedAt)
  }
  if (options.sortBy === 'turns') {
    return (b.turnCount - a.turnCount) || b.updatedAt.localeCompare(a.updatedAt)
  }
  return b.updatedAt.localeCompare(a.updatedAt)
}

export interface SessionGroupingContext {
  now: number
  language: string
  projectNames: ReadonlyMap<string, string>
  labels: {
    active: string
    needsAttention: string
    recent: string
    defaultProject: string
    unavailable: string
  }
}

function filterSessions(
  sessions: readonly SessionSummary[],
  options: SessionListViewOptions,
  now: number,
): SessionSummary[] {
  const cutoff = options.activityWindow === 'all' ? 0 : now - activityLimitsMs[options.activityWindow]
  return sessions.filter((entry) => {
    if (options.unreadOnly && !entry.unread) return false
    if (options.pinnedOnly && !entry.pinned) return false
    if (options.hideEmpty && entry.turnCount === 0) return false
    if (cutoff > 0) {
      const updated = Date.parse(entry.updatedAt)
      if (Number.isFinite(updated) && updated < cutoff) return false
    }
    return true
  })
}

export function buildSessionGroups(
  sessions: readonly SessionSummary[],
  options: SessionListViewOptions,
  context: SessionGroupingContext,
): SessionGroup[] {
  const sorted = filterSessions(sessions, options, context.now)
    .toSorted((a, b) => compareSessions(a, b, options, context.language))
  if (!sorted.length) return []

  if (options.groupBy === 'none') {
    return [{ id: 'all', label: '', entries: sorted }]
  }

  if (options.groupBy === 'project') {
    const buckets = new Map<string, SessionGroup>()
    for (const entry of sorted) {
      const key = entry.projectId ?? ''
      let group = buckets.get(key)
      if (!group) {
        const label = entry.projectId
          ? context.projectNames.get(entry.projectId) ?? context.labels.unavailable
          : context.labels.defaultProject
        group = { id: 'project:' + (key || 'default'), label, entries: [] }
        buckets.set(key, group)
      }
      group.entries.push(entry)
    }
    return [...buckets.values()].toSorted((a, b) => {
      const aLatest = a.entries[0]?.updatedAt ?? ''
      const bLatest = b.entries[0]?.updatedAt ?? ''
      return bLatest.localeCompare(aLatest) || a.label.localeCompare(b.label, context.language)
    })
  }

  const active: SessionSummary[] = []
  const needsAttention: SessionSummary[] = []
  const recent: SessionSummary[] = []
  for (const entry of sorted) {
    if (entry.active) active.push(entry)
    else if (entry.unread || entry.turnCount === 0) needsAttention.push(entry)
    else recent.push(entry)
  }

  return [
    { id: 'status:active', label: context.labels.active, entries: active },
    { id: 'status:attention', label: context.labels.needsAttention, entries: needsAttention },
    { id: 'status:recent', label: context.labels.recent, entries: recent },
  ].filter((group) => group.entries.length > 0)
}
