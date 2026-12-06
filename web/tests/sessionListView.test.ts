import { describe, expect, it } from 'vite-plus/test'

import {
  activeSessionFilterCount,
  buildSessionGroups,
  defaultSessionListView,
} from '../src/features/sessions/sessionListView'
import type { SessionGroupingContext } from '../src/features/sessions/sessionListView'
import type { SessionSummary } from '../src/features/sessions/sessionModels'

const now = Date.parse('2026-12-06T12:00:00Z')

const context: SessionGroupingContext = {
  now,
  language: 'en-US',
  projectNames: new Map([['p1', 'Router'], ['p2', 'Docs']]),
  labels: {
    active: 'Running',
    needsAttention: 'Needs attention',
    recent: 'Recent',
    defaultProject: 'Default',
    unavailable: 'Unknown',
  },
}

function makeSession(overrides: Partial<SessionSummary> & { id: string }): SessionSummary {
  return {
    projectId: null,
    title: overrides.id,
    defaultTitle: false,
    turnCount: 3,
    updatedAt: '2026-12-06T11:00:00Z',
    pinned: false,
    active: false,
    unread: false,
    ...overrides,
  }
}

describe('sessionListView', () => {
  const sample: SessionSummary[] = [
    makeSession({ id: 'running', active: true, projectId: 'p1', updatedAt: '2026-12-06T11:50:00Z', turnCount: 5 }),
    makeSession({ id: 'unread', unread: true, projectId: 'p1', updatedAt: '2026-12-06T10:00:00Z', turnCount: 2 }),
    makeSession({ id: 'pinned', pinned: true, projectId: null, updatedAt: '2026-12-04T10:00:00Z', turnCount: 10, title: 'Alpha' }),
    makeSession({ id: 'old', projectId: 'p2', updatedAt: '2026-11-01T10:00:00Z', turnCount: 1, title: 'Zeta' }),
    makeSession({ id: 'empty', projectId: null, updatedAt: '2026-12-06T09:00:00Z', turnCount: 0, title: 'Blank' }),
  ]

  it('groups by status and hides empty groups', () => {
    const groups = buildSessionGroups(sample.filter((s) => !s.active), defaultSessionListView, context)
    expect(groups.map((g) => g.id)).toEqual(['status:attention', 'status:recent'])
    expect(groups[0]?.entries.map((e) => e.id)).toEqual(['unread', 'empty'])
    expect(groups[1]?.entries.map((e) => e.id)).toEqual(['pinned', 'old'])
  })

  it('groups by project ordered by latest activity', () => {
    const groups = buildSessionGroups(sample, { ...defaultSessionListView, groupBy: 'project' }, context)
    expect(groups.map((g) => g.label)).toEqual(['Router', 'Default', 'Docs'])
    expect(groups[0]?.entries.map((e) => e.id)).toEqual(['running', 'unread'])
    expect(groups[1]?.entries.map((e) => e.id)).toEqual(['pinned', 'empty'])
  })

  it('supports flat mode and sorting by title or turns', () => {
    const byTitle = buildSessionGroups(sample, {
      ...defaultSessionListView, groupBy: 'none', sortBy: 'title', pinnedFirst: false,
    }, context)
    expect(byTitle).toHaveLength(1)
    expect(byTitle[0]?.label).toBe('')
    expect(byTitle[0]?.entries.map((e) => e.id)).toEqual(['pinned', 'empty', 'running', 'unread', 'old'])

    const byTurns = buildSessionGroups(sample, {
      ...defaultSessionListView, groupBy: 'none', sortBy: 'turns', pinnedFirst: false,
    }, context)
    expect(byTurns[0]?.entries.map((e) => e.id)).toEqual(['pinned', 'running', 'unread', 'old', 'empty'])
  })

  it('applies activity window, unread, pinned, and hideEmpty filters', () => {
    const recent24h = buildSessionGroups(sample, {
      ...defaultSessionListView, groupBy: 'none', activityWindow: '24h', hideEmpty: true,
    }, context)
    expect(recent24h[0]?.entries.map((e) => e.id)).toEqual(['running', 'unread'])
    expect(activeSessionFilterCount({ ...defaultSessionListView, activityWindow: '24h', hideEmpty: true })).toBe(2)

    const pinnedOnly = buildSessionGroups(sample, {
      ...defaultSessionListView, groupBy: 'none', pinnedOnly: true,
    }, context)
    expect(pinnedOnly[0]?.entries.map((e) => e.id)).toEqual(['pinned'])
  })
})
