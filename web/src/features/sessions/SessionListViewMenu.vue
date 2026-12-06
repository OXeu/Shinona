<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiDropdown from '../../shared/ui/UiDropdown.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import { UiBox, UiButton, UiInline, UiSubheading } from '../../shared/ui/elements'
import breakpoints from '../../shared/ui/styles/breakpoints.module.less'
import { useMediaQuery } from '../../shared/ui/useMediaQuery'
import ComposerOptionList from './ComposerOptionList.vue'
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

type ChoiceKey = 'groupBy' | 'sortBy' | 'subtitle'
type PanelKey = ChoiceKey | 'filters'

interface ChoiceCategory {
  label: string
  selected: string
  options: { value: string; label: string }[]
}

const groupId = useId()
const mobile = useMediaQuery(breakpoints.composer)
const desktopOpen = ref(false)
const sheetOpen = ref(false)
const active = ref<PanelKey | null>(null)
const triggerEls: Partial<Record<PanelKey, HTMLElement>> = {}
const panelEls: Partial<Record<PanelKey, HTMLElement>> = {}
const filterCount = computed(() => activeSessionFilterCount(props.options))

function setTriggerEl(key: PanelKey, element: HTMLElement | null) {
  if (element) triggerEls[key] = element
  else delete triggerEls[key]
}

function setPanelEl(key: PanelKey, element: HTMLElement | null) {
  if (element) panelEls[key] = element
  else delete panelEls[key]
}

const choiceCategories = computed<Record<ChoiceKey, ChoiceCategory>>(() => ({
  groupBy: {
    label: t('sessions.groupBy'),
    selected: props.options.groupBy,
    options: [
      { value: 'status', label: t('sessions.groupStatus') },
      { value: 'project', label: t('sessions.groupProject') },
      { value: 'none', label: t('sessions.groupNone') },
    ],
  },
  sortBy: {
    label: t('sessions.sortBy'),
    selected: props.options.sortBy,
    options: [
      { value: 'updated', label: t('sessions.sortUpdated') },
      { value: 'title', label: t('sessions.sortTitle') },
      { value: 'turns', label: t('sessions.sortTurns') },
    ],
  },
  subtitle: {
    label: t('sessions.subtitle'),
    selected: props.options.subtitle,
    options: [
      { value: 'both', label: t('sessions.subtitleBoth') },
      { value: 'project', label: t('sessions.subtitleProject') },
      { value: 'time', label: t('sessions.subtitleTime') },
      { value: 'none', label: t('sessions.subtitleNone') },
    ],
  },
}))

const activityOptions = computed(() => [
  { value: 'all', label: t('sessions.activityAll') },
  { value: '24h', label: t('sessions.activity24h') },
  { value: '7d', label: t('sessions.activity7d') },
  { value: '30d', label: t('sessions.activity30d') },
])

function currentLabel(category: ChoiceCategory) {
  return category.options.find(({ value }) => value === category.selected)?.label ?? ''
}

function chooseCategory(key: ChoiceKey, value: string) {
  if (key === 'groupBy') emit('update', { groupBy: value as SessionGroupBy })
  else if (key === 'sortBy') emit('update', { sortBy: value as SessionSortBy })
  else emit('update', { subtitle: value as SessionSubtitleMode })
}

function chooseActivity(value: string) {
  emit('update', { activityWindow: value as SessionActivityWindow })
}

function onOpenChange(open: boolean) {
  desktopOpen.value = open
  if (!open) active.value = null
}

async function focusSubmenu(panel: PanelKey) {
  active.value = panel
  await nextTick()
  const container = panelEls[panel]
  const firstControl = container?.querySelector<HTMLButtonElement>('button[aria-pressed="true"]')
    ?? container?.querySelector<HTMLButtonElement>('button')
  firstControl?.focus()
}

function returnToCategory(panel: PanelKey) {
  triggerEls[panel]?.focus()
}

function markAll(close?: () => void) {
  close?.()
  sheetOpen.value = false
  emit('markAllRead')
}

watch(mobile, (narrow) => {
  if (!narrow) sheetOpen.value = false
})
</script>

<template>
  <UiBox class="view-options">
    <UiDropdown
      v-show="!mobile"
      class="view-options-dropdown"
      :disabled="mobile"
      :label="t('sessions.viewOptions')"
      boundary=".workspace-shell"
      align="start"
      floating
      bare
      @open-change="onOpenChange"
    >
      <template #trigger>
        <UiBox
          class="icon-button view-options-trigger"
          :data-open="desktopOpen || undefined"
          :data-filtered="filterCount > 0 || undefined"
        >
          <UiIcon name="equalizer-line" />
          <UiInline v-if="filterCount > 0" class="view-options-dot" aria-hidden="true" />
        </UiBox>
      </template>
      <template #default="{ close }">
        <UiBox class="view-options-menu" role="group" :aria-label="t('sessions.viewOptions')">
          <UiBox class="view-menu-main">
            <UiButton
              v-for="(category, key) in choiceCategories"
              :key="key"
              :element-ref="(el) => setTriggerEl(key, el)"
              class="view-category"
              :aria-controls="`${groupId}-${key}`"
              :aria-expanded="active === key"
              @pointerenter="active = key"
              @focus="active = key"
              @click="focusSubmenu(key)"
              @keydown.right.prevent="focusSubmenu(key)"
            >
              <UiInline class="view-category-label">{{ category.label }}</UiInline>
              <UiInline class="view-category-value">{{ currentLabel(category) }}</UiInline>
              <UiIcon name="arrow-right-s-line" />
            </UiButton>

            <UiButton
              :element-ref="(el) => setTriggerEl('filters', el)"
              class="view-category"
              :aria-controls="`${groupId}-filters`"
              :aria-expanded="active === 'filters'"
              @pointerenter="active = 'filters'"
              @focus="active = 'filters'"
              @click="focusSubmenu('filters')"
              @keydown.right.prevent="focusSubmenu('filters')"
            >
              <UiInline class="view-category-label">{{ t('sessions.filters') }}</UiInline>
              <UiInline v-if="filterCount > 0" class="ui-badge view-filter-count" data-tone="accent">
                {{ filterCount }}
              </UiInline>
              <UiIcon name="arrow-right-s-line" />
            </UiButton>

            <UiSwitch
              compact
              class="view-switch"
              :model-value="options.pinnedFirst"
              :label="t('sessions.pinnedFirst')"
              @pointerenter="active = null"
              @update:model-value="emit('update', { pinnedFirst: $event })"
            />

            <UiBox class="view-actions" @pointerenter="active = null">
              <UiButton
                v-if="filterCount > 0"
                class="view-action"
                @click="emit('resetFilters')"
              >
                <UiInline>{{ t('sessions.resetFilters') }}</UiInline>
                <UiIcon name="arrow-go-back-line" />
              </UiButton>
              <UiButton
                class="view-action"
                :disabled="!unreadCount || markingRead"
                @click="markAll(close)"
              >
                <UiInline>{{ t('sessions.markAllRead') }}</UiInline>
              </UiButton>
            </UiBox>
          </UiBox>

          <UiBox
            v-for="(category, key) in choiceCategories"
            v-show="active === key"
            :id="`${groupId}-${key}`"
            :key="key"
            :element-ref="(el) => setPanelEl(key, el)"
            class="view-submenu"
            @keydown.left.prevent="returnToCategory(key)"
          >
            <ComposerOptionList
              :label="category.label"
              :options="category.options"
              :selected="category.selected"
              @select="chooseCategory(key, $event)"
            />
          </UiBox>

          <UiBox
            v-show="active === 'filters'"
            :id="`${groupId}-filters`"
            :element-ref="(el) => setPanelEl('filters', el)"
            class="view-submenu view-submenu--filters"
            @keydown.left.prevent="returnToCategory('filters')"
          >
            <ComposerOptionList
              :label="t('sessions.lastActivity')"
              :options="activityOptions"
              :selected="options.activityWindow"
              show-label
              @select="chooseActivity"
            />
            <UiBox class="view-filter-switches">
              <UiSwitch
                compact
                class="view-switch"
                :model-value="options.unreadOnly"
                :label="t('sessions.unreadOnly')"
                @update:model-value="emit('update', { unreadOnly: $event })"
              />
              <UiSwitch
                compact
                class="view-switch"
                :model-value="options.pinnedOnly"
                :label="t('sessions.pinnedOnly')"
                @update:model-value="emit('update', { pinnedOnly: $event })"
              />
              <UiSwitch
                compact
                class="view-switch"
                :model-value="options.hideEmpty"
                :label="t('sessions.hideEmpty')"
                @update:model-value="emit('update', { hideEmpty: $event })"
              />
            </UiBox>
          </UiBox>
        </UiBox>
      </template>
    </UiDropdown>

    <UiButton
      v-show="mobile"
      class="icon-button view-options-trigger"
      :aria-label="t('sessions.viewOptions')"
      :title="t('sessions.viewOptions')"
      aria-haspopup="dialog"
      :aria-expanded="sheetOpen"
      :data-open="sheetOpen || undefined"
      :data-filtered="filterCount > 0 || undefined"
      @click="sheetOpen = true"
    >
      <UiIcon name="equalizer-line" />
      <UiInline v-if="filterCount > 0" class="view-options-dot" aria-hidden="true" />
    </UiButton>

    <UiDialog v-model="sheetOpen" :label="t('sessions.viewOptions')" class="view-sheet">
      <UiBox class="view-sheet-header">
        <UiSubheading>{{ t('sessions.viewOptions') }}</UiSubheading>
        <UiIconButton icon="close-line" :label="t('common.close')" @click="sheetOpen = false" />
      </UiBox>
      <UiBox class="view-sheet-grid">
        <ComposerOptionList
          v-for="(category, key) in choiceCategories"
          :key="key"
          :label="category.label"
          :options="category.options"
          :selected="category.selected"
          show-label
          @select="chooseCategory(key, $event)"
        />
        <ComposerOptionList
          :label="t('sessions.lastActivity')"
          :options="activityOptions"
          :selected="options.activityWindow"
          show-label
          @select="chooseActivity"
        />
      </UiBox>
      <UiBox class="view-sheet-switches">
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
        <UiSwitch
          compact
          :model-value="options.pinnedFirst"
          :label="t('sessions.pinnedFirst')"
          @update:model-value="emit('update', { pinnedFirst: $event })"
        />
      </UiBox>
      <UiBox class="view-sheet-actions">
        <UiButton v-if="filterCount > 0" class="view-action" @click="emit('resetFilters')">
          <UiInline>{{ t('sessions.resetFilters') }}</UiInline>
          <UiIcon name="arrow-go-back-line" />
        </UiButton>
        <UiButton class="view-action" :disabled="!unreadCount || markingRead" @click="markAll()">
          <UiInline>{{ t('sessions.markAllRead') }}</UiInline>
        </UiButton>
      </UiBox>
    </UiDialog>
  </UiBox>
</template>

<style lang="less" scoped>
.view-options {
  display: inline-flex;
  flex-shrink: 0;
}

.view-options-trigger {
  position: relative;
}

.view-options-trigger[data-open='true'],
.view-options-trigger[data-filtered='true'] {
  color: var(--foreground);
}

.view-options-trigger[data-open='true'] {
  background: var(--selection-bg);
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

.view-options-menu {
  --menu-width: min(49%, 13.5rem);
  position: relative;
  width: min(27.5rem, calc(var(--dropdown-available-width, 100vw) - 16px));
}

.view-menu-main,
.view-submenu {
  border-radius: var(--radius-lg);
  background: var(--elevated);
  box-shadow: var(--shadow-md);
  pointer-events: auto;
}

.view-menu-main {
  display: grid;
  gap: 2px;
  width: var(--menu-width);
  padding: 5px;
}

.view-category {
  display: flex;
  align-items: center;
  gap: 4px;
  min-height: 36px;
  min-width: 0;
  padding: 5px 7px;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--foreground);
  font-size: 0.75rem;
  font-weight: 500;
  text-align: start;
}

.view-category:hover {
  background: var(--sidebar-bg);
}

.view-category[aria-expanded='true'] {
  background: var(--selection-bg);
}

.view-category-label,
.view-category-value {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.view-category-label {
  flex: 1;
}

.view-category-value {
  max-width: 48%;
  color: var(--muted);
}

.view-category .ui-icon {
  color: var(--muted);
  font-size: 0.875rem;
}

.view-filter-count {
  min-height: 18px;
  padding: 0 6px;
  font-size: 0.6875rem;
}

.view-submenu {
  position: absolute;
  inset-block-start: 0;
  inset-inline: calc(var(--menu-width) + 6px) 0;
  max-height: min(24rem, calc(100dvh - 5rem));
  padding: 7px;
  overflow: auto;
  scrollbar-width: thin;
}

.view-submenu--filters {
  display: grid;
  gap: 8px;
}

.view-filter-switches {
  display: grid;
  gap: 2px;
  margin-top: 2px;
}

.view-options-menu :deep(.view-switch) {
  min-height: 36px;
  padding: 5px 7px;
  border-radius: var(--radius-sm);
  font-size: 0.75rem;
  font-weight: 500;
}

.view-actions {
  display: grid;
  gap: 2px;
  margin-top: 4px;
}

.view-action {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  min-height: 34px;
  padding: 5px 7px;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--muted);
  font-size: 0.75rem;
  font-weight: 500;
  text-align: start;
}

.view-action:hover:not(:disabled) {
  background: var(--sidebar-bg);
  color: var(--foreground);
}

.view-action .ui-icon {
  font-size: 0.875rem;
}

.view-sheet {
  inset: auto 0 0;
  width: 100%;
  max-width: 100%;
  max-height: 85dvh;
  margin: 0;
  padding-bottom: max(19px, env(safe-area-inset-bottom));
  border-radius: var(--radius-xl) var(--radius-xl) 0 0;
  overflow: auto;
}

.view-sheet-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 12px;
}

.view-sheet-header h2 {
  margin: 0;
}

.view-sheet-grid {
  display: grid;
  align-items: start;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  margin-bottom: 12px;
}

.view-sheet-switches {
  display: grid;
  gap: 2px;
  margin-bottom: 8px;
}

.view-sheet-actions {
  display: grid;
  gap: 4px;
  margin-top: 4px;
}
</style>
