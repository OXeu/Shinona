import { apiForm, apiJSON, request } from '../../shared/http'
import { apiPeekJSON } from '../../shared/sandboxPeek'
import { readPreviewText } from './filePreview'

export type RepositoryView = 'changes' | 'files' | 'history' | 'preview'

interface ChangedFile {
  path: string
  status: string
  untracked: boolean
}

export interface GitCommit {
  hash: string
  short: string
  author: string
  date: string
  subject: string
}

export interface WorkspaceEntry {
  path: string
  name: string
  directory: boolean
}

export interface WorkspaceList<T> {
  entries: T[]
  truncated: boolean
}

interface WorkspaceSelection {
  projectId: string
  root: string
}

export interface WorkspaceChanges extends WorkspaceList<ChangedFile> {
  branch: string
  additions: number
  deletions: number
  selection: WorkspaceSelection
}

export interface WorkspacePreview {
  text: string
  truncated: boolean
}

function workspacePath(sessionId: string) {
  return '/sessions/' + encodeURIComponent(sessionId) + '/workspace'
}

export function saveWorkspaceFile(sessionId: string, path: string, content: string, signal?: AbortSignal) {
  return apiJSON<{ path: string }>(workspacePath(sessionId) + '/file', 'PUT', signal, { path, content })
}

export function uploadWorkspaceFile(sessionId: string, dir: string, file: File, extract: boolean, signal?: AbortSignal) {
  const body = new FormData()
  body.set('dir', dir)
  body.set('extract', String(extract))
  body.set('file', file)
  return apiForm<{ paths: string[] }>(workspacePath(sessionId) + '/upload', body, signal)
}

export function createWorkspaceDirectory(sessionId: string, path: string, signal?: AbortSignal) {
  return apiJSON<{ path: string }>(workspacePath(sessionId) + '/mkdir', 'POST', signal, { path })
}

export function deleteWorkspacePath(sessionId: string, path: string, signal?: AbortSignal) {
  return apiJSON<void>(workspacePath(sessionId) + '/file?' + new URLSearchParams({ path }), 'DELETE', signal)
}

export function workspaceRawUrl(sessionId: string, path: string, download = false) {
  const query = new URLSearchParams({ path })
  if (download) query.set('download', '1')
  return '/api/v1' + workspacePath(sessionId) + '/raw?' + query
}

export function workspaceArchiveUrl(sessionId: string, path: string) {
  return '/api/v1' + workspacePath(sessionId) + '/archive?' + new URLSearchParams({ path })
}

export async function fetchWorkspaceRawText(sessionId: string, path: string, signal?: AbortSignal) {
  return readPreviewText(await request(workspaceRawUrl(sessionId, path), undefined, signal, 'GET', 'no-store'))
}

export const workspaceApi = {
  root: (sessionId: string, signal: AbortSignal) =>
    apiJSON<string>(workspacePath(sessionId) + '/root', 'GET', signal),
  setRoot: (sessionId: string, root: string, signal: AbortSignal) =>
    apiPeekJSON<string>(workspacePath(sessionId) + '/root', 'PUT', signal, { root }),
  changes: (sessionId: string, signal: AbortSignal) =>
    apiPeekJSON<WorkspaceChanges>(workspacePath(sessionId) + '/changes', 'GET', signal),
  history: (sessionId: string, signal: AbortSignal) =>
    apiPeekJSON<WorkspaceList<GitCommit>>(workspacePath(sessionId) + '/history', 'GET', signal),
  directory: (sessionId: string, path: string, signal: AbortSignal) =>
    apiPeekJSON<WorkspaceList<WorkspaceEntry>>(workspacePath(sessionId) + '/files?' + new URLSearchParams({ path }), 'GET', signal),
  preview: (sessionId: string, path: string, diff: boolean, revision: string | undefined, signal: AbortSignal) => {
    const query = new URLSearchParams({ path, diff: String(diff) })
    if (revision !== undefined) query.set('revision', revision)
    return apiPeekJSON<WorkspacePreview>(workspacePath(sessionId) + '/preview?' + query, 'GET', signal)
  },
  commit: (sessionId: string, message: string, paths: string[], selection: WorkspaceSelection, signal: AbortSignal) =>
    apiPeekJSON<string>(workspacePath(sessionId) + '/commits', 'POST', signal, { message, paths, selection }),
} as const
