<script setup lang="ts">
import { t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import { UiAnchor, UiButton, UiInline, UiListItem } from '../../shared/ui/elements'
import { fileIcon } from './fileIcons'
import type { WorkspaceEntry } from './workspaceApi'

defineProps<{ entry: WorkspaceEntry; selected: boolean; disabled: boolean; downloadUrl?: string }>()
const emit = defineEmits<{ open: []; delete: [] }>()
</script>

<template>
  <UiListItem class="files-entry">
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
      class="workspace-card-icon-btn"
      icon="delete-bin-line"
      :label="t('repository.deleteNamed', { name: entry.name })"
      :disabled="disabled"
      @click="emit('delete')"
    />
  </UiListItem>
</template>

<style lang="less" scoped>
.files-entry {
  display: flex;
  align-items: center;
  gap: 2px;
}

.files-row:not(.files-row--directory) { font-family: ui-monospace, monospace; }
.files-row--directory { font-weight: 550; }
.files-row--directory .files-entry-icon { color: var(--folder); }

.files-entry-icon,
.files-chevron { color: var(--muted-icon); }

.files-chevron { transition: color var(--duration-fast), translate var(--duration-fast); }

.files-row:hover .files-chevron {
  color: var(--foreground);
  translate: 2px;
}

@media (prefers-reduced-motion: reduce) {
  .files-chevron { transition: none; }
}
</style>
