<script setup lang="ts">
import { computed } from 'vue'

import { t } from '../../shared/i18n'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import { UiHeader, UiHeading } from '../../shared/ui/elements'
import { useWorkbench } from './workbench'

const props = defineProps<{ title: string; pinAgent: boolean; hasSession: boolean }>()
const { sessionsId, workspaceId, sessionsOpen, workspaceOpen, toggleSessions, toggleWorkspace } = useWorkbench()
const listLabel = computed(() => props.pinAgent
  ? t(sessionsOpen.value ? 'pinAgents.hide' : 'pinAgents.show')
  : t(sessionsOpen.value ? 'sessions.hide' : 'sessions.show'))
const workspaceLabel = computed(() => t(workspaceOpen.value ? 'workspace.hidePanel' : 'workspace.showPanel'))
const workspaceDisabledReason = computed(() => props.hasSession ? undefined : t('repository.selectSession'))
</script>

<template>
  <UiHeader class="conversation-toolbar">
    <UiIconButton
      icon="layout-left-line"
      :label="listLabel"
      :aria-expanded="sessionsOpen"
      :aria-controls="sessionsId"
      @click="toggleSessions"
    />
    <UiHeading class="conversation-title" :title="title">{{ title }}</UiHeading>
    <UiIconButton
      icon="layout-right-line"
      :label="workspaceLabel"
      :title="workspaceDisabledReason ?? workspaceLabel"
      :aria-description="workspaceDisabledReason"
      :disabled="!hasSession"
      :aria-expanded="workspaceOpen"
      :aria-controls="workspaceId"
      @click="toggleWorkspace"
    />
  </UiHeader>
</template>

<style lang="less" scoped>
.conversation-toolbar {
  display: grid;
  flex: none;
  grid-template-columns: auto minmax(0, 1fr) auto;
  align-items: center;
  gap: 0.5rem;
  padding: 5px 8px;
  background: var(--surface);
}

.conversation-title {
  overflow: hidden;
  color: var(--foreground-soft);
  font-size: 0.875rem;
  font-weight: 600;
  letter-spacing: normal;
  text-align: center;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
