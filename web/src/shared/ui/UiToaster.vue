<script setup lang="ts">
import { onMounted, onUnmounted, shallowRef, watch } from 'vue'

import { t } from '../i18n'
import { notificationHost, notificationView } from '../notifications'
import UiIcon from './UiIcon.vue'
import UiIconButton from './UiIconButton.vue'

defineProps<{ belowHeader: boolean }>()

const state = shallowRef(notificationView.state())
let unsubscribe: (() => void) | undefined

function resumeNotifications() {
  notificationView.resume()
}

watch(notificationHost, resumeNotifications, { flush: 'post' })

onMounted(() => {
  const sync = () => {
    state.value = notificationView.state()
  }
  unsubscribe = notificationView.subscribe(sync)
  window.addEventListener('blur', resumeNotifications)
  sync()
})

onUnmounted(() => {
  unsubscribe?.()
  window.removeEventListener('blur', resumeNotifications)
})
</script>

<template>
  <Teleport :to="notificationHost ?? 'body'">
    <div class="notification-announcement" role="status">{{ state.status }}</div>
    <div class="notification-announcement" role="alert">{{ state.alert }}</div>
    <ol class="notification-list" :class="{ 'notification-list--below-header': belowHeader }">
      <li
        v-for="item in state.toasts"
        :key="item.id"
        class="notification"
        :data-tone="item.type"
        :data-phase="item.phase"
        @pointerenter="notificationView.pause(item.id)"
        @pointerleave="notificationView.resume(item.id)"
        @focusin="notificationView.pause(item.id)"
        @focusout="notificationView.resume(item.id)"
      >
        <UiIcon :name="item.type === 'error' ? 'error-warning-line' : 'checkbox-circle-line'" />
        <span class="notification-title">{{ item.title }}</span>
        <span v-if="item.count > 1">{{ item.count }}</span>
        <UiIconButton
          icon="close-line"
          :label="t('common.close')"
          @click="notificationView.dismiss(item.id)"
        />
      </li>
    </ol>
  </Teleport>
</template>

<style scoped lang="less">
.notification-announcement {
  position: fixed;
  clip-path: inset(50%);
  width: 1px;
  height: 1px;
  overflow: hidden;
  white-space: nowrap;
}

.notification-list {
  position: fixed;
  z-index: var(--z-toast);
  // Extend the scroll area so the shadow fits while the toast keeps its 12px and 16px offsets.
  inset-block-start: -4px;
  inset-inline-end: -8px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  inline-size: min(calc(24rem + 52px), calc(100vw + 8px));
  max-block-size: 50vh;
  margin: 0;
  padding-block: 16px 32px;
  padding-inline: 28px 24px;
  overflow: auto;
  list-style: none;
  pointer-events: none;
}

.notification-list--below-header { inset-block-start: calc(var(--header-height) - 4px); }

.notification {
  display: flex;
  align-items: center;
  gap: 8px;
  align-self: flex-end;
  max-inline-size: 100%;
  padding: 6px 8px 6px 12px;
  border: 1px solid color-mix(in srgb, var(--notification-tone) 25%, var(--border));
  border-radius: var(--radius-lg);
  color: var(--foreground);
  background: var(--elevated);
  box-shadow: var(--shadow-md);
  pointer-events: auto;
  transition: opacity 150ms ease, transform 220ms cubic-bezier(0.34, 1.56, 0.64, 1);
  --notification-tone: var(--success);
}

.notification[data-tone='error'] { --notification-tone: var(--danger); }
.notification > :first-child { color: var(--notification-tone); }
.notification-title { overflow-wrap: anywhere; }
.notification[data-phase='enter'] {
  opacity: 0;
  transform: translateY(-6px) scale(0.97);
}
.notification[data-phase='closing'],
.notification[data-phase='exit'] {
  opacity: 0;
  transform: translateY(-4px);
  transition: opacity 120ms ease, transform 120ms ease;
}

@media (prefers-reduced-motion: reduce) {
  .notification,
  .notification[data-phase='closing'],
  .notification[data-phase='exit'] { transition: none; }
}
</style>
