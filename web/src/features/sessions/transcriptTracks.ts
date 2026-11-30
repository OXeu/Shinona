import { commonPrefixUnits, parseMarkdownDocument } from '../../shared/markdown'
import type { MarkdownDocument, RevealWave, TextRevealState } from '../../shared/markdown'
import type { AgentSession, RunStatus, Turn, TurnPart } from './sessionApi'

export const RUNNING_PACE_MS = 2_400
export const SETTLE_CATCHUP_MS = 800
export const MIN_UNITS_PER_SEC = 42
export const MAX_TICK_DT_MS = 250
export const MIN_REMAINING_MS = 16

const MIN_TOKENS_PER_SEC = 12
const FADE_TIME_SEC = 0.42
const MIN_FADE_UNITS = 22
const MAX_FADE_UNITS = 120

export interface TextTrack {
  doc: MarkdownDocument
  settled: number
  waves: RevealWave[]
}

interface DetailTextEntry {
  track: TextTrack
  deadline: number
  blocked: boolean
}

interface NumericTrack {
  cursor: number
  target: number
  deadline: number
  blocked: boolean
}

export interface TurnPaceState {
  status: RunStatus
  live: boolean
  bodyDeadline: number
  bodyParts: Map<number, TextTrack>
  bodyOrder: number[]
  outputTrack: TextTrack | null
  thinkingParts: Map<number, DetailTextEntry>
  tokenTracks: Map<number, NumericTrack>
  shownNonText: Set<number>
  enteringParts: Set<number>
}

const EMPTY_DOC = parseMarkdownDocument('')

export function createTurnState(status: RunStatus, now: number): TurnPaceState {
  return {
    status,
    live: false,
    bodyDeadline: now,
    bodyParts: new Map(),
    bodyOrder: [],
    outputTrack: null,
    thinkingParts: new Map(),
    tokenTracks: new Map(),
    shownNonText: new Set(),
    enteringParts: new Set(),
  }
}

export function createEmptyTrack(): TextTrack {
  return { doc: EMPTY_DOC, settled: 0, waves: [] }
}

export function cloneTrack(track: TextTrack): TextTrack {
  return {
    doc: track.doc,
    settled: track.settled,
    waves: track.waves.map((wave) => ({ ...wave })),
  }
}

export function trackCoveredUnits(track: TextTrack): number {
  const last = track.waves.at(-1)
  return last ? last.to : track.settled
}

export function remainingTextUnits(track: TextTrack): number {
  let max = 0
  for (const wave of track.waves) {
    const remaining = wave.to + wave.fadeSpan - wave.edge
    if (remaining > max) max = remaining
  }
  return max
}

function computeFadeSpan(workUnits: number, durationMs: number): number {
  const durSec = Math.max(0.2, durationMs / 1000)
  const fadeSec = Math.min(FADE_TIME_SEC, durSec * 0.4)
  const estRate = Math.max(MIN_UNITS_PER_SEC, workUnits / Math.max(0.15, durSec - fadeSec))
  return Math.max(MIN_FADE_UNITS, Math.min(MAX_FADE_UNITS, Math.round(estRate * fadeSec)))
}

function trimTrackTo(track: TextTrack, prefix: number): void {
  if (prefix < track.settled) track.settled = prefix
  const nextWaves: RevealWave[] = []
  for (const wave of track.waves) {
    if (wave.from >= prefix) break
    const to = Math.min(wave.to, prefix)
    const endEdge = to + wave.fadeSpan
    const edge = Math.min(wave.edge, endEdge)
    if (edge >= endEdge) {
      if (to > track.settled) track.settled = to
    } else {
      nextWaves.push({ from: wave.from, to, edge, fadeSpan: wave.fadeSpan })
    }
  }
  track.waves = nextWaves
}

function snapTextTrack(track: TextTrack): void {
  track.settled = track.doc.totalUnits
  track.waves = []
}

export function updateTextTrack(track: TextTrack, nextDoc: MarkdownDocument, snap: boolean, durationMs: number): void {
  const prevDoc = track.doc
  track.doc = nextDoc
  if (snap) {
    snapTextTrack(track)
    return
  }
  const prefix = commonPrefixUnits(prevDoc, nextDoc)
  if (prefix < trackCoveredUnits(track)) trimTrackTo(track, prefix)
  const covered = trackCoveredUnits(track)
  if (nextDoc.totalUnits <= covered) return
  const delta = nextDoc.totalUnits - covered
  const last = track.waves.at(-1)
  if (last && last.edge < last.to) {
    last.to = nextDoc.totalUnits
    return
  }
  const fadeSpan = computeFadeSpan(delta + remainingTextUnits(track), durationMs)
  track.waves.push({ from: covered, to: nextDoc.totalUnits, edge: covered, fadeSpan })
}

export function advanceTextTrack(track: TextTrack, step: number): number {
  const totalRemaining = remainingTextUnits(track)
  if (totalRemaining <= 0 || step <= 0) return step
  const used = Math.min(step, totalRemaining)
  for (const wave of track.waves) {
    wave.edge = Math.min(wave.to + wave.fadeSpan, wave.edge + used)
  }
  while (track.waves[0] && track.waves[0].edge >= track.waves[0].to + track.waves[0].fadeSpan) {
    const done = track.waves.shift()
    if (done && done.to > track.settled) track.settled = done.to
  }
  return step - used
}

export function toTextRevealState(track: TextTrack): TextRevealState | undefined {
  if (track.waves.length === 0) return undefined
  return {
    settled: track.settled,
    waves: track.waves.map((wave) => ({ ...wave })),
  }
}

export function isBodyTextPart(part: TurnPart): boolean {
  return part.kind === 'text' && !!part.text?.trim()
}

export function unfoldedSucceededIndex(turn: Turn): number {
  if (turn.output.trim()) return -1
  return turn.parts.findLastIndex((part) => isBodyTextPart(part))
}

export function collectTurns(session: AgentSession): Turn[] {
  return session.earlierTurn ? [session.earlierTurn, ...session.turns] : session.turns
}

function updateNumericTrack(track: NumericTrack, nextTarget: number, durationMs: number, now: number, snap: boolean): void {
  if (snap) {
    track.cursor = nextTarget
    track.target = nextTarget
    track.deadline = now
    track.blocked = false
    return
  }
  if (nextTarget < track.cursor) track.cursor = nextTarget
  if (nextTarget > track.target) track.deadline = now + durationMs
  track.target = nextTarget
}

function advanceNumericTrack(track: NumericTrack, dtMs: number, now: number): void {
  if (track.cursor >= track.target) return
  const remaining = track.target - track.cursor
  const remainingSec = Math.max(MIN_REMAINING_MS, track.deadline - now) / 1000
  const rate = Math.max(MIN_TOKENS_PER_SEC, remaining / remainingSec)
  track.cursor = Math.min(track.target, track.cursor + rate * (dtMs / 1000))
}

export function syncThinkingDetails(
  state: TurnPaceState,
  parts: TurnPart[],
  durationMs: number,
  now: number,
  snap: boolean,
  blocker: number | undefined,
): void {
  const activeIndices = new Set<number>()
  const tokenIndices = new Set<number>()
  for (const [index, part] of parts.entries()) {
    if (part.kind !== 'thinking') continue
    const blocked = blocker !== undefined && index > blocker
    activeIndices.add(index)
    const nextDoc = parseMarkdownDocument(part.text ?? '')
    let entry = state.thinkingParts.get(index)
    if (!entry) {
      entry = { track: createEmptyTrack(), deadline: now + durationMs, blocked }
      state.thinkingParts.set(index, entry)
    }
    entry.blocked = blocked
    const prevCovered = trackCoveredUnits(entry.track)
    updateTextTrack(entry.track, nextDoc, snap, durationMs)
    if (!snap && (trackCoveredUnits(entry.track) > prevCovered || entry.blocked)) {
      entry.deadline = now + durationMs
    }
    if (part.estimatedTokens !== undefined) {
      tokenIndices.add(index)
      let tok = state.tokenTracks.get(index)
      if (!tok) {
        tok = { cursor: snap ? part.estimatedTokens : 0, target: part.estimatedTokens, deadline: now + durationMs, blocked }
        state.tokenTracks.set(index, tok)
      }
      tok.blocked = blocked
      updateNumericTrack(tok, part.estimatedTokens, durationMs, now, snap)
    }
  }
  for (const key of state.thinkingParts.keys()) {
    if (!activeIndices.has(key)) state.thinkingParts.delete(key)
  }
  for (const key of state.tokenTracks.keys()) {
    if (!tokenIndices.has(key)) state.tokenTracks.delete(key)
  }
}

export function advanceThinkingDetails(
  state: TurnPaceState,
  dtMs: number,
  now: number,
  blocker: number | undefined,
): void {
  for (const [index, entry] of state.thinkingParts) {
    if (blocker !== undefined && index > blocker) continue
    if (entry.blocked) {
      entry.blocked = false
      entry.deadline = now + RUNNING_PACE_MS
    }
    const rem = remainingTextUnits(entry.track)
    if (rem <= 0) continue
    const remainingSec = Math.max(MIN_REMAINING_MS, entry.deadline - now) / 1000
    const rate = Math.max(MIN_UNITS_PER_SEC, rem / remainingSec)
    advanceTextTrack(entry.track, rate * (dtMs / 1000))
  }
  for (const [index, tok] of state.tokenTracks) {
    if (blocker !== undefined && index > blocker) continue
    if (tok.blocked) {
      tok.blocked = false
      tok.deadline = now + RUNNING_PACE_MS
    }
    advanceNumericTrack(tok, dtMs, now)
  }
}

export function snapTurnToTargets(state: TurnPaceState, turn: Turn, now: number): void {
  state.live = false
  state.bodyDeadline = now
  state.bodyParts.clear()
  state.bodyOrder = []
  state.outputTrack = null
  state.enteringParts.clear()
  state.shownNonText.clear()
  if (turn.status !== 'QUEUED') {
    for (const [index, part] of turn.parts.entries()) {
      if (part.kind !== 'text' && part.kind !== 'failure') state.shownNonText.add(index)
    }
  }
  const unfolded = unfoldedSucceededIndex(turn)
  if (turn.status === 'RUNNING') {
    for (const [index, part] of turn.parts.entries()) {
      if (!isBodyTextPart(part)) continue
      const track: TextTrack = { doc: parseMarkdownDocument(part.text ?? ''), settled: 0, waves: [] }
      snapTextTrack(track)
      state.bodyParts.set(index, track)
      state.bodyOrder.push(index)
    }
  } else if (turn.output.trim()) {
    const track: TextTrack = { doc: parseMarkdownDocument(turn.output), settled: 0, waves: [] }
    snapTextTrack(track)
    state.outputTrack = track
  } else if (unfolded >= 0) {
    const track: TextTrack = { doc: parseMarkdownDocument(turn.parts[unfolded]?.text ?? ''), settled: 0, waves: [] }
    snapTextTrack(track)
    state.bodyParts.set(unfolded, track)
    state.bodyOrder = [unfolded]
  }
  syncThinkingDetails(state, turn.parts, 0, now, true, undefined)
}

export function snapTurnState(state: TurnPaceState): void {
  state.live = false
  state.enteringParts.clear()
  if (state.outputTrack) snapTextTrack(state.outputTrack)
  for (const track of state.bodyParts.values()) snapTextTrack(track)
  for (const entry of state.thinkingParts.values()) {
    entry.blocked = false
    snapTextTrack(entry.track)
  }
  for (const tok of state.tokenTracks.values()) {
    tok.blocked = false
    tok.cursor = tok.target
  }
}
