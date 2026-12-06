<script setup lang="ts">
import { computed } from 'vue'

import { t } from '../../shared/i18n'
import UiDropdown from '../../shared/ui/UiDropdown.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import { UiBox, UiButton, UiInline } from '../../shared/ui/elements'
import type { PinAgent } from './pinAgentApi'

const props = defineProps<{ agents: PinAgent[]; disabled?: boolean }>()
const emit = defineEmits<{ create: [] }>()
const selectedId = defineModel<string>({ required: true })
const selected = computed(() => props.agents.find((agent) => agent.id === selectedId.value) ?? props.agents[0] ?? null)
const label = computed(() => selected.value?.name ?? t('pinAgents.new'))

function choose(id: string, close: (restoreFocus?: boolean) => void) {
  selectedId.value = id
  close(true)
}

function createAgent(close: (restoreFocus?: boolean) => void) {
  close(true)
  emit('create')
}
</script>

<template>
  <UiDropdown
    class="pin-agent-picker"
    :label="t('common.choiceSummary', { label: t('pinAgents.title'), value: label })"
    :disabled="disabled"
    scroll
    floating
  >
    <template #trigger>
      <UiBox class="pin-agent-picker-trigger">
        <UiIcon name="pushpin-line" />
        <UiInline class="pin-agent-picker-name">{{ label }}</UiInline>
        <UiIcon name="arrow-down-s-line" />
      </UiBox>
    </template>
    <template #default="{ close }">
      <UiButton
        v-for="agent in agents"
        :key="agent.id"
        class="menu-item"
        :aria-current="agent.id === selected?.id ? 'true' : undefined"
        :title="agent.name"
        @click="choose(agent.id, close)"
      >
        <UiIcon name="pushpin-line" />
        <UiInline class="pin-agent-picker-option">{{ agent.name }}</UiInline>
        <UiIcon v-show="agent.id === selected?.id" class="menu-tail" name="check-line" />
      </UiButton>
      <UiButton class="menu-item" @click="createAgent(close)">
        <UiIcon name="add-line" /> {{ t('pinAgents.new') }}
      </UiButton>
    </template>
  </UiDropdown>
</template>

<style lang="less" scoped>
.pin-agent-picker { flex-shrink: 0; }
.pin-agent-picker :deep(.dropdown-trigger) { border-radius: var(--radius-card); }
.pin-agent-picker :deep(.dropdown-content) { text-align: start; }

.pin-agent-picker-trigger {
  display: flex;
  height: 32px;
  max-width: 17rem;
  align-items: center;
  gap: 5px;
  padding-inline: 10px;
  border-radius: var(--radius-card);
  color: var(--foreground);
  background: var(--surface-2);
  font-size: 0.875rem;
}

.pin-agent-picker-trigger > .ui-icon:last-child { color: var(--foreground-soft); }

.pin-agent-picker-trigger:hover {
  color: var(--foreground);
  background: var(--selection-bg);
}

.pin-agent-picker[open] .pin-agent-picker-trigger {
  color: var(--foreground);
  background: var(--selection-bg);
}

.pin-agent-picker-name {
  min-width: 0;
  overflow: hidden;
  font-size: 0.8rem;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.pin-agent-picker-option {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
