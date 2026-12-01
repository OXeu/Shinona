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
