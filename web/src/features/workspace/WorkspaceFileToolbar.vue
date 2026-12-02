<script setup lang="ts">
import { t } from '../../shared/i18n'
import UiFilePicker from '../../shared/ui/UiFilePicker.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import { UiAnchor, UiBox, UiButton } from '../../shared/ui/elements'

defineProps<{ disabled: boolean; archiveUrl: string }>()
const emit = defineEmits<{ select: [file: File]; mkdir: [] }>()
</script>

<template>
  <UiBox class="files-toolbar">
    <UiFilePicker
      :label="t('repository.uploadFile')"
      icon="upload-2-line"
      :disabled="disabled"
      @select="emit('select', $event)"
    />
    <UiButton class="secondary-button" :disabled="disabled" @click="emit('mkdir')">
      <UiIcon name="folder-add-line" />
      {{ t('repository.newFolder') }}
    </UiButton>
    <UiAnchor class="secondary-button" :href="archiveUrl" download>
      <UiIcon name="download-2-line" />
      {{ t('repository.downloadFolder') }}
    </UiAnchor>
  </UiBox>
</template>

<style lang="less" scoped>
.files-toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  padding: 6px 8px;
  border-bottom: 1px solid var(--border);
  font-size: 0.75rem;
}

.files-toolbar :deep(.secondary-button) {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px 7px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  text-decoration: none;
}
</style>
