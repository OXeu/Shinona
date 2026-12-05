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
    <UiSection class="settings-card" :aria-label="t('notifications.channels')">
      <UiBox class="settings-card-header">
        <UiSubheading>{{ t('notifications.channels') }}</UiSubheading>
        <UiButton class="outline-button" :disabled="busy || !channels" @click="select('edit')">
          <UiIcon name="add-line" /> {{ t('notifications.addChannel') }}
        </UiButton>
      </UiBox>
      <UiList v-if="channels?.length" class="channel-list">
        <UiListItem v-for="channel in channels" :key="channel.id" class="channel-row">
          <UiBox class="channel-header">
            <UiBox class="channel-heading">
              <UiInline class="channel-name">{{ channel.name }}</UiInline>
              <UiInline class="ui-badge" data-tone="info">{{ t(channelKindLabels[channel.kind]) }}</UiInline>
            </UiBox>
            <UiBox class="channel-actions">
              <UiSwitch
                bare
                :model-value="channel.enabled"
                :label="t('notifications.enabledFor', { name: channel.name })"
                :disabled="busy"
                @update:model-value="toggle(channel, $event)"
              />
              <UiButton class="outline-button compact-button" :disabled="busy" @click="testChannel(channel)">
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
          </UiBox>
          <UiBox class="channel-meta">
            <UiInline class="channel-detail">
              {{ channel.lastSentAt
                ? t('notifications.lastSent', { time: formatTime(channel.lastSentAt) })
                : t('notifications.neverSent') }}
            </UiInline>
            <UiInline v-if="channel.lastError" class="channel-detail channel-error">
              {{ t('notifications.lastError', { error: channel.lastError }) }}
            </UiInline>
          </UiBox>
        </UiListItem>
      </UiList>
      <UiBox v-else-if="channels" class="channel-empty">
        <UiIcon name="notification-3-line" />
        <UiInline>{{ t('notifications.noChannels') }}</UiInline>
      </UiBox>
      <UiBox v-else-if="busy" class="channel-loading">
        <UiSpinner />
      </UiBox>
      <UiBox v-else class="channel-state">
        <UiInline class="channel-detail">{{ t('notifications.channelsLoadFailed') }}</UiInline>
        <UiButton class="outline-button compact-button" @click="load">{{ t('common.retry') }}</UiButton>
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
.notification-settings { display: grid; gap: 16px; }
.channel-list { display: grid; gap: 10px; margin: 0; padding: 0; list-style: none; }
.channel-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
  padding: 12px 14px;
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--surface-2);
  transition: border-color var(--duration-fast);
}
.channel-row:is(:hover, :focus-within) { border-color: var(--border-hover); }
.channel-header {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
  min-width: 0;
}
.channel-heading {
  display: flex;
  flex: 1 1 11rem;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 8px;
  min-width: 0;
}
.channel-actions {
  display: inline-flex;
  flex: none;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  margin-inline-start: auto;
}
.channel-meta { display: grid; min-width: 0; gap: 4px; overflow-wrap: anywhere; }
.channel-name { font-size: 0.875rem; font-weight: 650; line-height: 1.35; overflow-wrap: anywhere; }
.channel-detail { color: var(--muted); font-size: 0.8125rem; line-height: 1.45; }
.channel-error { color: var(--danger); }
.channel-empty {
  display: grid;
  justify-items: center;
  gap: 8px;
  padding: 24px 16px;
  border: 1px dashed var(--border-hover);
  border-radius: var(--radius-lg);
  color: var(--muted);
  font-size: 0.875rem;
  text-align: center;
}
.channel-empty > .ui-icon { color: var(--muted-icon); font-size: 1.35rem; }
.channel-loading { display: flex; justify-content: center; padding: 24px 12px; }
.channel-state { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; }
</style>
