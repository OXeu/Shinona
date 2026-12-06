<script setup lang="ts">
import { t } from '../../shared/i18n'
import UiFilePicker from '../../shared/ui/UiFilePicker.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import { UiBox, UiButton } from '../../shared/ui/elements'

defineProps<{ disabled: boolean }>()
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
    <UiButton class="outline-button compact-button" :disabled="disabled" @click="emit('mkdir')">
      <UiIcon name="folder-add-line" />
      {{ t('repository.newFolder') }}
    </UiButton>
  </UiBox>
</template>

<style lang="less" scoped>
@import (reference) '../../shared/ui/styles/buttons.less';

.files-toolbar {
  display: flex;
  flex: none;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  padding: 2px 10px 8px;
}

.files-toolbar :deep(.secondary-button),
.files-toolbar > .outline-button {
  .outline-button();
  .compact-button();
  height: 30px;
  min-height: 30px;
  padding: 4px 10px;
  border-radius: var(--radius-md);
  font-size: 0.78rem;
}
</style>
