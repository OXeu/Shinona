import { create, fromBinary, toBinary } from '@bufbuild/protobuf'

import { apiJSON, request, requestBinary } from '../../shared/http'
import { apiPeekJSON } from '../../shared/sandboxPeek'
import { projectTargetId } from './projectScope'
import type { ProjectTarget } from './projectScope'
import { decodeRunOptions, decodeSandboxSettings, decodeSessionSummary, decodeTurn } from './wire/sessionMessages'
import {
  TranscriptPageSchema,
  TranscriptStopCode as ProtoTranscriptStopCode,
  TranscriptSyncRequestSchema,
  TranscriptSyncResponseSchema,
} from './wire/session_transfer_pb'

const transcriptRequestTimeout = 15_000

function transcriptRequestSignal(scope: AbortSignal): AbortSignal {
  return AbortSignal.any([scope, AbortSignal.timeout(transcriptRequestTimeout)])
}

export type RunStatus = 'QUEUED' | 'RUNNING' | 'SUCCEEDED' | 'FAILED' | 'STOPPED'
export type Policy = 'FRESH' | 'SHARED'

export interface SandboxSettings {
  available: Policy[]
  selected: Policy | null
}

export interface SessionSummary {
  id: string
  projectId: string | null
  title: string
  defaultTitle: boolean
  turnCount: number
  updatedAt: string
  pinned: boolean
  active: boolean
  unread: boolean
}

export interface Project {
  id: string
  name: string
}

export interface SystemMessage {
  kind: string
  title?: string
  reason?: string
  source?: string
  webhookId?: string
  webhookName?: string
  caller?: string
  callerAgentId?: string
  taskId?: string
  method?: string
  path?: string
  contentType?: string
  callCount?: number
  maxCalls?: number
  pathHops?: string[]
}

export interface Turn {
  id: string
  sequence: number
  prompt: string
  system?: SystemMessage | null
  status: RunStatus
  policy: Policy | null
  output: string
  parts: TurnPart[]
  createdAt: string
  startedAt: string | null
  updatedAt: string
  model: string
  attachments: string[]
  steering: { id?: string; text: string; delivered: boolean }[]
  contextTokens: number
  contextWindow: number
  tokenUsage?: TokenUsage | null
  liveContext?: ContextUsage | null
}

interface TokenUsage {
  input: number
  cached: number
  output: number
}

interface ContextUsage {
  tokens: number
  window: number
  estimated: boolean
}

export interface TurnPart {
  kind: 'text' | 'thinking' | 'tool' | 'failure' | 'ui'
  text?: string
  tool?: string
  input?: string
  output?: string
  status?: RunStatus | ''
  estimatedTokens?: number
}

export interface AgentSession extends SessionSummary {
  turns: Turn[]
  earlierTurn?: Turn
  lastOptions?: ComposerRunOptions | null
  nextBeforeSequence?: number
}

export interface ComposerOptions {
  defaultModel: string
  models: { id: string; contextWindow: number }[]
  modelsLoading: boolean
  mcpServers: string[]
  defaults?: ComposerDefaults | null
}

export interface ComposerDefaults {
  model: string
  permission: string
  thinking: string
}

export interface ImageAttachment {
  name: string
  mediaType: string
  data: string
}

export interface ComposerRunOptions {
  model: string
  permission: string
  thinking: string
  mcpServers: string[]
  arrowJs: boolean
  a2a?: boolean
  webhook?: boolean
  tools?: string[]
  customTools?: boolean
  systemPrompt?: string
}

export interface ComposerPayload extends ComposerRunOptions {
  images: ImageAttachment[]
}

export type ComposerAction = 'send' | 'queue' | 'steer'

export type PendingMessage = { id: string; prompt: string } & (
  | { kind: 'steering'; runId: string }
  | { kind: 'queue'; attachments: string[] }
)

export type PendingAction = 'move' | 'draft' | 'delete'

interface PendingDraft {
  prompt: string
  images: ImageAttachment[]
}

function sessionPath(id: string) {
  return '/sessions/' + encodeURIComponent(id)
}

function turnPath(sessionId: string, turnId: string) {
  return sessionPath(sessionId) + '/turns/' + encodeURIComponent(turnId)
}

function steeringPath(sessionId: string, runId: string, messageId: string) {
  return turnPath(sessionId, runId) + '/steering/' + encodeURIComponent(messageId)
}

type TranscriptStopCode = 'none' | 'idle' | 'not-found'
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

async function transcriptPage(id: string, signal: AbortSignal, beforeSequence?: number): Promise<TranscriptPage> {
  const query = beforeSequence === undefined ? '' : '?beforeSequence=' + beforeSequence
  const response = await request('/api/v1' + sessionPath(id) + '/transcript' + query, undefined, transcriptRequestSignal(signal))
  if (response.headers.get('Content-Type')?.split(';', 1)[0] !== 'application/protobuf') {
    throw new Error('Unexpected transcript content type.')
  }
  const page = fromBinary(TranscriptPageSchema, new Uint8Array(await response.arrayBuffer()))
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
    syncTag: response.headers.get(transcriptSyncTagHeader) ?? '',
  }
}

async function syncTranscript(
  id: string, current: AgentSession, runningRevision: string, signal: AbortSignal, syncTag: string,
): Promise<TranscriptPage | UnchangedTranscript> {
  const known = current.turns.slice(-30)
  if (current.earlierTurn) known.push(current.earlierTurn)
  const payload = new Uint8Array(toBinary(TranscriptSyncRequestSchema, create(TranscriptSyncRequestSchema, {
    includeEarlierTurn: true,
    runningRevision,
    knownTurns: known.map(({ id: turnId, updatedAt, status }) => ({ id: turnId, updatedAt, status })),
  })))
  const response = await requestBinary(
    '/api/v1' + sessionPath(id) + '/transcript',
    'application/protobuf',
    payload,
    transcriptRequestSignal(signal),
    'POST',
    syncTag ? { [transcriptSyncTagHeader]: syncTag } : undefined,
  )
  if (response.status === 204) {
    return { unchanged: true, syncTag, runningRevision, stopCode: current.active ? 'none' : 'idle' }
  }
  if (response.headers.get('Content-Type')?.split(';', 1)[0] !== 'application/protobuf') {
    throw new Error('Unexpected transcript content type.')
  }
  const sync = fromBinary(TranscriptSyncResponseSchema, new Uint8Array(await response.arrayBuffer()))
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
    if (!turn) return transcriptPage(id, signal)
    turns.push(turn)
  }
  let earlierTurn: Turn | undefined
  if (sync.earlierTurnId) {
    earlierTurn = changes.get(sync.earlierTurnId) ?? previous.get(sync.earlierTurnId)
    if (!earlierTurn) return transcriptPage(id, signal)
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
    syncTag: response.headers.get(transcriptSyncTagHeader) ?? '',
  }
}

export const sessionApi = {
  detail: (id: string, signal: AbortSignal) => transcriptPage(id, signal),
  sync: (id: string, current: AgentSession, runningRevision: string, signal: AbortSignal, syncTag = '') =>
    syncTranscript(id, current, runningRevision, signal, syncTag),
  olderTurns: (id: string, beforeSequence: number, signal: AbortSignal) =>
    transcriptPage(id, signal, beforeSequence),
  create: (project: ProjectTarget, signal?: AbortSignal) =>
    apiJSON<SessionSummary>('/sessions', 'POST', signal, { projectId: projectTargetId(project) }),
  createProject: (name: string, signal: AbortSignal) =>
    apiJSON<Project>('/projects', 'POST', signal, { name }),
  renameProject: (id: string, name: string, signal: AbortSignal) =>
    apiJSON<Project>('/projects/' + encodeURIComponent(id), 'PATCH', signal, { name }),
  removeProject: (id: string, signal: AbortSignal) =>
    apiPeekJSON<void>('/projects/' + encodeURIComponent(id), 'DELETE', signal),
  update: (id: string, changes: { title?: string; pinned?: boolean }) =>
    apiJSON<SessionSummary>(sessionPath(id), 'PATCH', undefined, changes),
  archive: (id: string) =>
    apiJSON<void>(sessionPath(id), 'DELETE'),
  markRead: (id: string, through: number, throughId: string, signal: AbortSignal) =>
    apiJSON<void>(sessionPath(id) + '/read-marker', 'PUT', transcriptRequestSignal(signal), { through, throughId }),
  revert: (sessionId: string, turnId: string, expectedHeadId: string, signal: AbortSignal) =>
    apiJSON<{ session: SessionSummary; prompt: string; images: ImageAttachment[] }>(
      turnPath(sessionId, turnId) + '/revert', 'POST', signal, { expectedHeadId }),
  composerOptions: (signal: AbortSignal) =>
    apiJSON<ComposerOptions>('/composer/options', 'GET', signal),
  saveComposerDefaults: (input: ComposerDefaults, signal: AbortSignal) =>
    apiJSON<ComposerDefaults>('/composer/defaults', 'PUT', signal, input),
  submit: (sessionId: string, prompt: string, payload: ComposerPayload, queue: boolean, signal: AbortSignal) =>
    apiJSON<Turn>(sessionPath(sessionId) + '/turns', 'POST', signal, { prompt, payload, queue }),
  retry: (sessionId: string, turnId: string, options: ComposerRunOptions, signal: AbortSignal) =>
    apiJSON<Turn>(turnPath(sessionId, turnId) + '/retry', 'POST', signal, { options }),
  steer: (sessionId: string, runId: string, prompt: string, signal: AbortSignal) =>
    apiJSON<void>(turnPath(sessionId, runId) + '/steering', 'POST', signal, { prompt }),
  queueSteering: (sessionId: string, runId: string, messageId: string, options: ComposerRunOptions, signal: AbortSignal) =>
    apiJSON<void>(steeringPath(sessionId, runId, messageId) + '/queue', 'POST', signal, { options }),
  steerQueued: (sessionId: string, turnId: string, runId: string, signal: AbortSignal) =>
    apiJSON<void>(turnPath(sessionId, turnId) + '/steer', 'POST', signal, { runId }),
  takePending: (sessionId: string, message: PendingMessage, signal: AbortSignal) =>
    apiJSON<PendingDraft>(message.kind === 'steering' ? steeringPath(sessionId, message.runId, message.id) :
      turnPath(sessionId, message.id) + '/queue', 'DELETE', signal),
  stop: (sessionId: string, runId: string, signal: AbortSignal) =>
    apiJSON<void>(turnPath(sessionId, runId) + '/stop', 'POST', signal),
}

export function attachmentURL(sessionId: string, turnId: string, index: number) {
  return '/api/v1' + turnPath(sessionId, turnId) + '/attachments/' + index
}
