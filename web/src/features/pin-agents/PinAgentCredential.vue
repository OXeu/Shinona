<script setup lang="ts">
import { useCopyFeedback } from '../../shared/useCopyFeedback'
import { t } from '../../shared/i18n'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import { UiBox, UiInline, UiPre } from '../../shared/ui/elements'

defineProps<{ label: string; value: string; copyLabel: string }>()

const { copy } = useCopyFeedback({ success: 'chat.messageCopied', failure: 'chat.copyMessageFailed' })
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
        @click="copy(value)"
      />
    </UiBox>
  </UiBox>
</template>
