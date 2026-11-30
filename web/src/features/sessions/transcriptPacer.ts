import type { AgentSession, RunStatus, Turn, TurnPart } from './sessionApi'

const RUNNING_PACE_MS = 2_400
const SETTLE_CATCHUP_MS = 800
const MIN_CHARS_PER_SEC = 20
const MIN_TOKENS_PER_SEC = 12
const MAX_TICK_DT_MS = 250
const MIN_REMAINING_MS = 16

interface StreamTrack {
  cursor: number
  target: number
  deadline: number
  minRate: number
}

interface TurnPaceState {
  status: RunStatus
  visible: StreamTrack
  lastVisibleText: string
  details: Map<string, StreamTrack>
}

export interface PacedProjection {
  session: AgentSession | null
  revealingIds: ReadonlySet<string>
}

function safeSliceEnd(text: string, index: number): number {
  const clamped = Math.max(0, Math.min(text.length, Math.floor(index)))
  if (clamped === 0 || clamped >= text.length) return clamped
  const prev = text.charCodeAt(clamped - 1)
  const curr = text.charCodeAt(clamped)
  if (prev >= 0xd800 && prev <= 0xdbff && curr >= 0xdc00 && curr <= 0xdfff) {
    return clamped - 1
  }
  return clamped
}

function commonPrefixLength(a: string, b: string): number {
  const limit = Math.min(a.length, b.length)
  let i = 0
  while (i < limit && a.charCodeAt(i) === b.charCodeAt(i)) {
    i++
  }
  return safeSliceEnd(b, i)
}

function createTrack(target: number, deadline: number, minRate: number, snap: boolean): StreamTrack {
  return {
    cursor: snap ? target : 0,
    target,
    deadline,
    minRate,
  }
}

function updateTrack(track: StreamTrack, nextTarget: number, durationMs: number, minRate: number, now: number, snap: boolean): void {
  track.minRate = minRate
  if (snap) {
    track.cursor = nextTarget
    track.target = nextTarget
    track.deadline = now
    return
  }
  if (nextTarget < track.cursor) track.cursor = nextTarget
  if (nextTarget > track.target) track.deadline = now + durationMs
  track.target = nextTarget
}

function advanceTrack(track: StreamTrack, dtMs: number, now: number): boolean {
  if (track.cursor >= track.target) return false
  const remaining = track.target - track.cursor
  const remainingSec = Math.max(MIN_REMAINING_MS, track.deadline - now) / 1000
  const rate = Math.max(track.minRate, remaining / remainingSec)
  track.cursor = Math.min(track.target, track.cursor + rate * (dtMs / 1000))
  return track.cursor < track.target
}

function snapTrack(track: StreamTrack): void {
  track.cursor = track.target
}

function sumVisibleTextLength(parts: TurnPart[]): number {
  let total = 0
  for (const part of parts) {
    if (part.kind === 'text') total += part.text?.length ?? 0
  }
  return total
}

function detailTargets(parts: TurnPart[]): Map<string, { target: number; minRate: number }> {
  const targets = new Map<string, { target: number; minRate: number }>()
  for (const [index, part] of parts.entries()) {
    if (part.kind === 'thinking') {
      targets.set('thinking:' + index, { target: part.text?.length ?? 0, minRate: MIN_CHARS_PER_SEC })
      if (part.estimatedTokens !== undefined) {
        targets.set('tokens:' + index, { target: part.estimatedTokens, minRate: MIN_TOKENS_PER_SEC })
      }
    } else if (part.kind === 'tool') {
      targets.set('tool:' + index, { target: part.output?.length ?? 0, minRate: MIN_CHARS_PER_SEC })
    }
  }
  return targets
}

function unfoldedSucceededIndex(turn: Turn): number {
  if (turn.output.trim()) return -1
  return turn.parts.findLastIndex((part) => part.kind === 'text' && !!part.text?.trim())
}

function sliceVisibleParts(parts: TurnPart[], budget: number): { texts: Map<number, string>; lastNonEmpty: string } {
  let remaining = Math.max(0, Math.floor(budget))
  const texts = new Map<number, string>()
  let lastNonEmpty = ''
  for (const [index, part] of parts.entries()) {
    if (part.kind !== 'text') continue
    const full = part.text ?? ''
    let shown = ''
    if (remaining >= full.length) {
      shown = full
      remaining -= full.length
    } else if (remaining > 0) {
      shown = full.slice(0, safeSliceEnd(full, remaining))
      remaining = 0
    }
    texts.set(index, shown)
    if (full.trim()) lastNonEmpty = shown
  }
  return { texts, lastNonEmpty }
}

function collectTurns(session: AgentSession): Turn[] {
  return session.earlierTurn ? [session.earlierTurn, ...session.turns] : session.turns
}

function syncDetails(state: TurnPaceState, parts: TurnPart[], durationMs: number, now: number, snap: boolean): void {
  const targets = detailTargets(parts)
  for (const key of state.details.keys()) {
    if (!targets.has(key)) state.details.delete(key)
  }
  for (const [key, spec] of targets) {
    const existing = state.details.get(key)
    if (!existing) {
      state.details.set(key, createTrack(spec.target, now + durationMs, spec.minRate, snap))
    } else {
      updateTrack(existing, spec.target, durationMs, spec.minRate, now, snap)
    }
  }
}

export class TranscriptPacer {
  private sessionId: string | null = null
  private lastTick = 0
  private readonly turns = new Map<string, TurnPaceState>()

  sync(session: AgentSession | null, now: number, instant = false): boolean {
    if (!session) {
      this.sessionId = null
      this.turns.clear()
      this.lastTick = now
      return false
    }
    const isInitialSession = this.sessionId !== session.id
    if (isInitialSession) {
      this.sessionId = session.id
      this.turns.clear()
    }
    this.lastTick = now
    const turns = collectTurns(session)
    const activeIds = new Set(turns.map((turn) => turn.id))
    for (const id of this.turns.keys()) {
      if (!activeIds.has(id)) this.turns.delete(id)
    }
    let pending = false
    for (const turn of turns) {
      if (this.syncTurn(turn, now, isInitialSession || instant)) pending = true
    }
    return pending
  }

  private syncTurn(turn: Turn, now: number, snapAll: boolean): boolean {
    const existing = this.turns.get(turn.id)
    if (!existing) {
      const snapNew = snapAll || turn.status !== 'RUNNING'
      const state: TurnPaceState = {
        status: turn.status,
        visible: createTrack(0, now, MIN_CHARS_PER_SEC, snapNew),
        lastVisibleText: '',
        details: new Map(),
      }
      this.turns.set(turn.id, state)
      return this.applyTurnTargets(state, turn, now, snapNew, true)
    }
    return this.applyTurnTargets(existing, turn, now, snapAll, false)
  }

  private applyTurnTargets(state: TurnPaceState, turn: Turn, now: number, snapAll: boolean, isNew: boolean): boolean {
    const prevStatus = state.status
    state.status = turn.status
    if (turn.status === 'FAILED' || turn.status === 'STOPPED' || snapAll) {
      this.snapTurnToTargets(state, turn, now)
      return false
    }
    if (turn.status === 'QUEUED') {
      updateTrack(state.visible, 0, RUNNING_PACE_MS, MIN_CHARS_PER_SEC, now, true)
      syncDetails(state, turn.parts, RUNNING_PACE_MS, now, true)
      state.lastVisibleText = ''
      return false
    }
    if (turn.status === 'RUNNING') {
      updateTrack(state.visible, sumVisibleTextLength(turn.parts), RUNNING_PACE_MS, MIN_CHARS_PER_SEC, now, false)
      syncDetails(state, turn.parts, RUNNING_PACE_MS, now, false)
      state.lastVisibleText = sliceVisibleParts(turn.parts, state.visible.cursor).lastNonEmpty
      return this.isTurnPending(state)
    }
    return this.applySucceededTargets(state, turn, prevStatus, isNew, now)
  }

  private applySucceededTargets(state: TurnPaceState, turn: Turn, prevStatus: RunStatus, isNew: boolean, now: number): boolean {
    const unfolded = unfoldedSucceededIndex(turn)
    const fullText = turn.output.trim() ? turn.output : (unfolded >= 0 ? (turn.parts[unfolded]?.text ?? '') : '')
    if (!isNew && prevStatus === 'SUCCEEDED' && state.visible.cursor < state.visible.target && state.visible.target === fullText.length) {
      syncDetails(state, turn.parts, SETTLE_CATCHUP_MS, now, false)
      return this.isTurnPending(state)
    }
    const canReveal = !isNew && (prevStatus === 'RUNNING' || prevStatus === 'QUEUED') && fullText.length > 0
    if (!canReveal) {
      this.snapTurnToTargets(state, turn, now)
      return false
    }
    const carried = prevStatus === 'RUNNING' ? commonPrefixLength(state.lastVisibleText, fullText) : 0
    state.visible.cursor = carried
    state.visible.target = fullText.length
    state.visible.deadline = now + SETTLE_CATCHUP_MS
    state.visible.minRate = MIN_CHARS_PER_SEC
    state.lastVisibleText = fullText.slice(0, carried)
    syncDetails(state, turn.parts, SETTLE_CATCHUP_MS, now, false)
    return this.isTurnPending(state)
  }

  private snapTurnToTargets(state: TurnPaceState, turn: Turn, now: number): void {
    const unfolded = unfoldedSucceededIndex(turn)
    let visibleTarget = 0
    if (turn.status === 'RUNNING') visibleTarget = sumVisibleTextLength(turn.parts)
    else if (turn.output.trim()) visibleTarget = turn.output.length
    else if (unfolded >= 0) visibleTarget = turn.parts[unfolded]?.text?.length ?? 0
    updateTrack(state.visible, visibleTarget, 0, MIN_CHARS_PER_SEC, now, true)
    syncDetails(state, turn.parts, 0, now, true)
    state.lastVisibleText = turn.status === 'RUNNING'
      ? sliceVisibleParts(turn.parts, state.visible.cursor).lastNonEmpty
      : turn.output
  }

  advance(now: number): boolean {
    const dt = Math.max(0, Math.min(MAX_TICK_DT_MS, now - this.lastTick))
    this.lastTick = now
    let pending = false
    for (const state of this.turns.values()) {
      if (advanceTrack(state.visible, dt, now)) pending = true
      for (const track of state.details.values()) {
        if (advanceTrack(track, dt, now)) pending = true
      }
    }
    return pending
  }

  snapAll(): void {
    for (const state of this.turns.values()) {
      snapTrack(state.visible)
      for (const track of state.details.values()) {
        snapTrack(track)
      }
    }
  }

  private isTurnPending(state: TurnPaceState): boolean {
    if (state.visible.cursor < state.visible.target) return true
    for (const track of state.details.values()) {
      if (track.cursor < track.target) return true
    }
    return false
  }

  project(session: AgentSession | null): PacedProjection {
    if (!session) return { session: null, revealingIds: new Set() }
    const revealingIds = new Set<string>()
    let anyChanged = false
    const turns = session.turns.map((turn) => {
      const projected = this.projectTurn(turn, revealingIds)
      if (projected !== turn) anyChanged = true
      return projected
    })
    let earlierTurn = session.earlierTurn
    if (earlierTurn) {
      const projectedEarlier = this.projectTurn(earlierTurn, revealingIds)
      if (projectedEarlier !== earlierTurn) {
        earlierTurn = projectedEarlier
        anyChanged = true
      }
    }
    if (!anyChanged) return { session, revealingIds }
    return {
      session: { ...session, turns, earlierTurn },
      revealingIds,
    }
  }

  private projectTurn(turn: Turn, revealingIds: Set<string>): Turn {
    const state = this.turns.get(turn.id)
    if (!state || !this.isTurnPending(state)) return turn
    if (turn.status === 'SUCCEEDED' && state.visible.cursor < state.visible.target) {
      revealingIds.add(turn.id)
    }
    const parts = this.projectParts(state, turn)
    let output = turn.output
    if (turn.status === 'SUCCEEDED' && turn.output.trim() && state.visible.cursor < state.visible.target) {
      output = turn.output.slice(0, safeSliceEnd(turn.output, state.visible.cursor))
    }
    if (turn.status === 'RUNNING') {
      state.lastVisibleText = sliceVisibleParts(turn.parts, state.visible.cursor).lastNonEmpty
    } else if (turn.status === 'SUCCEEDED') {
      const unfolded = unfoldedSucceededIndex(turn)
      state.lastVisibleText = turn.output.trim() ? output : (unfolded >= 0 ? (parts[unfolded]?.text ?? '') : '')
    }
    return { ...turn, output, parts }
  }

  private projectParts(state: TurnPaceState, turn: Turn): TurnPart[] {
    const isRunning = turn.status === 'RUNNING'
    const unfolded = turn.status === 'SUCCEEDED' ? unfoldedSucceededIndex(turn) : -1
    const visibleSlice = isRunning ? sliceVisibleParts(turn.parts, state.visible.cursor).texts : null
    const nextParts: TurnPart[] = []
    for (const [index, part] of turn.parts.entries()) {
      const projected = this.projectSinglePart(state, part, index, isRunning, unfolded, visibleSlice)
      if (projected) nextParts.push(projected)
    }
    return nextParts
  }

  private projectSinglePart(
    state: TurnPaceState,
    part: TurnPart,
    index: number,
    isRunning: boolean,
    unfoldedSucceeded: number,
    visibleSlice: Map<number, string> | null,
  ): TurnPart | null {
    if (part.kind === 'text') {
      if (isRunning && visibleSlice) {
        const shown = visibleSlice.get(index) ?? ''
        const full = part.text ?? ''
        if (full.length > 0 && shown.length === 0) return null
        return shown === full ? part : { ...part, text: shown }
      }
      if (index === unfoldedSucceeded && state.visible.cursor < state.visible.target) {
        const full = part.text ?? ''
        return { ...part, text: full.slice(0, safeSliceEnd(full, state.visible.cursor)) }
      }
      return part
    }
    if (part.kind === 'thinking') {
      return this.projectThinkingPart(state, part, index)
    }
    if (part.kind === 'tool') {
      return this.projectToolPart(state, part, index)
    }
    return part
  }

  private projectThinkingPart(state: TurnPaceState, part: TurnPart, index: number): TurnPart {
    const textTrack = state.details.get('thinking:' + index)
    const tokenTrack = state.details.get('tokens:' + index)
    const nextText = textTrack && textTrack.cursor < textTrack.target
      ? (part.text ?? '').slice(0, safeSliceEnd(part.text ?? '', textTrack.cursor))
      : part.text
    const nextTokens = tokenTrack && tokenTrack.cursor < tokenTrack.target
      ? Math.max(1, Math.round(tokenTrack.cursor))
      : part.estimatedTokens
    if (nextText === part.text && nextTokens === part.estimatedTokens) return part
    return { ...part, text: nextText, estimatedTokens: nextTokens }
  }

  private projectToolPart(state: TurnPaceState, part: TurnPart, index: number): TurnPart {
    const track = state.details.get('tool:' + index)
    if (!track || track.cursor >= track.target) return part
    const full = part.output ?? ''
    return { ...part, output: full.slice(0, safeSliceEnd(full, track.cursor)) }
  }
}
