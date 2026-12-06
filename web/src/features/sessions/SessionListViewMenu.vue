<script setup lang="ts">
import { computed } from 'vue'

import { t } from '../../shared/i18n'
import type { MessageKey } from '../../shared/i18n'
import UiDisclosure from '../../shared/ui/UiDisclosure.vue'
import UiDropdown from '../../shared/ui/UiDropdown.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import { UiBox, UiButton, UiInline } from '../../shared/ui/elements'
import { activeSessionFilterCount } from './sessionListView'
import type {
  SessionActivityWindow, SessionGroupBy, SessionListViewOptions, SessionSortBy, SessionSubtitleMode,
} from './sessionListView'

const props = defineProps<{
  options: SessionListViewOptions
  unreadCount: number
  markingRead?: boolean
}>()
const emit = defineEmits<{
  update: [patch: Partial<SessionListViewOptions>]
  resetFilters: []
  markAllRead: []
}>()

const filterCount = computed(() => activeSessionFilterCount(props.options))

const groupChoices: readonly { value: SessionGroupBy; label: MessageKey }[] = [
  { value: 'status', label: 'sessions.groupStatus' },
  { value: 'project', label: 'sessions.groupProject' },
  { value: 'none', label: 'sessions.groupNone' },
]

const sortChoices: readonly { value: SessionSortBy; label: MessageKey }[] = [
  { value: 'updated', label: 'sessions.sortUpdated' },
  { value: 'title', label: 'sessions.sortTitle' },
  { value: 'turns', label: 'sessions.sortTurns' },
]

const activityChoices: readonly { value: SessionActivityWindow; label: MessageKey }[] = [
  { value: 'all', label: 'sessions.activityAll' },
  { value: '24h', label: 'sessions.activity24h' },
  { value: '7d', label: 'sessions.activity7d' },
  { value: '30d', label: 'sessions.activity30d' },
]

const subtitleChoices: readonly { value: SessionSubtitleMode; label: MessageKey }[] = [
  { value: 'both', label: 'sessions.subtitleBoth' },
  { value: 'project', label: 'sessions.subtitleProject' },
  { value: 'time', label: 'sessions.subtitleTime' },
  { value: 'none', label: 'sessions.subtitleNone' },
]

function markAll(close: () => void) {
  close()
  emit('markAllRead')
}
</script>

<template>
  <UiDropdown
    class="view-options-dropdown"
    :label="t('sessions.viewOptions')"
    align="end"
    scroll
    floating
  >
    <template #trigger>
      <UiBox class="icon-button view-options-trigger" :data-filtered="filterCount > 0 || undefined">
        <UiIcon name="equalizer-line" />
        <UiInline v-if="filterCount > 0" class="view-options-dot" aria-hidden="true" />
      </UiBox>
    </template>
    <template #default="{ close }">
      <UiBox class="view-menu">
        <UiBox class="view-section">
          <UiInline class="view-label">{{ t('sessions.groupBy') }}</UiInline>
          <UiBox class="view-pills" role="group" :aria-label="t('sessions.groupBy')">
            <UiButton
              v-for="choice in groupChoices"
              :key="choice.value"
              class="view-pill"
              :aria-pressed="options.groupBy === choice.value"
              @click="emit('update', { groupBy: choice.value })"
            >
              {{ t(choice.label) }}
            </UiButton>
          </UiBox>
        </UiBox>

        <UiBox class="view-section">
          <UiInline class="view-label">{{ t('sessions.sortBy') }}</UiInline>
          <UiBox class="view-pills" role="group" :aria-label="t('sessions.sortBy')">
            <UiButton
              v-for="choice in sortChoices"
              :key="choice.value"
              class="view-pill"
              :aria-pressed="options.sortBy === choice.value"
              @click="emit('update', { sortBy: choice.value })"
            >
              {{ t(choice.label) }}
            </UiButton>
          </UiBox>
        </UiBox>

        <UiBox class="view-section">
          <UiInline class="view-label">{{ t('sessions.subtitle') }}</UiInline>
          <UiBox class="view-pills view-pills--wrap" role="group" :aria-label="t('sessions.subtitle')">
            <UiButton
              v-for="choice in subtitleChoices"
              :key="choice.value"
              class="view-pill"
              :aria-pressed="options.subtitle === choice.value"
              @click="emit('update', { subtitle: choice.value })"
            >
              {{ t(choice.label) }}
            </UiButton>
          </UiBox>
        </UiBox>

        <UiDisclosure class="view-disclosure" :open="filterCount > 0">
          <template #summary>
            <UiBox class="view-disclosure-summary">
              <UiInline>{{ t('sessions.filters') }}</UiInline>
              <UiInline v-if="filterCount > 0" class="ui-badge view-filter-count" data-tone="accent">
                {{ filterCount }}
              </UiInline>
              <UiIcon class="view-disclosure-chevron" name="arrow-down-s-line" />
            </UiBox>
          </template>
          <UiBox class="view-filters-body">
            <UiBox class="view-section">
              <UiInline class="view-label">{{ t('sessions.lastActivity') }}</UiInline>
              <UiBox class="view-pills view-pills--wrap" role="group" :aria-label="t('sessions.lastActivity')">
                <UiButton
                  v-for="choice in activityChoices"
                  :key="choice.value"
                  class="view-pill"
                  :aria-pressed="options.activityWindow === choice.value"
                  @click="emit('update', { activityWindow: choice.value })"
                >
                  {{ t(choice.label) }}
                </UiButton>
              </UiBox>
            </UiBox>
            <UiSwitch
              compact
              :model-value="options.unreadOnly"
              :label="t('sessions.unreadOnly')"
              @update:model-value="emit('update', { unreadOnly: $event })"
            />
            <UiSwitch
              compact
              :model-value="options.pinnedOnly"
              :label="t('sessions.pinnedOnly')"
              @update:model-value="emit('update', { pinnedOnly: $event })"
            />
            <UiSwitch
              compact
              :model-value="options.hideEmpty"
              :label="t('sessions.hideEmpty')"
              @update:model-value="emit('update', { hideEmpty: $event })"
            />
          </UiBox>
        </UiDisclosure>

        <UiSwitch
          compact
          :model-value="options.pinnedFirst"
          :label="t('sessions.pinnedFirst')"
          @update:model-value="emit('update', { pinnedFirst: $event })"
        />

        <UiBox class="view-actions">
          <UiButton
            v-if="filterCount > 0"
            class="menu-item view-action-item"
            @click="emit('resetFilters')"
          >
            {{ t('sessions.resetFilters') }}
          </UiButton>
          <UiButton
            class="menu-item view-action-item"
            :disabled="!unreadCount || markingRead"
            @click="markAll(close)"
          >
            {{ t('sessions.markAllRead') }}
          </UiButton>
        </UiBox>
      </UiBox>
    </template>
  </UiDropdown>
</template>

<style lang="less" scoped>
.view-options-trigger {
  position: relative;
}

.view-options-trigger[data-filtered='true'] {
  color: var(--foreground);
}

.view-options-dot {
  position: absolute;
  inset-block-start: 5px;
  inset-inline-end: 5px;
  width: 6px;
  height: 6px;
  border-radius: var(--radius-full);
  background: var(--primary);
}

.view-menu {
  display: grid;
  gap: 10px;
  width: min(17rem, calc(100vw - 2rem));
  padding: 8px;
}

.view-section {
  display: grid;
  gap: 5px;
}

.view-label {
  padding-inline: 2px;
  color: var(--muted);
  font-size: 0.72rem;
  font-weight: 600;
}

.view-pills {
  display: flex;
  gap: 4px;
  padding: 3px;
  border-radius: var(--radius-md);
  background: var(--surface-2);
}

.view-pills--wrap {
  flex-wrap: wrap;
}

.view-pill {
  flex: 1 1 auto;
  min-height: 26px;
  padding: 3px 8px;
  border-radius: var(--radius-sm);
  color: var(--foreground-soft);
  background: transparent;
  font-size: 0.75rem;
  font-weight: 500;
  white-space: nowrap;
}

.view-pill:hover:not(:disabled) {
  color: var(--foreground);
  background: var(--surface-hover);
}

.view-pill[aria-pressed='true'] {
  color: var(--foreground);
  background: var(--surface);
  font-weight: 600;
  box-shadow: 0 1px 2px rgb(0 0 0 / 0.06);
}

.view-disclosure-summary {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 32px;
  padding: 4px 8px;
  border-radius: var(--radius-sm);
  color: var(--foreground);
  font-size: 0.8125rem;
  font-weight: 550;
}

.view-disclosure-summary:hover {
  background: var(--surface-2);
}

.view-disclosure-chevron {
  margin-inline-start: auto;
  color: var(--muted);
  transition: rotate var(--duration-fast) ease;
}

.view-disclosure[open] .view-disclosure-chevron {
  rotate: 180deg;
}

.view-filter-count {
  min-height: 18px;
  padding: 0 6px;
  font-size: 0.68rem;
}

.view-filters-body {
  display: grid;
  gap: 4px;
  margin-block-start: 6px;
  padding: 6px;
  border-radius: var(--radius-md);
  background: var(--surface-2);
}

.view-filters-body .view-pills {
  background: var(--surface);
}

.view-filters-body .view-pill[aria-pressed='true'] {
  background: var(--selection-bg);
  box-shadow: none;
}

.view-filters-body :deep(.ui-switch:hover:not(:disabled)) {
  background: var(--selection-bg);
}

.view-actions {
  display: grid;
  gap: 2px;
}

.view-action-item {
  min-height: 30px;
  padding: 5px 8px;
  font-size: 0.8125rem;
}

.view-action-item:disabled {
  color: var(--muted);
}

@media (prefers-reduced-motion: reduce) {
  .view-disclosure-chevron { transition: none; }
}
</style>
