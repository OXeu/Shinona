<script setup lang="ts">
import { t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import { UiBox, UiButton, UiPre } from '../../shared/ui/elements'

defineProps<{
  text: string
  tone?: 'error'
  retryable?: boolean
  retryDisabled?: boolean
  retryLabel?: string
  showDetails?: boolean
}>()
const emit = defineEmits<{ retry: []; details: [] }>()
</script>

<template>
  <UiBox class="chat-system-message" :data-tone="tone">
    <UiIcon v-show="tone === 'error'" name="error-warning-line" />
    <UiPre>{{ text }}</UiPre>
    <UiBox v-show="retryable || showDetails" class="system-message-actions">
      <UiButton
        v-show="retryable"
        class="system-message-action"
        :disabled="retryDisabled"
        @click="emit('retry')"
      >
        {{ retryLabel ?? t('chat.retryTurn') }}
      </UiButton>
      <UiButton v-show="showDetails" class="system-message-action" @click="emit('details')">
        {{ t('chat.failureDetails') }}
      </UiButton>
    </UiBox>
  </UiBox>
</template>

<style lang="less" scoped>
.chat-system-message {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 5px 12px;
  border-radius: var(--radius-full);
  background: var(--sidebar-bg);
  color: var(--muted);
}

.chat-system-message > .ui-icon {
  flex: none;
  font-size: 0.95rem;
}

.chat-system-message[data-tone='error'] {
  border-radius: var(--radius-md);
  color: var(--danger);
  background: color-mix(in srgb, var(--danger) 10%, var(--surface));
}

.chat-system-message pre {
  font-size: 0.77rem;
  line-height: 1.4;
}

.system-message-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.system-message-action {
  min-height: 0;
  padding: 0 3px;
  border: 0;
  color: inherit;
  background: transparent;
  font: inherit;
  font-size: 0.77rem;
  text-decoration: underline;
  white-space: nowrap;
}
</style>
