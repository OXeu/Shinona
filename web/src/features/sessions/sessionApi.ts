import { apiJSON, withRequestTimeout } from '../../shared/http'
import { apiPeekJSON } from '../../shared/sandboxPeek'
import { projectTargetId } from './projectScope'
import type { ProjectTarget } from './projectScope'
import type {
  AgentSession, ComposerDefaults, ComposerOptions, ComposerPayload, ComposerRunOptions, ImageAttachment, PendingMessage,
  Project, SessionSummary, Turn,
} from './sessionModels'
import { syncTranscript, transcriptPage, transcriptRequestTimeout } from './sessionTranscriptApi'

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

export const sessionApi = {
  detail: (id: string, signal: AbortSignal) => transcriptPage(sessionPath(id), signal),
  sync: (id: string, current: AgentSession, runningRevision: string, signal: AbortSignal, syncTag = '') =>
    syncTranscript(sessionPath(id), current, runningRevision, signal, syncTag),
  olderTurns: (id: string, beforeSequence: number, signal: AbortSignal) =>
    transcriptPage(sessionPath(id), signal, beforeSequence),
  create: (project: ProjectTarget, signal?: AbortSignal) =>
    apiJSON<SessionSummary>('/sessions', 'POST', signal, { projectId: projectTargetId(project) }),
  createProject: (name: string, signal: AbortSignal) =>
    apiJSON<Project>('/projects', 'POST', signal, { name }),
  renameProject: (id: string, name: string, signal: AbortSignal) =>
    apiJSON<Project>('/projects/' + encodeURIComponent(id), 'PATCH', signal, { name }),
  removeProject: (id: string, signal: AbortSignal) =>
    apiPeekJSON<void>('/projects/' + encodeURIComponent(id), 'DELETE', signal),
  update: (id: string, changes: { title?: string; pinned?: boolean }, signal?: AbortSignal) =>
    apiJSON<SessionSummary>(sessionPath(id), 'PATCH', signal, changes),
  archive: (id: string, signal?: AbortSignal) =>
    apiJSON<void>(sessionPath(id), 'DELETE', signal),
  markRead: (id: string, through: number, throughId: string, signal: AbortSignal) =>
    withRequestTimeout(transcriptRequestTimeout, signal, (requestSignal) =>
      apiJSON<void>(sessionPath(id) + '/read-marker', 'PUT', requestSignal, { through, throughId })),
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
} as const

export function attachmentURL(sessionId: string, turnId: string, index: number) {
  return '/api/v1' + turnPath(sessionId, turnId) + '/attachments/' + index
}
