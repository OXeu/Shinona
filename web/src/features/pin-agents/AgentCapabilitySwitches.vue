<script setup lang="ts">
import { computed } from 'vue'

import { t } from '../../shared/i18n'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import { UiBox, UiInline } from '../../shared/ui/elements'
import { setCapability } from './agentCapabilities'

const props = defineProps<{
  servers: string[]
  pinAgentMode?: boolean
  compact?: boolean
  disabled?: boolean
  mcpDisabled?: boolean
}>()
const selectedServers = defineModel<string[]>({ required: true })
const arrowJs = defineModel<boolean>('arrowJs', { required: true })
const tools = defineModel<string[]>('enabledTools', { default: () => [] })
const a2a = defineModel<boolean>('a2a', { default: false })
const webhook = defineModel<boolean>('webhook', { default: false })

const groups = computed(() => {
  const plugins = [{
    label: 'ArrowJS',
    enabled: arrowJs.value,
    change: (value: boolean) => { arrowJs.value = value },
  }]
  const toolsGroup = {
    label: t('composer.toolsGroup'),
    disabled: false,
    choices: [
      { name: 'read', label: t('composer.toolRead') },
      { name: 'write', label: t('composer.toolWrite') },
      { name: 'bash', label: t('composer.toolBash') },
    ].map(({ name, label }) => ({
      label,
      enabled: tools.value.includes(name),
      change: (value: boolean) => { tools.value = setCapability(tools.value, name, value) },
    })),
  }
  if (props.pinAgentMode) {
    plugins.push(
      { label: t('composer.pluginA2A'), enabled: a2a.value, change: (value) => { a2a.value = value } },
      { label: t('composer.pluginWebhook'), enabled: webhook.value, change: (value) => { webhook.value = value } },
    )
  }
  return [
    ...(props.pinAgentMode ? [toolsGroup] : []),
    { label: t(props.pinAgentMode ? 'pinAgents.plugins' : 'composer.pluginGroup'), choices: plugins, disabled: false },
    {
      label: props.pinAgentMode ? t('pinAgents.mcp') : 'MCP',
      disabled: props.mcpDisabled,
      choices: props.servers.map(name => ({
        label: name,
        enabled: selectedServers.value.includes(name),
        change: (value: boolean) => { selectedServers.value = setCapability(selectedServers.value, name, value) },
      })),
    },
  ]
})
</script>

<template>
  <UiBox
    v-for="group in groups"
    :key="group.label"
    class="capability-group"
    role="group"
    :aria-label="group.label"
  >
    <UiInline class="capability-label">{{ group.label }}</UiInline>
    <UiInline v-if="!group.choices.length" class="capability-label">{{ t('composer.noMcpServers') }}</UiInline>
    <UiSwitch
      v-for="choice in group.choices"
      :key="choice.label"
      :model-value="choice.enabled"
      :label="choice.label"
      :disabled="disabled || group.disabled"
      :compact="compact"
      @update:model-value="choice.change"
    />
  </UiBox>
</template>

<style lang="less" scoped>
.capability-group { min-width: min(13rem, 100%); }
.capability-group + .capability-group { margin-top: 6px; }
.capability-label {
  display: block;
  padding: 5px 8px;
  color: var(--muted);
  font-size: 0.75rem;
}
</style>
