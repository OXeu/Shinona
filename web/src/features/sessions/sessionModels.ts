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
  scheduleId?: string
  scheduleName?: string
  scheduleRunId?: string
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
  kind: 'text' | 'thinking' | 'tool' | 'failure' | 'ui' | 'artifact'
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
  schedule?: boolean
  notify?: boolean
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
