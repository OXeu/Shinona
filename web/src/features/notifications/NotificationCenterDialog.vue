<script setup lang="ts">
import { RouterLink } from 'vue-router'

import { t } from '../../shared/i18n'
import { formatTime } from '../../shared/time'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiSubheading, UiTime } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { useNotificationStore } from './notificationStore'
import type { AppNotification } from './notificationsApi'
import { severityLabels } from './presentation'

const open = defineModel<boolean>({ required: true })
const store = useNotificationStore()
const { perform } = useAsyncAction('notifications.inboxActionFailed')

function markRead(entry: AppNotification) {
  return perform(() => store.markRead(entry))
}

function markAllRead() {
  return perform(store.markAllRead)
}

function remove(entry: AppNotification) {
  return perform(() => store.remove(entry))
}
</script>

<template>
  <UiDialog v-model="open" class="notification-center" :label="t('notifications.title')">
    <UiBox class="inbox-toolbar">
      <UiSubheading>{{ t('notifications.title') }}</UiSubheading>
      <UiIconButton icon="close-line" :label="t('common.close')" @click="open = false" />
    </UiBox>
    <UiBox class="inbox-toolbar">
      <UiBox class="inbox-filter" role="group" :aria-label="t('notifications.filter')">
        <UiButton
          class="ghost-button"
          :aria-pressed="!store.unreadOnly"
          :disabled="store.busy"
          @click="store.selectUnread(false)"
        >
          {{ t('notifications.all') }}
        </UiButton>
        <UiButton
          class="ghost-button"
          :aria-pressed="store.unreadOnly"
          :disabled="store.busy"
          @click="store.selectUnread(true)"
        >
          {{ t('notifications.unread') }}
        </UiButton>
      </UiBox>
      <UiButton class="secondary-button" :disabled="!store.unreadCount || store.busy" @click="markAllRead">
        {{ t('notifications.markAllRead') }}
      </UiButton>
    </UiBox>

    <UiBox v-if="store.loadFailed" class="inbox-toolbar inbox-state">
      <UiInline>{{ t('notifications.inboxLoadFailed') }}</UiInline>
      <UiButton class="secondary-button" :disabled="store.loading" @click="store.refresh">{{ t('common.retry') }}</UiButton>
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
            <UiInline class="inbox-badge" :data-severity="entry.severity">{{ t(severityLabels[entry.severity]) }}</UiInline>
            <UiInline v-if="!entry.readAt" class="inbox-badge">{{ t('notifications.unread') }}</UiInline>
            <UiInline v-if="entry.silenced" class="inbox-badge">{{ t('notifications.silenced') }}</UiInline>
            <UiTime class="inbox-time" :datetime="entry.createdAt">{{ formatTime(entry.createdAt) }}</UiTime>
          </UiBox>
          <UiInline class="inbox-title">{{ entry.title }}</UiInline>
          <UiBox v-if="entry.body" class="inbox-body">{{ entry.body }}</UiBox>
          <UiBox v-if="entry.sessionId || entry.pinAgentId" class="inbox-links">
            <RouterLink v-if="entry.sessionId" :to="{ name: 'session', params: { id: entry.sessionId } }" @click="open = false">
              {{ t('notifications.openSession') }}
            </RouterLink>
            <RouterLink v-if="entry.pinAgentId" :to="{ name: 'pin-agent', params: { id: entry.pinAgentId } }" @click="open = false">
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
            icon="delete-bin-line"
            :label="t('notifications.delete')"
            :disabled="store.busy"
            @click="remove(entry)"
          />
        </UiBox>
      </UiListItem>
    </UiList>
    <UiSpinner v-else-if="!store.loaded && store.loading" class="inbox-state" />
    <UiBox v-else-if="store.loaded" class="inbox-state">
      {{ t(store.unreadOnly ? 'notifications.noUnread' : 'notifications.empty') }}
    </UiBox>
  </UiDialog>
</template>

<style lang="less" scoped>
.ui-dialog.notification-center { width: min(42rem, calc(100% - 2rem)); }
.inbox-toolbar, .inbox-filter, .inbox-meta, .inbox-actions, .inbox-links {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.inbox-toolbar { justify-content: space-between; margin-block-end: 8px; }
.inbox-toolbar h2 { margin: 0; }
.inbox-filter button[aria-pressed='true'] { background: var(--selection-bg); color: var(--foreground); }
.inbox-state { display: block; margin-block: 12px 0; color: var(--muted); font-size: 0.875rem; }
.inbox-state.inbox-toolbar { display: flex; }
.inbox-list { display: grid; gap: 8px; margin: 12px 0 0; padding: 0; list-style: none; }
.inbox-entry {
  display: flex;
  align-items: start;
  gap: 6px;
  padding: 10px;
  border: 1px solid var(--border);
  border-inline-start: 3px solid var(--border);
  border-radius: var(--radius-md);
}
.inbox-entry[data-unread='true'] { border-inline-start-color: var(--accent); background: var(--surface); }
.inbox-details { display: grid; flex: 1; min-width: 0; gap: 4px; overflow-wrap: anywhere; }
.inbox-title { font-weight: 650; }
.inbox-body { margin: 0; color: var(--foreground-soft); white-space: pre-wrap; }
.inbox-time, .inbox-links { color: var(--muted); font-size: 0.8125rem; }
.inbox-links { gap: 12px; }
.inbox-badge {
  padding: 1px 7px;
  border-radius: var(--radius-full);
  color: var(--muted);
  background: var(--selection-bg);
  font-size: 0.75rem;
}
.inbox-badge[data-severity='info'] { color: var(--link); }
.inbox-badge[data-severity='warn'] { color: var(--warning); }
.inbox-badge[data-severity='urgent'] { color: var(--danger); }
.inbox-actions { flex: none; }
</style>
