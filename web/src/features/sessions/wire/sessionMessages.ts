import type {
  ComposerRunOptions, Policy, RunStatus, SandboxSettings, SessionSummary, SystemMessage, Turn, TurnPart,
} from '../sessionModels'
import type {
  RunOptions, SandboxSettings as SettingsMessage, SessionSummary as SessionMessage,
  SystemMessage as SystemMessageWire, Turn as TurnMessage, TurnPart as PartMessage,
} from './session_transfer_pb'

export function decodeRunOptions(options: RunOptions | undefined): ComposerRunOptions | null {
  if (!options) return null
  const {
    model, permission, thinking, mcpServers, arrowJs, a2a, webhook, schedule, notify, tools, customTools, systemPrompt,
  } = options
  return { model, permission, thinking, mcpServers, arrowJs, a2a, webhook, schedule, notify, tools, customTools, systemPrompt }
}

export function decodeSessionSummary(message: SessionMessage): SessionSummary {
  const { id, projectId, title, defaultTitle, turnCount, updatedAt, pinned, active, unread } = message
  return { id, projectId: projectId ?? null, title, defaultTitle, turnCount, updatedAt, pinned, active, unread }
}

export function decodeTurn(message: TurnMessage): Turn {
  const {
    id, sequence, prompt, status, policy, output, createdAt, startedAt, updatedAt, model, attachments, contextTokens, contextWindow,
  } = message
  return {
    id, sequence, prompt, status: status as RunStatus, policy: (policy ?? null) as Policy | null,
    output, createdAt, startedAt: startedAt ?? null, updatedAt, model, attachments, contextTokens, contextWindow,
    ...(message.liveContext ? { liveContext: message.liveContext } : {}),
    ...(message.tokenUsage ? { tokenUsage: message.tokenUsage } : {}),
    ...(message.system ? { system: decodeSystemMessage(message.system) } : {}),
    steering: message.steering.map(({ id, text, delivered }) => ({ id, text, delivered })),
    parts: message.parts.map(decodeTurnPart),
  }
}

function decodeSystemMessage(message: SystemMessageWire): SystemMessage {
  const { kind, title, reason, source, webhookId, webhookName, caller, callerAgentId, taskId, method, path, contentType } = message
  const { callCount, maxCalls, scheduleId, scheduleName, scheduleRunId } = message
  return {
    kind, title: title || undefined, reason: reason || undefined, source: source || undefined,
    webhookId: webhookId || undefined, webhookName: webhookName || undefined,
    caller: caller || undefined, callerAgentId: callerAgentId || undefined, taskId: taskId || undefined,
    method: method || undefined, path: path || undefined, contentType: contentType || undefined,
    scheduleId: scheduleId || undefined, scheduleName: scheduleName || undefined, scheduleRunId: scheduleRunId || undefined,
    ...(callCount > 0n || maxCalls > 0n ? { callCount: Number(callCount), maxCalls: Number(maxCalls) } : {}),
  }
}

function decodeTurnPart({ kind, text, tool, input, output, status, estimatedTokens }: PartMessage): TurnPart {
  const part = { kind: kind as TurnPart['kind'], text, tool, input, output, status: status as RunStatus | '' }
  return estimatedTokens > 0 ? { ...part, estimatedTokens } : part
}

export function decodeSandboxSettings(settings: SettingsMessage): SandboxSettings {
  return { selected: (settings.selected ?? null) as Policy | null, available: settings.available as Policy[] }
}
