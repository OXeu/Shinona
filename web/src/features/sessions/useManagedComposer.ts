import { computed } from 'vue'

import type { ComposerRunOptions } from './sessionModels'
import { useCapabilitySwitches } from './agentCapabilities'

export interface ManagedComposerSettings {
  model: string
  thinking: string
  systemPrompt: string
  enabledTools: string[]
  enabledPlugins: string[]
  mcpServers: string[]
}

export type ManagedComposerPatch = Partial<Pick<ManagedComposerSettings, 'enabledTools' | 'enabledPlugins' | 'mcpServers'>>

export function useManagedComposer(
  agent: () => ManagedComposerSettings | null | undefined,
  patch: (settings: ManagedComposerPatch) => void,
) {
  const { arrowJs, a2a, webhook } = useCapabilitySwitches(
    () => agent()?.enabledPlugins ?? [],
    (enabledPlugins) => patch({ enabledPlugins }),
  )
  const enabledTools = computed({
    get: () => agent()?.enabledTools ?? [],
    set: (tools: string[]) => patch({ enabledTools: tools }),
  })
  const options = computed<Partial<ComposerRunOptions>>(() => ({
    customTools: true,
    tools: enabledTools.value,
    a2a: a2a.value,
    webhook: webhook.value,
    systemPrompt: agent()?.systemPrompt,
  }))
  return { enabledTools, arrowJs, a2a, webhook, options }
}
