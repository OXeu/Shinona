import { computed } from 'vue'

import type { ComposerRunOptions } from './sessionModels'
import { useArrowJsSwitch } from './agentCapabilities'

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
  const enabledPlugins = computed({
    get: () => agent()?.enabledPlugins ?? [],
    set: (plugins: string[]) => patch({ enabledPlugins: plugins }),
  })
  const arrowJs = useArrowJsSwitch(() => enabledPlugins.value, (plugins) => {
    enabledPlugins.value = plugins
  })
  const enabledTools = computed({
    get: () => agent()?.enabledTools ?? [],
    set: (tools: string[]) => patch({ enabledTools: tools }),
  })
  const options = computed<Partial<ComposerRunOptions>>(() => ({
    customTools: true,
    tools: enabledTools.value,
    a2a: enabledPlugins.value.includes('a2a'),
    webhook: enabledPlugins.value.includes('webhook'),
    schedule: enabledPlugins.value.includes('schedule'),
    notify: enabledPlugins.value.includes('notify'),
    systemPrompt: agent()?.systemPrompt,
  }))
  return { enabledTools, enabledPlugins, arrowJs, options }
}
