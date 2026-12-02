import { apiJSON } from '../../shared/http'

export interface SandboxSnapshot {
  id: string
  ownerId: string
  projectId: string
  name: string
  description: string
  provider: string
  templateRef: string
  sourceSandboxId: string
  sizeBytes: number
  createdAt: string
}

function projectSnapshotsPath(projectId: string | null) {
  return '/projects/' + encodeURIComponent(projectId || 'default') + '/snapshots'
}

export function listSnapshots(signal?: AbortSignal) {
  return apiJSON<{ snapshots: SandboxSnapshot[] }>('/snapshots', 'GET', signal)
}

export function createProjectSnapshot(projectId: string | null, input: { name: string; description?: string }, signal?: AbortSignal) {
  return apiJSON<{ snapshot: SandboxSnapshot }>(projectSnapshotsPath(projectId), 'POST', signal, input)
}

export function applySnapshotToProject(projectId: string | null, snapshotId: string, signal?: AbortSignal) {
  return apiJSON<void>(projectSnapshotsPath(projectId) + '/' + encodeURIComponent(snapshotId) + '/apply', 'POST', signal)
}

export function deleteSnapshot(snapshotId: string, signal?: AbortSignal) {
  return apiJSON<void>('/snapshots/' + encodeURIComponent(snapshotId), 'DELETE', signal)
}
