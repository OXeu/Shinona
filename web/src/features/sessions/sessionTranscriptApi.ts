import { create, fromBinary, toBinary } from '@bufbuild/protobuf'

import { request, requestBinary, withRequestTimeout } from '../../shared/http'
import { decodeRunOptions, decodeSandboxSettings, decodeSessionSummary, decodeTurn } from './wire/sessionMessages'
import {
  TranscriptPageSchema,
  TranscriptStopCode as ProtoTranscriptStopCode,
  TranscriptSyncRequestSchema,
  TranscriptSyncResponseSchema,
} from './wire/session_transfer_pb'

import type { AgentSession, SandboxSettings, Turn } from './sessionModels'

type TranscriptStopCode = 'none' | 'idle' | 'not-found'
export const transcriptRequestTimeout = 15_000
const transcriptSyncTagHeader = 'X-Shinona-Sync-Tag'

interface TranscriptPage {
  session: AgentSession | null
  sandboxSettings: SandboxSettings
  stopCode: TranscriptStopCode
  runningRevision: string
  syncTag: string
  unchanged?: false
}

interface UnchangedTranscript {
  unchanged: true
  stopCode: 'none' | 'idle'
  runningRevision: string
  syncTag: string
}

function decodeStopCode(code: ProtoTranscriptStopCode, hasSession: boolean): TranscriptStopCode {
  if (!hasSession || code === ProtoTranscriptStopCode.TRANSCRIPT_STOP_NOT_FOUND) return 'not-found'
  if (code === ProtoTranscriptStopCode.TRANSCRIPT_STOP_IDLE) return 'idle'
  return 'none'
}

export async function transcriptPage(path: string, signal: AbortSignal, beforeSequence?: number): Promise<TranscriptPage> {
  const query = beforeSequence === undefined ? '' : '?beforeSequence=' + beforeSequence
  const { page, syncTag } = await withRequestTimeout(transcriptRequestTimeout, signal, async (requestSignal) => {
    const response = await request('/api/v1' + path + '/transcript' + query, undefined, requestSignal)
    if (response.headers.get('Content-Type')?.split(';', 1)[0] !== 'application/protobuf') {
      throw new Error('Unexpected transcript content type.')
    }
    const page = fromBinary(TranscriptPageSchema, new Uint8Array(await response.arrayBuffer()))
    return { page, syncTag: response.headers.get(transcriptSyncTagHeader) ?? '' }
  })
  if (!page.complete || !page.sandboxSettings) throw new Error('Incomplete transcript response.')
  return {
    session: page.session ? {
      ...decodeSessionSummary(page.session), turns: page.turns.map(decodeTurn),
      earlierTurn: page.earlierTurn && decodeTurn(page.earlierTurn),
      nextBeforeSequence: page.nextBeforeSequence, lastOptions: decodeRunOptions(page.lastOptions),
    } : null,
    sandboxSettings: decodeSandboxSettings(page.sandboxSettings),
    stopCode: decodeStopCode(page.stopCode, !!page.session),
    runningRevision: page.runningRevision,
    syncTag,
  }
}

export async function syncTranscript(
  path: string, current: AgentSession, runningRevision: string, signal: AbortSignal, syncTag: string,
): Promise<TranscriptPage | UnchangedTranscript> {
  const known = current.turns.slice(-30)
  if (current.earlierTurn) known.push(current.earlierTurn)
  const payload = new Uint8Array(toBinary(TranscriptSyncRequestSchema, create(TranscriptSyncRequestSchema, {
    includeEarlierTurn: true,
    runningRevision,
    knownTurns: known.map(({ id: turnId, updatedAt, status }) => ({ id: turnId, updatedAt, status })),
  })))
  const { sync, responseTag } = await withRequestTimeout(transcriptRequestTimeout, signal, async (requestSignal) => {
    const response = await requestBinary(
      '/api/v1' + path + '/transcript',
      'application/protobuf',
      payload,
      requestSignal,
      'POST',
      syncTag ? { [transcriptSyncTagHeader]: syncTag } : undefined,
    )
    if (response.status === 204) return { sync: null, responseTag: '' }
    if (response.headers.get('Content-Type')?.split(';', 1)[0] !== 'application/protobuf') {
      throw new Error('Unexpected transcript content type.')
    }
    const sync = fromBinary(TranscriptSyncResponseSchema, new Uint8Array(await response.arrayBuffer()))
    return { sync, responseTag: response.headers.get(transcriptSyncTagHeader) ?? '' }
  })
  if (!sync) {
    return { unchanged: true, syncTag, runningRevision, stopCode: current.active ? 'none' : 'idle' }
  }
  if (!sync.complete || !sync.sandboxSettings) throw new Error('Incomplete transcript sync response.')
  const stopCode = decodeStopCode(sync.stopCode, !!sync.session)
  const sandboxSettings = decodeSandboxSettings(sync.sandboxSettings)
  if (!sync.session || stopCode === 'not-found') {
    return { session: null, sandboxSettings, stopCode: 'not-found', runningRevision: '', syncTag: '' }
  }
  const previous = new Map(current.turns.map((turn) => [turn.id, turn]))
  if (current.earlierTurn) previous.set(current.earlierTurn.id, current.earlierTurn)
  const changes = new Map(sync.changedTurns.map((item) => [item.id, decodeTurn(item)]))
  const turns: Turn[] = []
  for (const turnId of sync.turnIds) {
    const turn = changes.get(turnId) ?? previous.get(turnId)
    if (!turn) return transcriptPage(path, signal)
    turns.push(turn)
  }
  let earlierTurn: Turn | undefined
  if (sync.earlierTurnId) {
    earlierTurn = changes.get(sync.earlierTurnId) ?? previous.get(sync.earlierTurnId)
    if (!earlierTurn) return transcriptPage(path, signal)
  }
  return {
    session: {
      ...decodeSessionSummary(sync.session),
      turns,
      earlierTurn,
      nextBeforeSequence: sync.nextBeforeSequence,
      lastOptions: decodeRunOptions(sync.lastOptions),
    },
    sandboxSettings,
    stopCode,
    runningRevision: sync.runningRevision,
    syncTag: responseTag,
  }
}
