<script setup lang="ts">
import { t } from '../../shared/i18n'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'

defineProps<{ busy: boolean }>()
const emit = defineEmits<{ confirm: [] }>()
const open = defineModel<boolean>({ required: true })
</script>

<template>
  <UiConfirmDialog
    v-model="open"
    :title="t('chat.revertMessage')"
    :message="t('chat.revertConfirm')"
    :confirm-label="t('chat.revertAction')"
    :busy="busy"
    dismiss-while-busy
    spacing="form"
    @confirm="emit('confirm')"
  />
</template>
