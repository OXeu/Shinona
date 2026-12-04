import { apiPeekJSON } from '../../shared/sandboxPeek'
import { projectTargetId } from '../sessions/projectScope'
import type { ProjectTarget } from '../sessions/projectScope'
import type { Project } from '../sessions/sessionModels'

export interface ProjectSandboxConfig {
  provider: string
  template: string
  timeoutSeconds: number
  onTimeout: string
}

export interface ProjectSandbox {
  project: Project
  config: ProjectSandboxConfig
  effective: ProjectSandboxConfig
  providerLabel: string
  providers: (ProjectSandboxConfig & { label: string })[]
  sandboxId: string
  state: 'NONE' | 'RUNNING' | 'PAUSED' | 'STOPPED' | 'MISSING' | 'UNAVAILABLE'
  activeOnTimeout?: 'pause' | 'kill'
}

function sandboxPath(project: ProjectTarget) {
  return '/projects/' + encodeURIComponent(projectTargetId(project) ?? 'default') + '/sandbox'
}

type SandboxSelection = Pick<ProjectSandbox, 'effective' | 'sandboxId'>

function selectionQuery(selection: SandboxSelection) {
  return '?' + new URLSearchParams({ provider: selection.effective.provider, sandboxId: selection.sandboxId })
}

export const projectSandboxApi = {
  load: (project: ProjectTarget, signal: AbortSignal) =>
    apiPeekJSON<ProjectSandbox>(sandboxPath(project), 'GET', signal),
  save: (project: ProjectTarget, input: ProjectSandboxConfig, selection: ProjectSandbox, signal: AbortSignal, skipCleanupFor?: string) => {
    const expected = {
      config: selection.config,
      sandboxId: selection.sandboxId || (selection.state === 'NONE' ? '' : undefined),
    }
    return apiPeekJSON<void>(sandboxPath(project) + '/config', 'PUT', signal, { input, skipCleanupFor, expected })
  },
  create: (project: ProjectTarget, signal: AbortSignal) =>
    apiPeekJSON<void>(sandboxPath(project), 'POST', signal),
  destroy: (project: ProjectTarget, selection: SandboxSelection, signal: AbortSignal) =>
    apiPeekJSON<void>(sandboxPath(project) + selectionQuery(selection), 'DELETE', signal),
  recreate: (project: ProjectTarget, selection: SandboxSelection, signal: AbortSignal) =>
    apiPeekJSON<void>(sandboxPath(project) + '/recreate' + selectionQuery(selection), 'POST', signal),
} as const
