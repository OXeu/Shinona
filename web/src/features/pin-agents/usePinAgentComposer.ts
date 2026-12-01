import { computed } from 'vue'

import type { ComposerRunOptions } from '../sessions/sessionApi'
import { setCapability } from './agentCapabilities'
import type { PinAgent, PinAgentPatch } from './pinAgentApi'

export function usePinAgentComposer(
  agent: () => PinAgent | null | undefined,
  patch: (settings: PinAgentPatch) => void,
) {
  function plugin(name: string) {
    return computed({
      get: () => agent()?.enabledPlugins?.includes(name) ?? false,
      set: (enabled: boolean) => patch({ enabledPlugins: setCapability(agent()?.enabledPlugins ?? [], name, enabled) }),
    })
  }
  const enabledTools = computed({
    get: () => agent()?.enabledTools ?? [],
    set: (tools: string[]) => patch({ enabledTools: tools }),
  })
  const arrowJs = plugin('arrow_js')
  const a2a = plugin('a2a')
  const webhook = plugin('webhook')
  const options = computed<Partial<ComposerRunOptions>>(() => ({
    customTools: true,
    tools: enabledTools.value,
    a2a: a2a.value,
    webhook: webhook.value,
    systemPrompt: agent()?.systemPrompt,
  }))
  return { enabledTools, arrowJs, a2a, webhook, options }
}
