<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import { UiBox, UiButton, UiForm, UiSubheading } from '../../shared/ui/elements'

const props = defineProps<{
  operation?: 'folder' | 'archive' | 'delete'
  busy: boolean
  fileName?: string
  deletePath: string
}>()
const emit = defineEmits<{ dismiss: []; mkdir: [name: string]; upload: [extract: boolean]; delete: [] }>()
const folderName = ref('')
const extract = ref(false)
const nameId = useId()
const validName = computed(() => {
  const name = folderName.value.trim()
  return Boolean(name && name !== '.' && name !== '..' && !name.includes('/') && !name.includes('\\'))
})
const folderOpen = computed(() => props.operation === 'folder')
const archiveOpen = computed(() => props.operation === 'archive')
const deleteOpen = computed(() => props.operation === 'delete')

watch(() => props.operation, () => {
  folderName.value = ''
  extract.value = false
})

function dismissOnClose(open: boolean) {
  if (!open) emit('dismiss')
}

function submitFolder() {
  if (!props.busy && validName.value) emit('mkdir', folderName.value.trim())
}
</script>

<template>
  <UiDialog
    :model-value="folderOpen"
    :label="t('repository.newFolder')"
    :busy="busy"
    @update:model-value="dismissOnClose"
  >
    <UiSubheading>{{ t('repository.newFolder') }}</UiSubheading>
    <UiForm @submit.prevent="submitFolder">
      <UiInput
        :id="nameId"
        v-model="folderName"
        :label="t('repository.folderName')"
        :disabled="busy"
        autofocus
      />
      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="emit('dismiss')">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :disabled="busy || !validName">{{ t('repository.createFolder') }}</UiButton>
      </UiBox>
    </UiForm>
  </UiDialog>
  <UiDialog
    :model-value="archiveOpen"
    :label="t('repository.uploadArchive')"
    :busy="busy"
    @update:model-value="dismissOnClose"
  >
    <UiSubheading>{{ t('repository.uploadArchive') }}</UiSubheading>
    <UiBox class="dialog-message workspace-upload-name">{{ fileName }}</UiBox>
    <UiForm @submit.prevent="emit('upload', extract)">
      <UiSwitch v-model="extract" :label="t('repository.extractArchive')" :disabled="busy" />
      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="emit('dismiss')">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :disabled="busy">{{ t('repository.uploadFile') }}</UiButton>
      </UiBox>
    </UiForm>
  </UiDialog>
  <UiConfirmDialog
    :model-value="deleteOpen"
    :title="t('repository.deleteFile')"
    :message="t('repository.deleteConfirm', { path: deletePath })"
    :confirm-label="t('repository.delete')"
    :busy="busy"
    @update:model-value="dismissOnClose"
    @confirm="emit('delete')"
  />
</template>

<style lang="less" scoped>
.workspace-upload-name {
  margin-bottom: 8px;
  overflow-wrap: anywhere;
}
</style>
