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

export function useCapabilitySwitches(read: () => string[], write: (values: string[]) => void) {
  function plugin(name: string) {
    return computed({
      get: () => read().includes(name),
      set: (enabled: boolean) => write(setCapability(read(), name, enabled)),
    })
  }
  return { arrowJs: plugin('arrow_js'), a2a: plugin('a2a'), webhook: plugin('webhook') }
}
