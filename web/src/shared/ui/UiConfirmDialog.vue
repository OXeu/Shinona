<script setup lang="ts">
import { t } from '../i18n'
import ModalDialog from '@oxeu/center-common/ui/ModalDialog.vue'
import { UiBox, UiButton, UiForm } from './elements'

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
  <ModalDialog
    :open="open"
    :title="title"
    :close-label="t('common.close')"
    :busy="busy && !dismissWhileBusy"
    max-width-class="confirmation-modal"
    @close="open = false"
  >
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
  </ModalDialog>
</template>

<style lang="less" scoped>
.ui-confirm-form > .form-actions {
  margin-top: 0.875rem;
}
</style>
