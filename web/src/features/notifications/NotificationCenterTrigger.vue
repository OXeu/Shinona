<script lang="ts">
import { defineAsyncComponent } from 'vue'

const NotificationCenterDialog = defineAsyncComponent(() => import('./NotificationCenterDialog.vue'))
</script>

<script setup lang="ts">
import Button from '@oxeu/center-common/ui/Button.vue'
import { computed, onMounted, onScopeDispose, ref, watch } from 'vue'

import { t } from '../../shared/i18n'
import { UiBox, UiInline } from '../../shared/ui/elements'
import { usePageWake } from '../../shared/usePageWake'
import { useNotificationStore } from './notificationStore'

const props = defineProps<{ accountId: string }>()
const store = useNotificationStore()
const open = ref(false)
const openedOnce = ref(false)
const label = computed(() => store.unreadCount
  ? t('notifications.unreadCount', { count: store.unreadCount })
  : t('notifications.title'))

function refresh() {
  if (!document.hidden) void store.refresh()
}

function openCenter() {
  openedOnce.value = true
  open.value = true
  void store.refresh()
}

watch(() => props.accountId, id => {
  open.value = false
  store.useAccount(id)
  refresh()
}, { immediate: true, flush: 'sync' })

usePageWake({ visibility: refresh, online: refresh })
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  timer = setInterval(refresh, 30_000)
})
onScopeDispose(() => {
  clearInterval(timer)
  store.useAccount(undefined)
})
</script>

<template>
  <UiBox class="notification-trigger">
    <Button
      variant="ghost"
      content="icon"
      icon="notification-3-line"
      :aria-label="label"
      :title="label"
      aria-haspopup="dialog"
      @click="openCenter"
    />
    <UiInline v-if="store.unreadCount" class="notification-count" aria-hidden="true">
      {{ store.unreadCount > 99 ? '99+' : store.unreadCount }}
    </UiInline>
  </UiBox>
  <NotificationCenterDialog v-if="openedOnce" v-model="open" />
</template>

<style lang="less" scoped>
.notification-trigger { position: relative; flex: none; }
.notification-count {
  position: absolute;
  inset-block-start: 1px;
  inset-inline-end: 1px;
  min-width: 1rem;
  padding-inline: 3px;
  border-radius: var(--radius-full);
  color: var(--on-primary);
  background: var(--primary);
  box-shadow: 0 0 0 2px var(--background);
  font-size: 0.65rem;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  line-height: 1rem;
  text-align: center;
  pointer-events: none;
}
</style>
