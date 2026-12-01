<script setup lang="ts">
import { copyText } from '../../shared/clipboard'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import { UiBox, UiInline, UiPre } from '../../shared/ui/elements'

const props = defineProps<{ label: string; value: string; copyLabel: string }>()

async function copy() {
  try {
    await copyText(props.value)
    notify.success(t('chat.messageCopied'))
  } catch {
    notify.error(t('chat.copyMessageFailed'))
  }
}
</script>

<template>
  <UiBox class="pin-credential">
    <UiInline class="pin-help">{{ label }}</UiInline>
    <UiBox class="pin-credential-value">
      <UiPre>{{ value || t('common.unavailable') }}</UiPre>
      <UiIconButton
        icon="file-copy-line"
        :label="copyLabel"
        :disabled="!value"
        @click="copy"
      />
    </UiBox>
  </UiBox>
</template>
