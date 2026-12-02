<script setup lang="ts">
import { computed } from 'vue'

import { t } from '../../shared/i18n'
import UiDropdown from '../../shared/ui/UiDropdown.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import { pinAgentPlugins } from './agentCapabilities'
import AgentCapabilitySwitches from './AgentCapabilitySwitches.vue'
import { UiBox } from '../../shared/ui/elements'

const props = defineProps<{
  servers: string[]
  disabled: boolean
  mcpDisabled: boolean
  pinAgentMode?: boolean
  saving?: boolean
}>()
const selected = defineModel<string[]>({ required: true })
const arrowJs = defineModel<boolean>('arrowJs', { required: true })
const enabledTools = defineModel<string[]>('enabledTools', { default: () => [] })
const enabledPlugins = defineModel<string[]>('enabledPlugins', { default: () => [] })
const pinPlugins = computed(() => pinAgentPlugins.filter(({ name }) => enabledPlugins.value.includes(name)).length)
const count = computed(() => Number(arrowJs.value) +
  (props.mcpDisabled ? 0 : props.servers.filter(name => selected.value.includes(name)).length) +
  (props.pinAgentMode ? enabledTools.value.length + pinPlugins.value : 0))
const label = computed(() => {
  if (!count.value) return t('composer.plugins')
  return t(props.pinAgentMode ? 'pinAgents.capabilitiesSelected' : 'composer.pluginsSelected', { count: count.value })
})
</script>

<template>
  <UiDropdown
    :label="label"
    :disabled="disabled"
    boundary=".composer-toolbar"
    align="start"
    side="top"
    floating
    scroll
  >
    <template #trigger>
      <UiBox class="composer-control" :data-selected="count > 0">
        <UiIcon name="plug-line" />
      </UiBox>
    </template>
    <AgentCapabilitySwitches
      v-model="selected"
      v-model:arrow-js="arrowJs"
      v-model:enabled-tools="enabledTools"
      v-model:enabled-plugins="enabledPlugins"
      :servers="servers"
      :pin-agent-mode="pinAgentMode"
      :mcp-disabled="mcpDisabled"
      :disabled="disabled || saving"
      compact
    />
  </UiDropdown>
</template>

<style lang="less" scoped>
.composer-control {
  display: flex;
  align-items: center;
  min-height: 32px;
  padding-inline: 6px;
  border-radius: var(--radius-sm);
  color: var(--muted);
}
.composer-control:hover, .composer-control[data-selected='true'] {
  background: var(--sidebar-bg);
  color: var(--foreground);
}
.composer-control .ui-icon { font-size: 1rem; }
</style>
