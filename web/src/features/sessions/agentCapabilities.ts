import { computed } from 'vue'

export function setCapability(values: string[], name: string, enabled: boolean) {
  return enabled ? [...new Set([...values, name])] : values.filter(value => value !== name)
}

export const thinkingChoices = [
  { value: 'off', label: 'composer.off' },
  { value: 'minimal', label: 'composer.minimal' },
  { value: 'low', label: 'composer.low' },
  { value: 'medium', label: 'composer.medium' },
  { value: 'high', label: 'composer.high' },
  { value: 'xhigh', label: 'composer.extraHigh' },
] as const

export const pinAgentPlugins = [
  { name: 'a2a', label: 'composer.pluginA2A' },
  { name: 'webhook', label: 'composer.pluginWebhook' },
  { name: 'schedule', label: 'composer.pluginSchedule' },
  { name: 'notify', label: 'composer.pluginNotify' },
] as const

export function useArrowJsSwitch(read: () => string[], write: (values: string[]) => void) {
  return computed({
    get: () => read().includes('arrow_js'),
    set: (enabled: boolean) => write(setCapability(read(), 'arrow_js', enabled)),
  })
}
