<script setup lang="ts">
import { t } from '../i18n'
import UiDialog from './UiDialog.vue'
import { UiBox, UiButton, UiForm, UiSubheading } from './elements'

defineProps<{
  title: string
  message?: string
  confirmLabel?: string
  cancelLabel?: string
  confirmClass?: string
  cancelClass?: string
  busy?: boolean
  dismissWhileBusy?: boolean
  confirmDisabled?: boolean
  spacing?: 'form' | 'default'
}>()
const emit = defineEmits<{ confirm: [] }>()
const open = defineModel<boolean>({ required: true })
</script>

<template>
  <UiDialog v-model="open" :label="title" :busy="busy && !dismissWhileBusy">
    <UiSubheading>{{ title }}</UiSubheading>
    <UiForm
      :class="{ 'ui-form--custom ui-confirm-form': spacing !== 'form' }"
      @submit.prevent="emit('confirm')"
    >
      <UiBox v-if="message" class="dialog-message">{{ message }}</UiBox>
      <UiBox class="form-actions">
        <UiButton
          :class="cancelClass ?? 'secondary-button'"
          :disabled="busy"
          @click="open = false"
        >
          {{ cancelLabel ?? t('common.cancel') }}
        </UiButton>
        <UiButton
          type="submit"
          :class="confirmClass"
          :disabled="busy || confirmDisabled"
        >
          {{ confirmLabel ?? title }}
        </UiButton>
      </UiBox>
    </UiForm>
  </UiDialog>
</template>

<style lang="less" scoped>
.ui-confirm-form > .form-actions {
  margin-top: 0.875rem;
}
</style>
