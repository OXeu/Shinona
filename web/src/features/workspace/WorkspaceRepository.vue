<script lang="ts">
import { defineAsyncComponent } from 'vue'

const WorkspaceInspectionPanel = defineAsyncComponent(() => import('./WorkspaceInspection.vue'))
const WorkspacePreview = defineAsyncComponent(() => import('./WorkspacePreview.vue'))
</script>

<script setup lang="ts">
import { nextTick, ref, useTemplateRef } from 'vue'

import { t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import { UiBox, UiHeader, UiInline, UiSubheading } from '../../shared/ui/elements'
import WorkspaceChangesPanel from './WorkspaceChanges.vue'
import WorkspaceFiles from './WorkspaceFiles.vue'
import WorkspaceHistory from './WorkspaceHistory.vue'
import { useWorkspaceRepository } from './useWorkspaceRepository'
import type { RepositoryProps } from './useWorkspaceRepository'
import type { GitCommit } from './workspaceApi'
import type { WorkspaceInspection } from './workspaceInspection'

const props = defineProps<RepositoryProps>()
const emit = defineEmits<{ unauthorized: [] }>()
const changesPanel = useTemplateRef('changesPanel')
const inspectionPanel = useTemplateRef('inspectionPanel')
const { changes, history, files, folder, root, loading, mutating, loadMessage, state, refreshDisabled, restart, browse, setRoot, commit } =
  useWorkspaceRepository(props, {
    unauthorized: () => emit('unauthorized'),
    resetCommit: () => changesPanel.value?.resetCommit(),
  })
const inspection = ref<WorkspaceInspection>()
let inspectionTrigger: HTMLElement | undefined

function inspect(target: WorkspaceInspection) {
  if (mutating.value) return
  inspectionTrigger = document.activeElement instanceof HTMLElement ? document.activeElement : undefined
  inspection.value = target
}

function inspectChange(path: string, status: string) {
  inspect({ title: path, path, status, diff: true })
}

function inspectCommit(commit: GitCommit) {
  inspect({ title: commit.short + ' · ' + commit.subject, path: '', diff: true, revision: commit.hash })
}

function inspectFile(path: string) {
  inspect({ title: path, path, diff: false })
}

function confirmInspectionLeave(action: () => void) {
  if (inspectionPanel.value) inspectionPanel.value.confirmLeave(action)
  else action()
}

function closeInspection(restoreFocus = false, onClosed?: () => void) {
  confirmInspectionLeave(() => {
    const trigger = inspectionTrigger
    inspection.value = undefined
    inspectionTrigger = undefined
    onClosed?.()
    if (restoreFocus) void nextTick(() => trigger?.focus({ preventScroll: true }))
  })
}

function filesChanged() {
  if (props.view !== 'files') files.value = null
  changes.value = null
  history.value = null
  void restart()
}

defineExpose({ inspection, closeInspection, confirmInspectionLeave, refresh: restart, refreshDisabled })
</script>

<template>
  <UiBox class="workspace-pane-content">
    <WorkspaceInspectionPanel
      v-if="inspection"
      ref="inspectionPanel"
      :session-id="sessionId"
      :inspection="inspection"
      @back="closeInspection(true)"
      @changed="filesChanged"
      @unauthorized="emit('unauthorized')"
    />
    <WorkspacePreview
      v-else-if="view === 'preview'"
      v-show="visible"
      :key="sessionId"
      :session-id="sessionId"
      @unauthorized="emit('unauthorized')"
    />
    <UiBox v-else-if="state" class="workspace-card workspace-empty-card" :aria-busy="loading">
      <UiHeader class="workspace-card-header">
        <UiSubheading class="workspace-card-title">{{ t(`repository.${view}`) }}</UiSubheading>
        <UiBox class="workspace-card-end">
          <UiIconButton
            class="workspace-card-icon-btn"
            icon="refresh-line"
            :label="t('repository.refresh')"
            :disabled="refreshDisabled"
            @click="restart"
          />
        </UiBox>
      </UiHeader>
      <UiBox class="workspace-empty-state">
        <UiBox class="workspace-empty-icon">
          <UiIcon :name="view === 'files' ? 'folder-open-line' : view === 'history' ? 'history-line' : 'git-branch-line'" />
        </UiBox>
        <UiInline>{{ state }}</UiInline>
      </UiBox>
    </UiBox>
    <UiBox v-else-if="loadMessage" class="workspace-note">{{ loadMessage }}</UiBox>
    <WorkspaceChangesPanel
      v-show="view === 'changes' && !inspection && !state"
      ref="changesPanel"
      :changes="changes"
      :busy="mutating"
      :commit-blocked="active || loading || !changes?.selection"
      :refreshing="refreshDisabled"
      @preview="inspectChange"
      @commit="commit"
      @refresh="restart"
    />
    <WorkspaceFiles
      v-show="view === 'files' && !inspection && !state"
      :key="sessionId"
      :session-id="sessionId"
      :files="files"
      :folder="folder"
      :root="root"
      :busy="loading || mutating"
      :refreshing="refreshDisabled"
      @browse="browse"
      @preview="inspectFile"
      @set-root="setRoot"
      @refresh="restart"
      @changed="filesChanged"
      @unauthorized="emit('unauthorized')"
    />
    <WorkspaceHistory
      v-show="view === 'history' && !inspection && !state"
      :history="history"
      :refreshing="refreshDisabled"
      @preview="inspectCommit"
      @refresh="restart"
    />
  </UiBox>
</template>
