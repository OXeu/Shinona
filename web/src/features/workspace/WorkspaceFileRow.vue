<script setup lang="ts">
import { t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import { UiAnchor, UiBox, UiButton, UiInline, UiListItem } from '../../shared/ui/elements'
import { fileIcon } from './fileIcons'
import type { WorkspaceEntry } from './workspaceApi'

defineProps<{ entry: WorkspaceEntry; selected: boolean; disabled: boolean; downloadUrl?: string }>()
const emit = defineEmits<{ open: []; delete: [] }>()
</script>

<template>
  <UiListItem class="files-entry" :data-selected="selected">
    <UiButton
      class="workspace-row files-row"
      :class="{ 'files-row--directory': entry.directory }"
      :title="entry.name"
      :aria-pressed="entry.directory ? undefined : selected"
      :disabled="disabled"
      @click="emit('open')"
    >
      <UiIcon class="files-entry-icon" :name="entry.directory ? 'folder-3-line' : fileIcon(entry.name)" />
      <UiInline class="workspace-ellipsis">{{ entry.name }}</UiInline>
      <UiIcon v-if="entry.directory" class="files-chevron" name="arrow-right-s-line" />
    </UiButton>
    <UiBox v-if="downloadUrl || !entry.directory" class="files-entry-actions">
      <UiAnchor
        v-if="downloadUrl"
        class="icon-button workspace-card-icon-btn"
        :href="downloadUrl"
        :aria-label="t('repository.downloadNamed', { name: entry.name })"
        :title="t('repository.downloadFile')"
        download
      >
        <UiIcon name="download-2-line" />
      </UiAnchor>
      <UiIconButton
        v-if="!entry.directory"
        class="workspace-card-icon-btn files-entry-delete"
        icon="delete-bin-line"
        :label="t('repository.deleteNamed', { name: entry.name })"
        :disabled="disabled"
        @click="emit('delete')"
      />
    </UiBox>
  </UiListItem>
</template>

<style lang="less" scoped>
.files-entry {
  display: flex;
  align-items: center;
  height: 36px;
  border-radius: var(--radius-md);
}

.files-entry:is(:hover, :focus-within) { background: var(--surface-2); }
.files-entry[data-selected='true'] { background: var(--selection-bg); }

.files-entry .files-row {
  flex: 1 1 0;
  height: 100%;
  gap: 9px;
  padding: 6px 10px;
  background: transparent;
  font-size: 0.84rem;
  font-weight: 450;
}

.files-entry-actions {
  display: flex;
  flex: none;
  gap: 2px;
  padding-inline-end: 4px;
  transition: opacity var(--duration-fast);
}

.files-entry-delete.icon-button:is(:hover, :focus-visible):not(:disabled) {
  color: var(--danger);
}

.files-row--directory { font-weight: 550; }
.files-row--directory .files-entry-icon { color: var(--folder); }

.files-entry-icon {
  flex: none;
  color: var(--muted-icon);
  font-size: 1.05rem;
}

.files-chevron {
  flex: none;
  color: var(--muted-icon);
  font-size: 1rem;
  transition: color var(--duration-fast), translate var(--duration-fast);
}

.files-row:hover .files-chevron {
  color: var(--foreground);
  translate: 2px;
}

@media (hover: hover) and (pointer: fine) {
  .files-entry:not(:is(:hover, :focus-within, [data-selected='true'])) .files-entry-actions {
    max-inline-size: 0;
    overflow: clip;
    padding-inline-end: 0;
    opacity: 0;
    pointer-events: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .files-chevron,
  .files-entry-actions { transition: none; }
}
</style>
