import { parseMarkdownDocument } from '../../shared/markdown'
import type { TextRevealState } from '../../shared/markdownReveal'
import { isBodyTextPart, unfoldedSucceededIndex } from './agentMessageParts'
import type { AgentSession, RunStatus, Turn, TurnPart } from './sessionModels'
import {
  advanceTextTrack,
  advanceThinkingDetails,
  cloneTrack,
  collectTurns,
  createEmptyTrack,
  createTurnState,
  MAX_TICK_DT_MS,
  MIN_REMAINING_MS,
  MIN_UNITS_PER_SEC,
  remainingTextUnits,
  RUNNING_PACE_MS,
  SETTLE_CATCHUP_MS,
  snapTurnState,
  snapTurnToTargets,
  syncThinkingDetails,
  toTextRevealState,
  trackCoveredUnits,
  updateTextTrack,
} from './transcriptTracks'
import type { TurnPaceState } from './transcriptTracks'

export interface TurnRevealState {
  revealing: boolean
  output?: TextRevealState
  parts?: ReadonlyMap<number, TextRevealState>
  enteringParts?: ReadonlySet<number>
}

interface PacedProjection {
  session: AgentSession | null
  reveals: ReadonlyMap<string, TurnRevealState>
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
    let state = this.turns.get(turn.id)
    const isNew = !state
    if (!state) {
      state = createTurnState(turn.status, now)
      this.turns.set(turn.id, state)
    }
    return this.applyTurnTargets(state, turn, now, snapAll || (isNew && turn.status !== 'RUNNING'), isNew)
  }

  private applyTurnTargets(state: TurnPaceState, turn: Turn, now: number, snapAll: boolean, isNew: boolean): boolean {
    const prevStatus = state.status
    state.status = turn.status
    if (turn.status === 'FAILED' || turn.status === 'STOPPED' || turn.status === 'QUEUED' || snapAll) {
      snapTurnToTargets(state, turn, now)
      return false
    }
    state.live = true
    if (turn.status === 'RUNNING') {
      this.syncRunningBody(state, turn.parts, now)
      const blocker = this.blockingBodyIndex(state)
      syncThinkingDetails(state, turn.parts, RUNNING_PACE_MS, now, false, blocker)
      return this.isTurnPending(state)
    }
    return this.applySucceededTargets(state, turn, prevStatus, isNew, now)
  }

  private syncRunningBody(state: TurnPaceState, parts: TurnPart[], now: number): void {
    const nextOrder: number[] = []
    for (const [index, part] of parts.entries()) {
      if (isBodyTextPart(part)) nextOrder.push(index)
    }
    const orderSet = new Set(nextOrder)
    for (const key of state.bodyParts.keys()) {
      if (!orderSet.has(key)) state.bodyParts.delete(key)
    }
    let workAdded = false
    for (const index of nextOrder) {
      const nextDoc = parseMarkdownDocument(parts[index]?.text ?? '')
      let track = state.bodyParts.get(index)
      if (!track) {
        track = createEmptyTrack()
        state.bodyParts.set(index, track)
      }
      const prevPlain = track.doc.plainText
      const prevCovered = trackCoveredUnits(track)
      updateTextTrack(track, nextDoc, false, RUNNING_PACE_MS)
      if (remainingTextUnits(track) > 0 && (trackCoveredUnits(track) > prevCovered || nextDoc.plainText !== prevPlain)) {
        workAdded = true
      }
    }
    state.bodyOrder = nextOrder
    state.outputTrack = null
    if (workAdded) state.bodyDeadline = now + RUNNING_PACE_MS
  }

  private applySucceededTargets(state: TurnPaceState, turn: Turn, prevStatus: RunStatus, isNew: boolean, now: number): boolean {
    const hasOutput = !!turn.output.trim()
    const unfolded = unfoldedSucceededIndex(turn)
    const prevIdx = state.bodyOrder.at(-1)
    const prevBody = prevIdx !== undefined ? state.bodyParts.get(prevIdx) : undefined
    if (!isNew && prevStatus === 'SUCCEEDED') {
      if (this.keepSucceededCatchup(state, turn, hasOutput, unfolded, now)) {
        return this.isTurnPending(state)
      }
      state.enteringParts.clear()
      snapTurnToTargets(state, turn, now)
      return false
    }
    const canReveal = !isNew && (prevStatus === 'RUNNING' || prevStatus === 'QUEUED') && (hasOutput || unfolded >= 0)
    if (!canReveal) {
      snapTurnToTargets(state, turn, now)
      return false
    }
    if (hasOutput) {
      const carry = prevStatus === 'RUNNING' && prevBody ? cloneTrack(prevBody) : createEmptyTrack()
      updateTextTrack(carry, parseMarkdownDocument(turn.output), false, SETTLE_CATCHUP_MS)
      state.outputTrack = carry
      state.bodyParts.clear()
      state.bodyOrder = []
    } else if (unfolded >= 0) {
      const existing = state.bodyParts.get(unfolded)
      const track = existing ? cloneTrack(existing) : createEmptyTrack()
      updateTextTrack(track, parseMarkdownDocument(turn.parts[unfolded]?.text ?? ''), false, SETTLE_CATCHUP_MS)
      state.bodyParts.clear()
      state.bodyParts.set(unfolded, track)
      state.bodyOrder = [unfolded]
      state.outputTrack = null
    }
    if (this.isBodyPending(state)) state.bodyDeadline = now + SETTLE_CATCHUP_MS
    else state.enteringParts.clear()
    syncThinkingDetails(state, turn.parts, SETTLE_CATCHUP_MS, now, false, this.blockingBodyIndex(state))
    return this.isTurnPending(state)
  }

  private keepSucceededCatchup(state: TurnPaceState, turn: Turn, hasOutput: boolean, unfolded: number, now: number): boolean {
    if (!this.isTurnPending(state)) return false
    if (hasOutput && state.outputTrack?.doc.plainText === parseMarkdownDocument(turn.output).plainText) {
      syncThinkingDetails(state, turn.parts, SETTLE_CATCHUP_MS, now, false, undefined)
      return true
    }
    if (!hasOutput && unfolded >= 0) {
      const track = state.bodyParts.get(unfolded)
      const nextDoc = parseMarkdownDocument(turn.parts[unfolded]?.text ?? '')
      if (track && state.bodyOrder.length === 1 && state.bodyOrder[0] === unfolded && track.doc.plainText === nextDoc.plainText) {
        syncThinkingDetails(state, turn.parts, SETTLE_CATCHUP_MS, now, false, this.blockingBodyIndex(state))
        return true
      }
    }
    return false
  }

  advance(now: number): boolean {
    const dt = Math.max(0, Math.min(MAX_TICK_DT_MS, now - this.lastTick))
    this.lastTick = now
    let pending = false
    for (const state of this.turns.values()) {
      this.advanceBody(state, dt, now)
      advanceThinkingDetails(state, dt, now, this.blockingBodyIndex(state))
      if (this.isTurnPending(state)) pending = true
    }
    return pending
  }

  private advanceBody(state: TurnPaceState, dtMs: number, now: number): void {
    const remaining = this.remainingBodyUnits(state)
    if (remaining <= 0 || dtMs <= 0) return
    const remainingSec = Math.max(MIN_REMAINING_MS, state.bodyDeadline - now) / 1000
    const rate = Math.max(MIN_UNITS_PER_SEC, remaining / remainingSec)
    let budget = rate * (dtMs / 1000)
    if (state.outputTrack) {
      advanceTextTrack(state.outputTrack, budget)
      return
    }
    for (const index of state.bodyOrder) {
      if (budget <= 0) break
      const track = state.bodyParts.get(index)
      if (track) budget = advanceTextTrack(track, budget)
    }
  }

  snapAll(): void {
    for (const state of this.turns.values()) {
      snapTurnState(state)
    }
  }

  private remainingBodyUnits(state: TurnPaceState): number {
    if (state.outputTrack) return remainingTextUnits(state.outputTrack)
    let total = 0
    for (const index of state.bodyOrder) {
      const track = state.bodyParts.get(index)
      if (track) total += remainingTextUnits(track)
    }
    return total
  }

  private blockingBodyIndex(state: TurnPaceState): number | undefined {
    for (const index of state.bodyOrder) {
      const track = state.bodyParts.get(index)
      if (track && remainingTextUnits(track) > 0) return index
    }
    return undefined
  }

  private isBodyPending(state: TurnPaceState): boolean {
    if (state.outputTrack && remainingTextUnits(state.outputTrack) > 0) return true
    return this.blockingBodyIndex(state) !== undefined
  }

  private isTurnPending(state: TurnPaceState): boolean {
    if (this.isBodyPending(state)) return true
    for (const entry of state.thinkingParts.values()) {
      if (remainingTextUnits(entry.track) > 0) return true
    }
    for (const tok of state.tokenTracks.values()) {
      if (tok.cursor < tok.target) return true
    }
    return false
  }

  project(session: AgentSession | null): PacedProjection {
    if (!session) return { session: null, reveals: new Map() }
    const reveals = new Map<string, TurnRevealState>()
    let anyChanged = false
    const turns = session.turns.map((turn) => {
      const projected = this.projectTurn(turn, reveals)
      if (projected !== turn) anyChanged = true
      return projected
    })
    let earlierTurn = session.earlierTurn
    if (earlierTurn) {
      const projectedEarlier = this.projectTurn(earlierTurn, reveals)
      if (projectedEarlier !== earlierTurn) {
        earlierTurn = projectedEarlier
        anyChanged = true
      }
    }
    if (!anyChanged) return { session, reveals }
    return { session: { ...session, turns, earlierTurn }, reveals }
  }

  private projectTurn(turn: Turn, reveals: Map<string, TurnRevealState>): Turn {
    const state = this.turns.get(turn.id)
    if (!state) return turn
    const blocker = this.blockingBodyIndex(state)
    const revealing = this.isBodyPending(state)
    if (turn.status !== 'RUNNING' && !revealing) {
      state.enteringParts.clear()
    }
    const { parts, partsChanged, partReveals } = this.projectParts(state, turn, blocker)
    const outputReveal = state.outputTrack ? toTextRevealState(state.outputTrack) : undefined
    if (revealing || outputReveal || partReveals.size > 0 || state.enteringParts.size > 0) {
      reveals.set(turn.id, {
        revealing,
        output: outputReveal,
        parts: partReveals.size > 0 ? partReveals : undefined,
        enteringParts: state.enteringParts.size > 0 ? new Set(state.enteringParts) : undefined,
      })
    }
    return partsChanged ? { ...turn, parts } : turn
  }

  private projectParts(
    state: TurnPaceState,
    turn: Turn,
    blocker: number | undefined,
  ): { parts: TurnPart[]; partsChanged: boolean; partReveals: Map<number, TextRevealState> } {
    const partReveals = new Map<number, TextRevealState>()
    const nextParts: TurnPart[] = []
    let truncated = false
    let mutated = false
    for (const [index, part] of turn.parts.entries()) {
      if (blocker !== undefined && index > blocker) {
        truncated = true
        break
      }
      let nextPart = part
      if (part.kind === 'text') {
        const track = state.bodyParts.get(index)
        const reveal = track ? toTextRevealState(track) : undefined
        if (reveal) partReveals.set(index, reveal)
      } else if (part.kind !== 'failure') {
        if (state.live && !state.shownNonText.has(index)) {
          state.shownNonText.add(index)
          if (turn.status === 'RUNNING') state.enteringParts.add(index)
        }
        if (part.kind === 'thinking') {
          const entry = state.thinkingParts.get(index)
          const reveal = entry ? toTextRevealState(entry.track) : undefined
          if (reveal) partReveals.set(index, reveal)
          const tok = state.tokenTracks.get(index)
          if (tok && tok.cursor < tok.target) {
            nextPart = { ...part, estimatedTokens: Math.max(1, Math.round(tok.cursor)) }
            mutated = true
          }
        }
      }
      nextParts.push(nextPart)
    }
    const partsChanged = truncated || mutated
    return { parts: partsChanged ? nextParts : turn.parts, partsChanged, partReveals }
  }
}
