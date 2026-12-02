import { HttpError } from '../../shared/http'
import type { TurnPart } from './sessionModels'

interface SessionArtifact {
  id: string
  ownerId: string
  sessionId: string
  turnId: string
  path: string
  name: string
  mediaType: string
  sizeBytes: number
  persisted: boolean
  summary: string
  createdAt: string
}

type OptionalMetadata = 'ownerId' | 'sessionId' | 'turnId' | 'createdAt'
export type TranscriptArtifact = Omit<SessionArtifact, OptionalMetadata> & Partial<Pick<SessionArtifact, OptionalMetadata>>

function requiredString(value: unknown): value is string {
  return typeof value === 'string' && Boolean(value.trim())
}

export function parseArtifactPart(part: Pick<TurnPart, 'kind' | 'output'>): TranscriptArtifact | null {
  if (part.kind !== 'artifact' || !part.output) return null
  let value: unknown
  try {
    value = JSON.parse(part.output)
  } catch {
    return null
  }
  if (!value || typeof value !== 'object') return null
  const { id, path, name, mediaType, sizeBytes, persisted, summary, ownerId, sessionId, turnId, createdAt } =
    value as Record<string, unknown>
  const optional = { ownerId, sessionId, turnId, createdAt }
  if (!Object.values(optional).every(field => field === undefined || typeof field === 'string')) return null
  if (!requiredString(id) || !requiredString(path) || !requiredString(name) || !requiredString(mediaType)) return null
  if (typeof sizeBytes !== 'number' || !Number.isSafeInteger(sizeBytes) || sizeBytes < 0 ||
      typeof persisted !== 'boolean' || typeof summary !== 'string') return null
  return { ...optional as Partial<Pick<SessionArtifact, OptionalMetadata>>, id, path, name, mediaType, sizeBytes, persisted, summary }
}

export function artifactDownloadUrl(id: string, inline = false) {
  return '/api/v1/artifacts/' + encodeURIComponent(id) + '/download' + (inline ? '?inline=1' : '')
}

export function isArtifactExpired(failure: unknown) {
  return failure instanceof HttpError && (failure.status === 410 || failure.code === 'ARTIFACT_EXPIRED')
}
