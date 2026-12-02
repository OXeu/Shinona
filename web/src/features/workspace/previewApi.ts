import { apiJSON } from '../../shared/http'

export interface ListeningPort {
  port: number
  address: string
  protocol: string
  process: string
}

export interface PreviewAccess {
  mode: 'isolated_origin' | 'e2b_native' | 'sandboxed_proxy'
  url: string
  port: number
  expiresAt?: string
}

function previewPath(sessionId: string) {
  return '/sessions/' + encodeURIComponent(sessionId) + '/preview'
}

export function listPreviewPorts(sessionId: string, signal?: AbortSignal) {
  return apiJSON<{ ports: ListeningPort[] }>(previewPath(sessionId) + '/ports', 'GET', signal)
}

export function requestPreviewAccess(sessionId: string, port: number, signal?: AbortSignal) {
  return apiJSON<{ access: PreviewAccess }>(previewPath(sessionId) + '/access', 'POST', signal, { port })
}
