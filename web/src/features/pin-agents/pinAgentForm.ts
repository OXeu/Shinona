import type { PinAgent, PinAgentDraft } from './pinAgentApi'

export const createProjectOption = '__create_project__'

export function pinAgentDraft(agent?: PinAgent | null) {
  return {
    name: agent?.name ?? '',
    description: agent?.description ?? '',
    projectId: agent ? agent.projectId ?? '' : createProjectOption,
    projectName: '',
    model: agent?.model ?? '',
    thinking: agent?.thinking ?? '',
    systemPrompt: agent?.systemPrompt ?? '',
    enabledTools: [...(agent?.enabledTools ?? ['read', 'write', 'bash'])],
    enabledPlugins: [...(agent?.enabledPlugins ?? [])],
    mcpServers: [...(agent?.mcpServers ?? [])],
  }
}

export function pinAgentCreateInput(draft: ReturnType<typeof pinAgentDraft>): PinAgentDraft {
  const { projectId, projectName, ...settings } = draft
  const name = settings.name.trim()
  if (projectId !== createProjectOption) return { ...settings, name, projectId }
  const customName = projectName.trim()
  return { ...settings, name, createProject: true, ...(customName ? { projectName: customName } : {}) }
}
