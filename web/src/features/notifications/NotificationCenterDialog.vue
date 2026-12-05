<script setup lang="ts">
import { RouterLink } from 'vue-router'

import { t } from '../../shared/i18n'
import { formatTime } from '../../shared/time'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiTime } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { useNotificationStore } from './notificationStore'
import type { AppNotification } from './notificationsApi'
import { severityLabels } from './presentation'

const open = defineModel<boolean>({ required: true })
const store = useNotificationStore()
const { perform } = useAsyncAction('notifications.inboxActionFailed')
const severityTones = { info: 'info', warn: 'warning', urgent: 'danger' } as const

function markRead(entry: AppNotification) {
  return perform(() => store.markRead(entry))
}

function markAllRead() {
  return perform(store.markAllRead)
}

function remove(entry: AppNotification) {
  return perform(() => store.remove(entry))
}

function openDestination(entry: AppNotification) {
  if (!entry.readAt) void markRead(entry)
  open.value = false
}
</script>

<template>
  <UiSideDrawer v-model="open" :title="t('notifications.title')">
    <template #header>
      <UiIconButton
        icon="refresh-line"
        :label="t('common.refresh')"
        :disabled="store.loading || store.busy"
        @click="store.refresh"
      />
    </template>
    <UiBox class="inbox-content">
      <UiBox class="inbox-toolbar">
        <UiBox class="segmented-control" role="group" :aria-label="t('notifications.filter')">
          <UiButton
            class="segmented-option"
            :aria-pressed="!store.unreadOnly"
            :disabled="store.busy"
            @click="store.selectUnread(false)"
          >
            {{ t('notifications.all') }}
          </UiButton>
          <UiButton
            class="segmented-option"
            :aria-pressed="store.unreadOnly"
            :disabled="store.busy"
            @click="store.selectUnread(true)"
          >
            {{ t('notifications.unread') }}
          </UiButton>
        </UiBox>
        <UiButton class="outline-button compact-button" :disabled="!store.unreadCount || store.busy" @click="markAllRead">
          {{ t('notifications.markAllRead') }}
        </UiButton>
      </UiBox>

      <UiBox class="inbox-scroll">
        <UiBox v-if="store.loadFailed" class="inbox-toolbar inbox-state">
          <UiInline>{{ t('notifications.inboxLoadFailed') }}</UiInline>
          <UiButton class="outline-button compact-button" :disabled="store.loading" @click="store.refresh">
            {{ t('common.retry') }}
          </UiButton>
        </UiBox>
        <UiList v-if="store.entries.length" class="inbox-list">
          <UiListItem
            v-for="entry in store.entries"
            :key="entry.id"
            class="inbox-entry"
            :data-unread="!entry.readAt"
          >
            <UiBox class="inbox-details">
              <UiBox class="inbox-meta">
                <UiInline class="ui-badge" :data-tone="severityTones[entry.severity]">{{ t(severityLabels[entry.severity]) }}</UiInline>
                <UiInline v-if="!entry.readAt" class="ui-badge" data-tone="accent">{{ t('notifications.unread') }}</UiInline>
                <UiInline v-if="entry.silenced" class="ui-badge" data-tone="muted">{{ t('notifications.silenced') }}</UiInline>
                <UiTime class="inbox-time" :datetime="entry.createdAt">{{ formatTime(entry.createdAt) }}</UiTime>
              </UiBox>
              <UiInline class="inbox-title">{{ entry.title }}</UiInline>
              <UiBox v-if="entry.body" class="inbox-body">{{ entry.body }}</UiBox>
              <UiBox v-if="entry.sessionId || entry.pinAgentId" class="inbox-links">
                <RouterLink
                  v-if="entry.sessionId"
                  class="outline-button compact-button"
                  :to="{ name: 'session', params: { id: entry.sessionId } }"
                  @click="openDestination(entry)"
                >
                  {{ t('notifications.openSession') }}
                </RouterLink>
                <RouterLink
                  v-if="entry.pinAgentId"
                  class="outline-button compact-button"
                  :to="{ name: 'pin-agent', params: { id: entry.pinAgentId } }"
                  @click="openDestination(entry)"
                >
                  {{ t('notifications.openPinAgent') }}
                </RouterLink>
              </UiBox>
            </UiBox>
            <UiBox class="inbox-actions">
              <UiIconButton
                v-if="!entry.readAt"
                icon="check-line"
                :label="t('notifications.markRead')"
                :disabled="store.busy"
                @click="markRead(entry)"
              />
              <UiIconButton
                class="inbox-delete"
                icon="delete-bin-line"
                :label="t('notifications.delete')"
                :disabled="store.busy"
                @click="remove(entry)"
              />
            </UiBox>
          </UiListItem>
        </UiList>
        <UiBox v-else-if="!store.loaded && store.loading" class="inbox-loading">
          <UiSpinner />
        </UiBox>
        <UiBox v-else-if="store.loaded && !store.loadFailed" class="inbox-empty inbox-state">
          <UiIcon name="notification-3-line" />
          <UiInline>{{ t(store.unreadOnly ? 'notifications.noUnread' : 'notifications.empty') }}</UiInline>
        </UiBox>
      </UiBox>
    </UiBox>
    <template #footer>
      <UiBox class="drawer-footer-actions">
        <UiButton class="outline-button" @click="open = false">{{ t('common.close') }}</UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
</template>

<style lang="less" scoped>
.inbox-content { display: grid; gap: 12px; padding-block: 4px 12px; }
.inbox-toolbar, .inbox-meta, .inbox-actions, .inbox-links {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.inbox-toolbar { justify-content: space-between; }
.segmented-option[aria-pressed='false']:hover:not(:disabled) { background: var(--selection-bg); }
.inbox-scroll { overscroll-behavior: contain; }
.inbox-state { color: var(--muted); font-size: 0.875rem; }
.inbox-loading { display: flex; justify-content: center; padding: 28px 12px; }
.inbox-empty {
  display: grid;
  justify-items: center;
  gap: 8px;
  padding: 28px 16px;
  border: 1px dashed var(--border-hover);
  border-radius: var(--radius-lg);
  background: var(--surface);
  text-align: center;
}
.inbox-empty .ui-icon { color: var(--muted-icon); font-size: 1.35rem; }
.inbox-list { display: grid; gap: 10px; margin: 0; padding: 0; list-style: none; }
.inbox-entry {
  display: flex;
  align-items: start;
  gap: 8px;
  padding: 12px 14px;
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--surface);
  transition: border-color var(--duration-fast);
}
.inbox-entry:is(:hover, :focus-within) { border-color: var(--border-hover); }
.inbox-entry[data-unread='true'] {
  border-color: color-mix(in srgb, var(--accent) 34%, var(--border));
  background: color-mix(in srgb, var(--accent) 5%, var(--surface));
}
.inbox-details { display: grid; flex: 1; min-width: 0; gap: 5px; overflow-wrap: anywhere; }
.inbox-title { font-size: 0.875rem; font-weight: 650; line-height: 1.35; }
.inbox-body { margin: 0; color: var(--foreground-soft); font-size: 0.8125rem; line-height: 1.45; white-space: pre-wrap; }
.inbox-time { color: var(--muted); font-size: 0.78rem; }
.inbox-links { margin-block-start: 4px; }
.inbox-links .outline-button {
  height: auto;
  border: 1px solid var(--border);
  border-radius: var(--radius-full);
}
.inbox-links .outline-button:hover {
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 8%, var(--surface));
}
.inbox-actions { flex: none; flex-wrap: nowrap; }
.inbox-delete:is(:hover, :focus-visible):not(:disabled) { color: var(--danger); }
</style>
