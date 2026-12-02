<script setup lang="ts">
import { ref, useId, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiTextarea from '../../shared/ui/UiTextarea.vue'
import { UiBox, UiButton, UiForm, UiSubheading } from '../../shared/ui/elements'

defineProps<{ busy: boolean }>()
const emit = defineEmits<{ save: [input: { name: string; description?: string }] }>()
const open = defineModel<boolean>({ required: true })
const nameId = useId()
const descriptionId = useId()
const name = ref('')
const description = ref('')

watch(open, (value) => {
  if (!value) return
  name.value = ''
  description.value = ''
})

function submit() {
  const title = name.value.trim()
  if (title) emit('save', { name: title, description: description.value.trim() || undefined })
}
</script>

<template>
  <UiDialog v-model="open" :label="t('snapshots.save')" :busy="busy">
    <UiBox class="dialog-header">
      <UiSubheading>{{ t('snapshots.save') }}</UiSubheading>
      <UiIconButton
        icon="close-line"
        :label="t('common.close')"
        :disabled="busy"
        @click="open = false"
      />
    </UiBox>
    <UiForm @submit.prevent="submit">
      <UiInput
        :id="nameId"
        v-model="name"
        :label="t('snapshots.name')"
        :disabled="busy"
        autofocus
        required
      />
      <UiTextarea
        :id="descriptionId"
        v-model="description"
        :label="t('snapshots.description')"
        :disabled="busy"
        rows="3"
      />
      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :disabled="busy || !name.trim()">{{ t(busy ? 'settings.saving' : 'snapshots.save') }}</UiButton>
      </UiBox>
    </UiForm>
  </UiDialog>
</template>
