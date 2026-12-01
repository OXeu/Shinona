import { apiJSON } from '../../shared/http'
import { apiPeekJSON } from '../../shared/sandboxPeek'

export type RepositoryView = 'changes' | 'files' | 'history'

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
}
