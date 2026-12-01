<script setup lang="ts">
import { computed, nextTick, shallowRef, useId, useTemplateRef } from 'vue'

import { t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import { UiBox, UiButton, UiHeader, UiSection } from '../../shared/ui/elements'
import TerminalSurface from './TerminalSurface.vue'
import { useTerminalTabs } from './useTerminalTabs'

const props = defineProps<{ sessionId: string; accountId?: string; visible: boolean }>()
const emit = defineEmits<{ empty: []; unauthorized: [] }>()
const tabList = shallowRef<HTMLElement | null>(null)
const surfaces = useTemplateRef<InstanceType<typeof TerminalSurface>[]>('surfaces')
const surface = computed(() => surfaces.value?.find(item => item.terminalId === active.value))
const panelId = useId()
const {
  tabs, active, visited, settledTab, mountedTabs, loading, changing, checkingTabs, select, settle, checkDisconnectedTab, add, remove,
} = useTerminalTabs(props, { focus: focusTab, empty: () => emit('empty'), unauthorized: () => emit('unauthorized') })

function setTabList(element: HTMLElement | null) {
  tabList.value = element
}

async function focusTab() {
  await nextTick()
  if (!props.visible) return
  tabList.value?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus()
}

function move(event: KeyboardEvent, index: number) {
  const last = tabs.value.length - 1
  const next: Record<string, number> = {
    ArrowLeft: index === 0 ? last : index - 1,
    ArrowRight: index === last ? 0 : index + 1,
    Home: 0,
    End: last,
  }
  const tab = tabs.value[next[event.key] ?? -1]
  if (!tab) return
  event.preventDefault()
  select(tab.id)
  void focusTab()
}
</script>

<template>
  <UiSection class="terminal-panel" :aria-label="t('terminal.heading')">
    <UiBox class="terminal-frame">
      <UiHeader class="terminal-header">
        <UiBox
          :element-ref="setTabList"
          class="terminal-tabs"
          role="tablist"
          :aria-label="t('terminal.heading')"
        >
          <UiBox v-for="(tab, index) in tabs" :key="tab.id" class="terminal-tab">
            <UiButton
              :id="panelId + '-' + tab.id"
              class="terminal-tab-trigger"
              role="tab"
              :aria-selected="active === tab.id"
              :aria-controls="visited.has(tab.id) ? panelId + '-panel-' + tab.id : undefined"
              :tabindex="active === tab.id ? 0 : -1"
              @click="select(tab.id)"
              @keydown="move($event, index)"
            >
              <UiIcon name="terminal-line" class="terminal-tab-icon" />
              {{ t('terminal.tab', { number: tab.number }) }}
            </UiButton>
            <UiIconButton
              class="terminal-tab-close"
              icon="close-line"
              :label="t('terminal.closeTab', { number: tab.number })"
              :disabled="changing"
              @click="remove(tab.id)"
            />
          </UiBox>
        </UiBox>
        <UiBox class="terminal-actions">
          <UiIconButton
            v-show="surface?.reconnectable && settledTab !== active"
            class="terminal-action"
            icon="refresh-line"
            :label="t('terminal.reconnect')"
            :disabled="active !== null && checkingTabs.has(active)"
            @click="surface?.connect()"
          />
          <UiIconButton
            class="terminal-action"
            icon="add-line"
            :label="t('terminal.new')"
            :disabled="loading || changing"
            @click="add(true)"
          />
        </UiBox>
      </UiHeader>
      <UiBox v-if="!tabs.length" class="terminal-empty">
        {{ t(loading || changing ? 'terminal.loading' : 'terminal.noTabs') }}
      </UiBox>
      <TerminalSurface
        v-for="tab in mountedTabs"
        v-show="active === tab.id"
        :id="panelId + '-panel-' + tab.id"
        :key="tab.id"
        ref="surfaces"
        role="tabpanel"
        :aria-labelledby="panelId + '-' + tab.id"
        :session-id="sessionId"
        :terminal-id="tab.id"
        :active="visible && active === tab.id"
        @settled="settle(tab.id)"
        @disconnected="checkDisconnectedTab(tab.id)"
        @unauthorized="emit('unauthorized')"
      />
    </UiBox>
  </UiSection>
</template>

<style lang="less" scoped>
.terminal-panel {
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.terminal-frame {
  display: flex;
  flex: 1 1 0;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--terminal-background);
}

.terminal-header {
  display: flex;
  flex: none;
  align-items: center;
  gap: 4px;
  min-height: 36px;
  padding: 4px 6px;
  border-bottom: 1px solid var(--terminal-border, #2e2e2e);
  background: var(--terminal-chrome, #1c1c1c);
}

.terminal-tabs {
  display: flex;
  flex: 1 1 0;
  align-items: center;
  gap: 4px;
  min-width: 0;
  overflow-x: auto;
  // Give focus outlines room inside the scroll area without increasing the header height.
  margin-block: -2px;
  padding: 2px;
  scrollbar-width: none;

  &::-webkit-scrollbar { display: none; }
}

.terminal-tab {
  display: inline-flex;
  flex: none;
  align-items: center;
  height: 28px;
  padding-inline-end: 3px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  transition: background-color var(--duration-fast), border-color var(--duration-fast);

  &:hover { background: color-mix(in srgb, var(--terminal-raised, #272727) 60%, transparent); }

  &:has([aria-selected="true"]) {
    border-color: var(--terminal-border, #2e2e2e);
    background: var(--terminal-raised, #272727);
  }
}

.terminal-tab-trigger {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 100%;
  padding: 0 6px 0 8px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--terminal-muted, #929292);
  font-size: 0.75rem;
  font-weight: 500;
  white-space: nowrap;

  &:hover {
    background: transparent;
    color: var(--terminal-foreground);
  }

  &[aria-selected="true"] {
    color: var(--terminal-foreground);
    font-weight: 600;
  }
}

.terminal-tab-icon { opacity: 0.8; }
.terminal-tab-trigger[aria-selected="true"] .terminal-tab-icon { opacity: 1; }

.terminal-tab-close {
  width: 20px;
  height: 20px;
  min-width: 20px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--terminal-muted, #929292);
  font-size: 0.8rem;
  transition: background-color var(--duration-fast), color var(--duration-fast), opacity var(--duration-fast);

  &:not(:disabled) { opacity: 0.65; }

  &:is(:hover, :focus-visible):not(:disabled) {
    background: color-mix(in srgb, var(--terminal-foreground) 14%, transparent);
    color: var(--terminal-foreground);
  }
}

.terminal-tab:is(:hover, :focus-within, :has([aria-selected="true"])) .terminal-tab-close:not(:disabled) { opacity: 1; }

.terminal-actions {
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: 2px;
  padding-inline-start: 4px;
  border-inline-start: 1px solid var(--terminal-border, #2e2e2e);
}

.terminal-action {
  width: 26px;
  height: 26px;
  min-width: 26px;
  padding: 0;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--terminal-muted, #929292);
  font-size: 0.9rem;

  &:is(:hover, :focus-visible):not(:disabled) {
    border-color: var(--terminal-border, #2e2e2e);
    background: var(--terminal-raised, #272727);
    color: var(--terminal-foreground);
  }
}

.terminal-empty {
  display: grid;
  flex: 1 1 0;
  place-items: center;
  padding: 16px;
  background: var(--terminal-background);
  color: var(--terminal-muted, #929292);
  font-size: 0.78rem;
  text-align: center;
}
</style>
