<script setup lang="ts">
import { onMounted, ref } from 'vue'

import { notificationsApi } from '../notifications/notificationsApi'
import type { NotificationChannel } from '../notifications/notificationsApi'
import { channelKindLabels } from '../notifications/presentation'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { formatTime } from '../../shared/time'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiMoreMenu from '../../shared/ui/UiMoreMenu.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiSection, UiSubheading } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import NotificationChannelFormDialog from './NotificationChannelFormDialog.vue'
import NotificationPreferencesPanel from './NotificationPreferencesPanel.vue'
import WebPushSettingsPanel from './WebPushSettingsPanel.vue'

const { busy, perform } = useAsyncAction('notifications.channelActionFailed')
const channels = ref<NotificationChannel[]>()
const selected = ref<NotificationChannel>()
const formOpen = ref(false)
const confirmOpen = ref(false)

function fetchChannels(signal: AbortSignal) {
  return notificationsApi.listChannels(signal).then(result => {
    if (!signal.aborted) channels.value = result.channels ?? []
  })
}

function load() {
  return perform(fetchChannels, 'notifications.channelsLoadFailed')
}

function select(action: 'edit' | 'delete', channel?: NotificationChannel, close?: (restoreFocus: boolean) => void) {
  close?.(true)
  selected.value = channel
  if (action === 'edit') formOpen.value = true
  else confirmOpen.value = true
}

function save(channel: NotificationChannel) {
  const list = channels.value ?? []
  channels.value = list.some(({ id }) => id === channel.id)
    ? list.map(entry => entry.id === channel.id ? channel : entry)
    : [...list, channel]
}

function toggle(entry: NotificationChannel, enabled: boolean) {
  return perform(async (signal) => {
    const { channel } = await notificationsApi.updateChannel(entry.id, { enabled }, signal)
    if (signal.aborted) return
    save(channel)
    notify.success(t('notifications.channelSaved'))
  })
}

function testChannel(entry: NotificationChannel) {
  return perform(async (signal) => {
    try {
      const { channel } = await notificationsApi.testChannel(entry.id, signal)
      if (signal.aborted) return
      save(channel)
      if (channel.lastError) notify.error(t('notifications.testFailed'))
      else notify.success(t('notifications.testSent'))
    } catch (error) {
      if (!signal.aborted) await fetchChannels(signal).catch(() => undefined)
      throw error
    }
  }, 'notifications.testFailed')
}

function remove() {
  const id = selected.value?.id
  if (!id) return
  return perform(async (signal) => {
    await notificationsApi.deleteChannel(id, signal)
    if (signal.aborted) return
    channels.value = channels.value?.filter(entry => entry.id !== id)
    confirmOpen.value = false
    notify.success(t('notifications.channelDeleted'))
  })
}

onMounted(load)
</script>

<template>
  <UiSection class="notification-settings" :aria-label="t('notifications.title')">
    <UiSection class="form-fields" :aria-label="t('notifications.channels')">
      <UiBox class="channel-heading">
        <UiSubheading>{{ t('notifications.channels') }}</UiSubheading>
        <UiButton class="secondary-button" :disabled="busy || !channels" @click="select('edit')">
          <UiIcon name="add-line" /> {{ t('notifications.addChannel') }}
        </UiButton>
      </UiBox>
      <UiList v-if="channels?.length" class="channel-list">
        <UiListItem v-for="channel in channels" :key="channel.id" class="channel-row">
          <UiBox class="channel-meta">
            <UiBox class="channel-heading">
              <UiInline class="channel-name">{{ channel.name }}</UiInline>
              <UiInline class="channel-kind">{{ t(channelKindLabels[channel.kind]) }}</UiInline>
            </UiBox>
            <UiInline class="channel-detail">
              {{ channel.lastSentAt
                ? t('notifications.lastSent', { time: formatTime(channel.lastSentAt) })
                : t('notifications.neverSent') }}
            </UiInline>
            <UiInline v-if="channel.lastError" class="channel-detail channel-error">
              {{ t('notifications.lastError', { error: channel.lastError }) }}
            </UiInline>
          </UiBox>
          <UiBox class="channel-actions">
            <UiSwitch
              compact
              :model-value="channel.enabled"
              :label="t('notifications.enabledFor', { name: channel.name })"
              :disabled="busy"
              @update:model-value="toggle(channel, $event)"
            />
            <UiButton class="secondary-button" :disabled="busy" @click="testChannel(channel)">
              {{ t('notifications.test') }}
            </UiButton>
            <UiMoreMenu :label="t('notifications.actionsFor', { name: channel.name })" boundary=".notification-settings" :disabled="busy">
              <template #default="{ close }">
                <UiButton class="menu-item" @click="select('edit', channel, close)">
                  <UiIcon name="edit-line" /> {{ t('common.edit') }}
                </UiButton>
                <UiButton class="menu-item danger" @click="select('delete', channel, close)">
                  <UiIcon name="delete-bin-line" /> {{ t('common.remove') }}
                </UiButton>
              </template>
            </UiMoreMenu>
          </UiBox>
        </UiListItem>
      </UiList>
      <UiInline v-else-if="channels" class="channel-detail">{{ t('notifications.noChannels') }}</UiInline>
      <UiSpinner v-else-if="busy" />
      <UiBox v-else class="form-fields">
        <UiInline class="channel-detail">{{ t('notifications.channelsLoadFailed') }}</UiInline>
        <UiButton class="secondary-button" @click="load">{{ t('common.retry') }}</UiButton>
      </UiBox>
    </UiSection>
    <WebPushSettingsPanel />
    <NotificationPreferencesPanel />
    <NotificationChannelFormDialog
      v-if="formOpen"
      v-model="formOpen"
      :channel="selected"
      @saved="save"
    />
    <UiConfirmDialog
      v-model="confirmOpen"
      :title="t('notifications.deleteChannel')"
      :message="t('notifications.deleteConfirm', { name: selected?.name ?? '' })"
      :busy="busy"
      @confirm="remove"
    />
  </UiSection>
</template>

<style lang="less" scoped>
.notification-settings { display: grid; gap: 24px; }
.channel-heading, .channel-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.channel-heading h2 { margin: 0; }
.channel-heading > .secondary-button { margin-inline-start: auto; }
.channel-list { display: grid; gap: 8px; margin: 0; padding: 0; list-style: none; }
.channel-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
}
.channel-meta { display: grid; flex: 1 1 12rem; min-width: 0; gap: 4px; overflow-wrap: anywhere; }
.channel-name { font-weight: 650; }
.channel-kind {
  padding: 1px 7px;
  border-radius: var(--radius-full);
  color: var(--muted);
  background: var(--selection-bg);
  font-size: 0.75rem;
}
.channel-actions .ui-switch { width: auto; }
.channel-detail { color: var(--muted); font-size: 0.8125rem; }
.channel-error { color: var(--danger); }
</style>
