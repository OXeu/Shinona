<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiCheckbox from '../../shared/ui/UiCheckbox.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSplitPanel from '../../shared/ui/UiSplitPanel.vue'
import UiTextarea from '../../shared/ui/UiTextarea.vue'
import { UiBox, UiButton, UiForm, UiHeader, UiInline, UiList, UiListItem, UiSection, UiSubheading } from '../../shared/ui/elements'
import type { IconName } from '../../shared/ui/icons'
import type { WorkspaceChanges } from './workspaceApi'
import { buildWorkspaceChangeTree, flattenWorkspaceChangeTree } from './workspaceChangeTree'

const props = defineProps<{ changes: WorkspaceChanges | null; busy: boolean; commitBlocked: boolean; refreshing?: boolean }>()
const emit = defineEmits<{
  preview: [path: string, status: string]
  commit: [message: string, paths: string[]]
  refresh: []
}>()
const selected = ref<string[]>([])
const message = ref('')
const listSize = ref(56)
const activePath = ref('')
const collapsed = ref(new Set<string>())
const entries = computed(() => props.changes?.entries ?? [])
const allSelected = computed(() => !!entries.value.length && selected.value.length === entries.value.length)
const submitDisabled = computed(() => props.busy || props.commitBlocked || !selected.value.length || !message.value.trim())
const tree = computed(() => buildWorkspaceChangeTree(entries.value))
const visibleNodes = computed(() => flattenWorkspaceChangeTree(tree.value, collapsed.value))
const changeRows = computed(() => {
  const checked = new Set(selected.value)
  return visibleNodes.value.map((node) => {
    if (node.kind === 'file') return { ...node, checked: checked.has(node.path) }
    const count = node.paths.filter((path) => checked.has(path)).length
    return { ...node, checked: count === node.paths.length, indeterminate: count > 0 && count < node.paths.length }
  })
})

watch(() => props.changes, (changes, previous) => {
  const before = previous?.selection
  if (!changes?.selection || !before || changes.selection.root !== before.root || changes.selection.projectId !== before.projectId) {
    selected.value = []
    activePath.value = ''
    collapsed.value.clear()
    return
  }
  const current = new Set(changes.entries.map(({ path }) => path))
  selected.value = selected.value.filter((path) => current.has(path))
  if (!current.has(activePath.value)) activePath.value = ''
})

function setChecked(paths: readonly string[], checked: boolean) {
  const next = new Set(selected.value)
  for (const path of paths) {
    if (checked) next.add(path)
    else next.delete(path)
  }
  selected.value = [...next]
}

function toggleFolder(path: string) {
  if (collapsed.value.has(path)) collapsed.value.delete(path)
  else collapsed.value.add(path)
}

function fileIcon(name: string): IconName {
  if (/\.(avif|gif|ico|jpe?g|png|svg|webp)$/iu.test(name)) return 'image-line'
  if (/\.(css|go|html|java|js|json|jsx|less|py|rs|sh|sql|ts|tsx|vue|ya?ml)$/iu.test(name)) return 'file-code-line'
  return 'file-text-line'
}

function openChange(path: string, status: string) {
  activePath.value = path
  emit('preview', path, status)
}

function submitCommit() {
  if (!submitDisabled.value) emit('commit', message.value, selected.value)
}

function handleCommitKeydown(event: KeyboardEvent) {
  if (event.key !== 'Enter' || !(event.ctrlKey || event.metaKey) || event.isComposing || submitDisabled.value) return
  event.preventDefault()
  if (!event.repeat) submitCommit()
}

defineExpose({
  resetCommit() {
    message.value = ''
    selected.value = []
  },
})
</script>

<template>
  <UiBox class="workspace-view workspace-changes">
    <UiSplitPanel
      v-model="listSize"
      class="workspace-changes-split workspace-split"
      direction="column"
      :start-min="110"
      :end-min="156"
      :label="t('repository.resizeChanges')"
    >
      <template #start>
        <UiSection class="workspace-card" :aria-label="t('repository.changedFiles')">
          <UiHeader class="workspace-card-header">
            <UiCheckbox
              :label="t('repository.selectAll')"
              :model-value="allSelected"
              :indeterminate="!!selected.length && !allSelected"
              :disabled="!entries.length || busy"
              @update:model-value="selected = $event ? entries.map(({ path }) => path) : []"
            />
            <UiSubheading class="workspace-card-title">{{ t('repository.changes') }}</UiSubheading>
            <UiBox v-if="changes?.branch" class="workspace-branch-pill" :title="changes.branch">
              <UiIcon name="git-branch-line" />
              <UiInline class="workspace-ellipsis">{{ changes.branch }}</UiInline>
            </UiBox>
            <UiBox class="workspace-card-end">
              <UiInline class="workspace-line-counts">
                <UiInline class="workspace-additions">+{{ changes?.additions ?? 0 }}</UiInline>
                <UiInline class="workspace-deletions">−{{ changes?.deletions ?? 0 }}</UiInline>
              </UiInline>
              <UiIconButton
                class="workspace-card-icon-btn"
                icon="refresh-line"
                :label="t('repository.refresh')"
                :disabled="refreshing || busy"
                @click="emit('refresh')"
              />
            </UiBox>
          </UiHeader>
          <UiBox class="workspace-scroll change-list-body">
            <UiInline v-if="changes?.truncated" class="workspace-note">{{ t('repository.truncated') }}</UiInline>
            <UiBox v-if="changes && !entries.length" class="workspace-empty-state">
              <UiIcon name="checkbox-circle-line" />
              <UiInline>{{ t('repository.noChanges') }}</UiInline>
            </UiBox>
            <UiList v-else-if="entries.length" class="workspace-rows">
              <UiListItem
                v-for="node in changeRows"
                :key="node.kind + ':' + node.path"
                class="change-tree-row"
                :style="{ '--tree-depth': node.depth }"
              >
                <UiCheckbox
                  :label="t('repository.selectPath', { path: node.path })"
                  :model-value="node.checked"
                  :indeterminate="node.kind === 'folder' && node.indeterminate"
                  :disabled="busy"
                  @update:model-value="setChecked(node.kind === 'folder' ? node.paths : [node.path], $event)"
                />
                <UiButton
                  v-if="node.kind === 'folder'"
                  class="workspace-row change-folder-row"
                  :aria-expanded="!collapsed.has(node.path)"
                  :aria-label="t(collapsed.has(node.path) ? 'repository.expandFolder' : 'repository.collapseFolder', { path: node.path })"
                  :title="node.path"
                  @click="toggleFolder(node.path)"
                >
                  <UiIcon :name="collapsed.has(node.path) ? 'arrow-right-s-line' : 'arrow-down-s-line'" />
                  <UiIcon name="folder-3-line" class="change-folder-icon" />
                  <UiInline class="workspace-ellipsis">{{ node.name }}</UiInline>
                </UiButton>
                <UiButton
                  v-else
                  class="workspace-row change-file-row"
                  :title="node.path"
                  :aria-pressed="activePath === node.path"
                  :disabled="busy"
                  @click="openChange(node.path, node.status)"
                >
                  <UiIcon :name="fileIcon(node.name)" class="change-file-icon" />
                  <UiInline class="workspace-ellipsis">{{ node.name }}</UiInline>
                  <UiInline class="workspace-status" :data-status="node.status">{{ node.status }}</UiInline>
                </UiButton>
              </UiListItem>
            </UiList>
          </UiBox>
        </UiSection>
      </template>
      <template #end>
        <UiForm class="workspace-card change-commit-card ui-form--custom" @submit.prevent="submitCommit">
          <UiHeader class="workspace-card-header">
            <UiSubheading class="workspace-card-title">{{ t('repository.commit') }}</UiSubheading>
            <UiInline class="workspace-card-end workspace-meta change-selected-count">
              {{ t('repository.selected', { count: selected.length, total: entries.length }) }}
            </UiInline>
          </UiHeader>
          <UiBox class="change-commit-body">
            <UiTextarea
              id="workspace-commit-message"
              v-model="message"
              bare
              :label="t('repository.commitMessage')"
              :placeholder="t('repository.commitMessage')"
              :disabled="busy"
              maxlength="4096"
              class="change-commit-input"
              @keydown="handleCommitKeydown"
            />
            <UiBox class="change-commit-footer">
              <UiInline class="workspace-meta">{{ t('repository.commitHint') }}</UiInline>
              <UiButton type="submit" class="change-commit-submit" :disabled="submitDisabled">{{ t('repository.commit') }}</UiButton>
            </UiBox>
          </UiBox>
        </UiForm>
      </template>
    </UiSplitPanel>
  </UiBox>
</template>

<style lang="less" scoped>
.change-list-body {
  display: flex;
  flex-direction: column;
}

.change-tree-row {
  --change-indent: min(calc(var(--tree-depth) * 12px), 35%);
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  min-height: 28px;
  padding-inline-start: calc(2px + var(--change-indent));
}

.change-folder-row,
.change-file-row { padding-inline-start: 5px; }

.change-folder-row {
  font-size: 0.76rem;
  font-weight: 600;
}

.change-folder-icon { color: var(--folder); }
.change-file-icon { color: var(--muted-icon); }
.change-selected-count { font-variant-numeric: tabular-nums; }

.change-commit-body {
  display: flex;
  flex: 1 1 0;
  flex-direction: column;
  gap: 8px;
  min-height: 0;
  padding: 8px;
}

.change-commit-body .change-commit-input {
  padding: 7px 9px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--sidebar-bg);
  color: var(--foreground);
  font: 0.78rem/1.5 ui-monospace, monospace;
  transition: border-color var(--duration-fast), background-color var(--duration-fast);

  &:focus {
    border-color: var(--border-hover);
    background: var(--surface);
  }
}

.change-commit-footer {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.change-commit-submit {
  flex: none;
  min-height: 30px;
  padding: 0 12px;
  border-radius: var(--radius-sm);
  font-size: 0.75rem;
}
</style>
