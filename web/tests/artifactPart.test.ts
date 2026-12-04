import { expect, it } from 'vite-plus/test'

import { messageChunks } from '../src/features/sessions/agentMessageParts'
import { artifactDownloadUrl, isArtifactExpired, parseArtifactPart } from '../src/features/sessions/artifactPart'
import type { TurnPart } from '../src/features/sessions/sessionModels'
import { HttpError } from '../src/shared/http'

const artifact = {
  id: 'report/1',
  path: 'output/report.csv',
  name: 'report.csv',
  mediaType: 'text/csv',
  sizeBytes: 2400,
  persisted: false,
  summary: '',
}

it('reads artifact output with or without the optional transcript metadata', () => {
  const part = { kind: 'artifact', output: JSON.stringify(artifact) } satisfies TurnPart
  expect(parseArtifactPart(part)).toEqual(artifact)
  const full = {
    ...artifact, ownerId: 'owner', sessionId: 'session', turnId: 'turn', createdAt: '2026-12-01T10:00:00Z', persisted: true,
  }
  expect(parseArtifactPart({ ...part, output: JSON.stringify(full) })).toEqual(full)
  expect(parseArtifactPart({ ...part, kind: 'tool' })).toBeNull()
})

it.each([
  '{', 'null', '[]', '{}', JSON.stringify({ ...artifact, id: ' ' }), JSON.stringify({ ...artifact, sizeBytes: -1 }),
  JSON.stringify({ ...artifact, persisted: 'false' }), JSON.stringify({ ...artifact, turnId: 123 }),
])('rejects invalid artifact payload %s', (output) => {
  expect(parseArtifactPart({ kind: 'artifact', output })).toBeNull()
})

it('keeps artifact parts between standalone content and foldable process chunks', () => {
  const chunks = messageChunks({
    status: 'SUCCEEDED',
    output: '',
    parts: [
      { kind: 'tool', tool: 'write' },
      { kind: 'artifact', output: JSON.stringify(artifact) },
      { kind: 'ui', tool: 'arrow_js' },
      { kind: 'text', text: 'The report is ready.' },
    ],
  })
  expect(chunks.map(chunk => chunk.kind)).toEqual(['process', 'artifact', 'ui', 'text'])
  expect(chunks[1]).toMatchObject({ part: { index: 1, output: JSON.stringify(artifact) } })
})

it('uses encoded download URLs and recognizes artifact expiration', () => {
  expect(artifactDownloadUrl(artifact.id)).toBe('/api/v1/artifacts/report%2F1/download')
  expect(artifactDownloadUrl(artifact.id, true)).toBe('/api/v1/artifacts/report%2F1/download?inline=1')
  expect(isArtifactExpired(new HttpError(410, 'expired', 'ARTIFACT_EXPIRED'))).toBe(true)
  expect(isArtifactExpired(new HttpError(410, 'gone'))).toBe(true)
  expect(isArtifactExpired(new HttpError(404, 'missing', 'ARTIFACT_NOT_FOUND'))).toBe(false)
})
