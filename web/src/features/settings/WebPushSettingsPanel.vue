<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { formatTime } from '../../shared/time'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiSection, UiSubheading } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import {
  browserPushSubscription,
  serializePushSubscription,
  subscribeBrowserPush,
  supportsWebPush,
  unsubscribeBrowserPush,
} from '../notifications/webPush'
import { webPushApi } from '../notifications/webPushApi'
import type { WebPushStatus, WebPushSubscription } from '../notifications/webPushApi'

const { busy, perform } = useAsyncAction('webPush.actionFailed')
const supported = supportsWebPush()
const status = ref<WebPushStatus>()
const local = shallowRef<PushSubscription | null>(null)
const browserUnavailable = ref(!supported)
const permission = ref(supported ? Notification.permission : undefined)
const current = computed(() => status.value?.subscriptions.find(entry => entry.endpoint === local.value?.endpoint))
const canEnable = computed(() => !!status.value?.enabled && !!status.value.publicKey && !browserUnavailable.value)
const browserStatus = computed(() => {
  if (browserUnavailable.value) return 'webPush.unsupported'
  return current.value ? 'webPush.subscribed' : 'webPush.notSubscribed'
})
let pending: PushSubscription | null = null

function isCurrent(entry: WebPushSubscription) {
  return entry.id === current.value?.id
}

async function fetchStatus(signal: AbortSignal) {
  const result = await webPushApi.status(signal)
  if (!signal.aborted) status.value = { ...result, subscriptions: result.subscriptions ?? [] }
}

function load() {
  return perform(async (signal) => {
    await fetchStatus(signal)
    if (signal.aborted || !supported) return
    try {
      local.value = await browserPushSubscription()
      browserUnavailable.value = false
    } catch {
      browserUnavailable.value = true
    }
  }, 'webPush.loadFailed')
}

function enable() {
  const settings = status.value
  if (!settings?.enabled || !settings.publicKey || browserUnavailable.value) return
  return perform(async (signal) => {
    const subscription = await subscribeBrowserPush(settings.publicKey, pending, signal)
    if (signal.aborted) return
    permission.value = Notification.permission
    if (!subscription) {
      notify.error(t('webPush.permissionRequired'))
      return
    }
    pending = subscription
    local.value = subscription
    const saved = await webPushApi.subscribe(serializePushSubscription(subscription), signal)
    if (signal.aborted) return
    settings.subscriptions = [...settings.subscriptions.filter(entry => entry.id !== saved.subscription.id), saved.subscription]
    pending = null
    notify.success(t('webPush.enabledHere'))
  })
}

function removeFromList(entry: WebPushSubscription) {
  if (status.value) status.value.subscriptions = status.value.subscriptions.filter(({ id }) => id !== entry.id)
}

async function clearLocal(endpoint: string) {
  const subscription = local.value
  if (subscription?.endpoint !== endpoint) return
  await unsubscribeBrowserPush(subscription)
  local.value = null
}

function disable() {
  const entry = current.value
  if (!entry) return
  return perform(async (signal) => {
    await webPushApi.unsubscribe(entry.endpoint, signal)
    if (signal.aborted) return
    removeFromList(entry)
    await clearLocal(entry.endpoint)
    if (!signal.aborted) notify.success(t('webPush.disabledHere'))
  })
}

function remove(entry: WebPushSubscription) {
  return perform(async (signal) => {
    await webPushApi.remove(entry.id, signal)
    if (signal.aborted) return
    removeFromList(entry)
    await clearLocal(entry.endpoint)
    if (!signal.aborted) notify.success(t('webPush.removed'))
  })
}

async function test() {
  await perform(async (signal) => {
    await webPushApi.test(signal)
    if (!signal.aborted) notify.success(t('notifications.testSent'))
  }, 'notifications.testFailed')
  await perform(fetchStatus, 'webPush.loadFailed')
}

onMounted(load)
</script>

<template>
  <UiSection class="settings-card" :aria-label="t('webPush.title')">
    <UiBox class="settings-card-header">
      <UiSubheading>{{ t('webPush.title') }}</UiSubheading>
      <UiBox v-if="status" class="push-actions">
        <UiButton
          v-if="current"
          class="outline-button"
          :disabled="busy"
          @click="disable"
        >
          {{ t('webPush.disable') }}
        </UiButton>
        <UiButton
          v-else
          class="outline-button"
          :class="{ 'push-enable': canEnable && permission !== 'denied' }"
          :disabled="busy || !canEnable"
          @click="enable"
        >
          {{ t('webPush.enable') }}
        </UiButton>
        <UiButton
          class="outline-button"
          :disabled="busy || !status.enabled || !status.subscriptions.length"
          @click="test"
        >
          {{ t('webPush.test') }}
        </UiButton>
      </UiBox>
      <UiBox v-if="status" class="push-status">
        <UiInline class="push-status-text" :data-subscribed="!browserUnavailable && !!current || undefined">
          {{ t(browserStatus) }}
        </UiInline>
        <UiInline class="push-detail">
          {{ t(status.enabled ? 'webPush.configured' : 'webPush.notConfigured') }}
          {{ !browserUnavailable && permission === 'denied' ? t('webPush.permissionBlocked') : '' }}
        </UiInline>
      </UiBox>
    </UiBox>
    <template v-if="status">
      <UiList v-if="status.subscriptions.length" class="push-list" :aria-label="t('webPush.devices')">
        <UiListItem v-for="entry in status.subscriptions" :key="entry.id" class="push-row">
          <UiBox class="push-device">
            <UiBox class="push-device-heading">
              <UiInline class="push-device-name">{{ entry.userAgent || t('webPush.unknownBrowser') }}</UiInline>
              <UiInline v-if="isCurrent(entry)" class="ui-badge" data-tone="accent">{{ t('webPush.thisBrowser') }}</UiInline>
            </UiBox>
            <UiInline class="push-detail">
              {{ entry.lastUsedAt ? t('webPush.lastUsed', { time: formatTime(entry.lastUsedAt) }) : t('webPush.neverUsed') }}
            </UiInline>
          </UiBox>
          <UiButton
            class="outline-button compact-button danger push-remove"
            :disabled="busy"
            :aria-label="t('webPush.removeFor', { browser: entry.userAgent || t('webPush.unknownBrowser') })"
            @click="remove(entry)"
          >
            {{ t('common.remove') }}
          </UiButton>
        </UiListItem>
      </UiList>
      <UiInline v-else class="push-detail">{{ t('webPush.noDevices') }}</UiInline>
    </template>
    <UiSpinner v-else-if="busy" />
    <UiBox v-else class="form-fields">
      <UiInline class="push-detail">{{ t('webPush.loadFailed') }}</UiInline>
      <UiButton class="secondary-button" @click="load">{{ t('common.retry') }}</UiButton>
    </UiBox>
  </UiSection>
</template>

<style lang="less" scoped>
.push-actions, .push-row, .push-device-heading {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.push-enable { border-color: var(--primary); background: var(--primary); color: var(--on-primary); }
.push-enable:hover:not(:disabled) {
  border-color: var(--primary-hover);
  background: var(--primary-hover);
  color: var(--on-primary);
}
.push-status {
  display: grid;
  flex-basis: 100%;
  gap: 4px;
}
.push-status-text {
  color: var(--foreground-soft);
  font-size: 0.8125rem;
  font-weight: 550;
}
.push-status-text[data-subscribed='true'] { color: var(--success); }
.push-list { display: grid; gap: 8px; margin: 0; padding: 0; list-style: none; }
.push-row {
  padding: 10px;
  border-radius: var(--radius-card);
  background: var(--surface-2);
}
.push-device { display: grid; flex: 1 1 12rem; min-width: 0; gap: 4px; overflow-wrap: anywhere; }
.push-device-name { font-weight: 600; }
.push-detail { color: var(--muted); font-size: 0.8125rem; }
.push-remove { margin-inline-start: auto; }
</style>
