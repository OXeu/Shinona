<script lang="ts">
import { defineAsyncComponent } from 'vue'

const TerminalPanel = defineAsyncComponent(() => import('../terminal/TerminalPanel.vue'))
</script>

<script setup lang="ts">
import { computed, ref, useTemplateRef, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import { UiBox, UiButton, UiInline, UiSection } from '../../shared/ui/elements'
import type { IconName } from '../../shared/ui/icons'
import WorkspaceRepository from '../workspace/WorkspaceRepository.vue'
import { useWorkbench } from './workbench'
import type { WorkspaceView } from './workbench'

defineProps<{ sessionId?: string; accountId?: string; projectId?: string | null; active: boolean; runningTurnId?: string }>()
const emit = defineEmits<{ unauthorized: [] }>()
const { workspaceId, workspaceOpen, terminalOpen, view, repositoryView, selectView, leaveTerminal } = useWorkbench()
const repository = useTemplateRef('repository')
const repositoryMounted = ref(false)
const terminalMounted = ref(false)
const repositoryOpen = computed(() => workspaceOpen.value && view.value !== 'terminal')
const tabs = computed<{ id: WorkspaceView; label: string; icon: IconName }[]>(() => [
  { id: 'changes', label: t('repository.changes'), icon: 'git-branch-line' },
  { id: 'files', label: t('repository.files'), icon: 'folder-line' },
  { id: 'history', label: t('repository.history'), icon: 'history-line' },
  { id: 'preview', label: t('portPreview.heading'), icon: 'global-line' },
  { id: 'terminal', label: t('terminal.heading'), icon: 'terminal-box-line' },
])

watch(repositoryOpen, (open) => {
  if (open) repositoryMounted.value = true
}, { immediate: true })

watch(terminalOpen, (open) => {
  if (open) terminalMounted.value = true
}, { immediate: true })

function selectTab(next: WorkspaceView) {
  const select = () => selectView(next)
  if (!repository.value) select()
  else if (next === 'terminal') repository.value.confirmInspectionLeave(select)
  else repository.value.closeInspection(false, select)
}

function terminalEmpty() {
  terminalMounted.value = false
  leaveTerminal()
}
</script>

<template>
  <UiSection :id="workspaceId" class="right-panel" :aria-label="t('workspace.panel')">
    <UiBox class="workspace-switcher">
      <UiBox class="workspace-tabs" role="group" :aria-label="t('workspace.views')">
        <UiButton
          v-for="item in tabs"
          :key="item.id"
          class="workspace-tab"
          :aria-pressed="view === item.id"
          :disabled="!sessionId"
          @click="selectTab(item.id)"
        >
          <UiIcon :name="item.icon" />
          <UiInline>{{ item.label }}</UiInline>
        </UiButton>
      </UiBox>
    </UiBox>

    <UiBox v-if="!sessionId" class="workspace-pane-content">
      <UiBox class="workspace-card workspace-empty-card">
        <UiBox class="workspace-empty-state">{{ t('repository.selectSession') }}</UiBox>
      </UiBox>
    </UiBox>
    <WorkspaceRepository
      v-if="repositoryMounted && sessionId"
      v-show="view !== 'terminal'"
      :key="projectId ?? ''"
      ref="repository"
      :session-id="sessionId"
      :active="active"
      :running-turn-id="runningTurnId"
      :view="repositoryView"
      :visible="repositoryOpen"
      @unauthorized="emit('unauthorized')"
    />
    <TerminalPanel
      v-if="terminalMounted && sessionId"
      v-show="view === 'terminal'"
      class="workspace-terminal"
      :session-id="sessionId"
      :account-id="accountId"
      :visible="terminalOpen"
      @empty="terminalEmpty"
      @unauthorized="emit('unauthorized')"
    />
  </UiSection>
</template>

<style src="../workspace/styles/workspace-panel.less" lang="less"></style>
