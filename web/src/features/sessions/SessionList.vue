<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'

import { t } from '../../shared/i18n'
import { formatRelativeTime, formatTime } from '../../shared/time'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiMoreMenu from '../../shared/ui/UiMoreMenu.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiSubheading, UiTime } from '../../shared/ui/elements'
import { sessionTitle } from './presentation'
import type { SessionAction } from './presentation'
import type { SessionSubtitleMode } from './sessionListView'
import type { SessionSummary } from './sessionModels'
import { useSessionStore } from './sessionStore'

const props = defineProps<{
  label: string
  entries: SessionSummary[]
  now: number
  selectedId?: string
  subtitle?: SessionSubtitleMode
  collapsible?: boolean
  collapsed?: boolean
  count?: number
  hideEmpty?: boolean
}>()
const emit = defineEmits<{ select: []; toggle: []; action: [action: SessionAction, entry: SessionSummary] }>()
const store = useSessionStore()
const subtitleMode = computed(() => props.subtitle ?? 'both')
const showProject = computed(() => subtitleMode.value === 'both' || subtitleMode.value === 'project')
const showTime = computed(() => subtitleMode.value === 'both' || subtitleMode.value === 'time')
const showSubtitle = computed(() => showProject.value || showTime.value)

function projectName(id: SessionSummary['projectId']) {
  return id ? store.projectNames.get(id) ?? t('common.unavailable') : t('projects.default')
}

function chooseAction(action: SessionAction, entry: SessionSummary, close: (restoreFocus?: boolean) => void) {
  close(true)
  emit('action', action, entry)
}
</script>

<template>
  <UiBox class="session-group">
    <UiButton
      v-if="label && collapsible"
      class="session-group-toggle"
      :aria-expanded="!collapsed"
      @click="emit('toggle')"
    >
      <UiIcon class="session-group-chevron" :name="collapsed ? 'arrow-right-s-line' : 'arrow-down-s-line'" />
      <UiInline class="session-group-label">{{ label }}</UiInline>
      <UiInline v-if="count !== undefined" class="session-group-count">{{ count }}</UiInline>
    </UiButton>
    <UiSubheading v-else-if="label">{{ label }}</UiSubheading>
    <UiList v-show="!collapsed" class="session-list">
      <UiListItem
        v-for="entry in entries"
        :key="entry.id"
        class="session-entry"
        :class="{ 'session-item--current': selectedId === entry.id }"
      >
        <RouterLink
          class="session-item"
          :to="{ name: 'session', params: { id: entry.id } }"
          :title="sessionTitle(entry) + ' · ' + formatTime(entry.updatedAt)"
          @click="emit('select')"
        >
          <UiSpinner v-show="entry.active" class="session-running" />
          <UiIcon v-show="!entry.active" name="chat-1-line" />
          <UiInline class="session-item-text">
            <UiInline class="session-name">{{ sessionTitle(entry) }}</UiInline>
            <UiInline v-if="showSubtitle" class="session-description">
              <UiInline
                v-if="showProject"
                class="session-project-name"
                :title="projectName(entry.projectId)"
              >
                {{ projectName(entry.projectId) }}
              </UiInline>
              <UiInline v-if="showProject && showTime" aria-hidden="true">·</UiInline>
              <UiTime
                v-if="showTime"
                class="session-updated"
                :datetime="entry.updatedAt"
              >
                {{ formatRelativeTime(entry.updatedAt, now) }}
              </UiTime>
            </UiInline>
          </UiInline>
          <UiIcon v-show="entry.pinned" name="pushpin-2-line" />
          <UiInline
            v-show="entry.unread"
            class="unread-dot"
            :title="t('sessions.unread')"
            :aria-label="t('sessions.unread')"
          />
        </RouterLink>
        <UiMoreMenu
          :label="t('sessions.actionsFor', { title: sessionTitle(entry) })"
          boundary=".session-group"
        >
          <template #default="{ close }">
            <UiButton class="menu-item" @click="chooseAction('pin', entry, close)">
              <UiIcon name="pushpin-2-line" /> {{ t(entry.pinned ? 'sessions.unpin' : 'sessions.pin') }}
            </UiButton>
            <UiButton class="menu-item" @click="chooseAction('rename', entry, close)">
              <UiIcon name="edit-line" /> {{ t('sessions.rename') }}
            </UiButton>
            <UiButton class="menu-item danger" :disabled="entry.active" @click="chooseAction('remove', entry, close)">
              <UiIcon name="delete-bin-line" /> {{ t('sessions.remove') }}
            </UiButton>
          </template>
        </UiMoreMenu>
      </UiListItem>
    </UiList>
    <UiInline v-show="!collapsed && !hideEmpty && !entries.length" class="empty-list">{{ t('sessions.none') }}</UiInline>
  </UiBox>
</template>
