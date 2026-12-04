<script setup lang="ts">
import { useModalDialog } from '@oxeu/center-common/ui/modal-dialog.ts'
import { useTemplateRef } from 'vue'

const props = defineProps<{ label: string; busy?: boolean }>()
const open = defineModel<boolean>({ required: true })
const dialog = useTemplateRef<HTMLDialogElement>('dialog')
const { requestClose, onNativeClose } = useModalDialog(
  dialog,
  () => open.value,
  () => !!props.busy,
  () => { open.value = false },
)
</script>

<template>
  <dialog
    ref="dialog"
    class="dialog-panel ui-dialog"
    :aria-label="label"
    @cancel.self.prevent="requestClose"
    @close="onNativeClose"
  >
    <slot />
  </dialog>
</template>
