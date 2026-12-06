<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, useId, useTemplateRef, watch } from 'vue'
import { useRouter } from 'vue-router'

import { usePageWake } from '../../shared/usePageWake'
import { HttpError } from '../../shared/http'
import { languageTag, t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { RetryBackoff } from '../../shared/retryBackoff'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSearchField from '../../shared/ui/UiSearchField.vue'
import { UiBox, UiButton, UiInline, UiNav } from '../../shared/ui/elements'
import SessionList from './SessionList.vue'
import SessionListViewMenu from './SessionListViewMenu.vue'
import SessionProjectPicker from './SessionProjectPicker.vue'
import type { SessionAction } from './presentation'
import { sessionApi } from './sessionApi'
import { activeSessionFilterCount, buildSessionGroups } from './sessionListView'
import type { SessionSummary } from './sessionModels'
import { useSessionStore } from './sessionStore'
import { sessionPollInterval } from './sessionListWorkerMessages'

const props = defineProps<{
  selectedId?: string
  sessions: SessionSummary[]
  now: number
}>()
const emit = defineEmits<{ select: []; newSession: []; action: [action: SessionAction, entry: SessionSummary] }>()
const store = useSessionStore()
const router = useRouter()
const query = defineModel<string>({ required: true })
const searchOpen = ref(false)
const searchId = useId()
const searchField = useTemplateRef('searchField')
let searchTrigger: EventTarget | null = null
const collapsedGroups = ref(new Set<string>())
const expandedGroups = ref(new Set<string>())
const markingRead = ref(false)
const hasActive = computed(() => store.recent.some((item) => item.active))
const filterCount = computed(() => activeSessionFilterCount(store.listView))
const groups = computed(() => buildSessionGroups(props.sessions, store.listView, {
  now: props.now,
  language: languageTag(),
  projectNames: store.projectNames,
  labels: {
    active: t('sessions.active'),
    needsAttention: t('sessions.needsAttention'),
    recent: t('sessions.recent'),
    defaultProject: t('projects.default'),
    unavailable: t('common.unavailable'),
  },
}))
const unreadSessions = computed(() => props.sessions.filter((item) => item.unread && !item.active && item.turnCount > 0))
const groupLimit = computed(() => store.listView.groupBy === 'none' ? 20 : 8)

function visibleGroupEntries(groupId: string, entries: SessionSummary[]) {
  if (query.value.trim() || expandedGroups.value.has(groupId)) return entries
  return entries.slice(0, groupLimit.value)
}

function toggleGroupCollapsed(groupId: string) {
  const next = new Set(collapsedGroups.value)
  if (next.has(groupId)) next.delete(groupId)
  else next.add(groupId)
  collapsedGroups.value = next
}

function toggleGroupExpanded(groupId: string) {
  const next = new Set(expandedGroups.value)
  if (next.has(groupId)) next.delete(groupId)
  else next.add(groupId)
  expandedGroups.value = next
}

async function markAllRead() {
  if (markingRead.value || !unreadSessions.value.length) return
  markingRead.value = true
  const controller = new AbortController()
  try {
    const targets = [...unreadSessions.value]
    await Promise.all(targets.map(async (entry) => {
      await sessionApi.markRead(entry.id, entry.turnCount, '', controller.signal)
      store.markRead(entry.id, entry.turnCount)
    }))
    notify.success(t('sessions.markedAllRead'))
  } catch {
    notify.error(t('sessions.markAllReadFailed'))
  } finally {
    markingRead.value = false
  }
}

let timer: ReturnType<typeof setTimeout> | undefined
let listing: AbortController | undefined
let hadError = false
const retry = new RetryBackoff()
const refreshPaused = ref(false)

async function openSearch(event: MouseEvent) {
  searchTrigger = event.currentTarget
  searchOpen.value = true
  await nextTick()
  searchField.value?.focus()
}

async function closeSearch() {
  searchOpen.value = false
  query.value = ''
  await nextTick()
  if (searchTrigger instanceof HTMLElement) searchTrigger.focus({ preventScroll: true })
}

async function refresh() {
  clearTimeout(timer)
  timer = undefined
  listing?.abort()
  if (document.hidden) return
  const request = listing = new AbortController()
  const { signal } = request
  let delay: number | undefined
  try {
    await store.refresh(signal)
    if (!signal.aborted) {
      hadError = false
      retry.reset()
      delay = hasActive.value ? sessionPollInterval : undefined
    }
  } catch (error) {
    if (signal.aborted) return
    if (error instanceof HttpError && error.status === 401) {
      await router.replace({ name: 'login' })
      return
    }
    if (!hadError) notify.error(t('sessions.loadFailed'))
    hadError = true
    delay = retry.next()
    refreshPaused.value = delay === undefined
  } finally {
    if (listing === request) listing = undefined
    if (!signal.aborted && !document.hidden && delay !== undefined) {
      timer = setTimeout(() => {
        timer = undefined
        void refresh()
      }, delay)
    }
  }
}

watch(hasActive, (isActive) => {
  if (!isActive) {
    clearTimeout(timer)
    timer = undefined
    return
  }
  if (!document.hidden && !listing && timer === undefined && !refreshPaused.value) {
    timer = setTimeout(() => {
      timer = undefined
      void refresh()
    }, sessionPollInterval)
  }
})

function restart() {
  retry.reset()
  refreshPaused.value = false
  void refresh()
}

function resumeOnFocus() {
  if (refreshPaused.value) restart()
}

function startNewSession() {
  if (!props.selectedId) return
  emit('newSession')
}

watch(() => store.selectedProject, restart)
usePageWake({ visibility: restart, focus: resumeOnFocus, online: restart })
onMounted(() => {
  restart()
})
onUnmounted(() => {
  listing?.abort()
  store.closePolling()
  clearTimeout(timer)
})
</script>

<template>
  <UiNav class="session-nav" :aria-label="t('sessions.heading')">
    <UiBox class="session-nav-tools">
      <UiBox class="session-nav-controls" :inert="searchOpen">
        <SessionProjectPicker compact />
        <UiBox class="session-nav-actions">
          <UiIconButton
            v-if="refreshPaused"
            icon="refresh-line"
            :label="t('sessions.refresh')"
            @click="restart"
          />
          <SessionListViewMenu
            :options="store.listView"
            :unread-count="unreadSessions.length"
            :marking-read="markingRead"
            @update="store.setListView($event)"
            @reset-filters="store.resetListViewFilters"
            @mark-all-read="markAllRead"
          />
          <UiIconButton
            icon="search-line"
            :label="t('sessions.search')"
            :aria-expanded="searchOpen"
            :aria-controls="searchId"
            @click="openSearch"
          />
        </UiBox>
      </UiBox>
      <UiBox
        :id="searchId"
        class="session-nav-search"
        :data-open="searchOpen"
        :inert="!searchOpen"
        @keydown.esc.stop.prevent="closeSearch"
      >
        <UiSearchField ref="searchField" v-model="query" :label="t('sessions.search')" />
        <UiIconButton
          class="session-nav-search-close"
          icon="close-line"
          :label="t('common.close')"
          @click="closeSearch"
        />
      </UiBox>
    </UiBox>

    <UiBox class="session-nav-header">
      <UiButton
        class="session-nav-new"
        :disabled="!selectedId"
        :aria-current="!selectedId ? 'page' : undefined"
        @click="startNewSession"
      >
        <UiIcon name="add-line" />
        <UiInline>{{ t('sessions.new') }}</UiInline>
      </UiButton>
    </UiBox>

    <UiBox v-if="filterCount > 0" class="session-filter-banner">
      <UiInline class="session-filter-summary">{{ t('sessions.activeFilters', { count: filterCount }) }}</UiInline>
      <UiButton class="ghost-button session-filter-clear" @click="store.resetListViewFilters">
        {{ t('sessions.resetFilters') }}
      </UiButton>
    </UiBox>

    <UiBox class="session-scroll session-nav-scroll">
      <template v-for="group in groups" :key="group.id">
        <SessionList
          :label="group.label"
          :entries="visibleGroupEntries(group.id, group.entries)"
          :now="now"
          :selected-id="selectedId"
          :subtitle="store.listView.subtitle"
          :collapsible="!!group.label"
          :collapsed="collapsedGroups.has(group.id)"
          :count="group.entries.length"
          hide-empty
          @toggle="toggleGroupCollapsed(group.id)"
          @select="emit('select')"
          @action="(action, entry) => emit('action', action, entry)"
        />
        <UiButton
          v-if="!collapsedGroups.has(group.id) && group.entries.length > groupLimit && !query.trim()"
          class="recent-toggle session-group-more"
          :aria-expanded="expandedGroups.has(group.id)"
          @click="toggleGroupExpanded(group.id)"
        >
          {{ expandedGroups.has(group.id) ? t('sessions.showFewer') : t('sessions.showAll', { count: group.entries.length }) }}
        </UiButton>
      </template>
      <UiBox v-if="!groups.length" class="session-empty">
        <UiInline class="empty-list">
          {{ t(query.trim() || filterCount > 0 ? 'sessions.noMatchingSessions' : 'sessions.none') }}
        </UiInline>
      </UiBox>
    </UiBox>
  </UiNav>
</template>
