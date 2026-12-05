<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'

import { messageFor } from '../../shared/errors'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { formatTime } from '../../shared/time'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiMoreMenu from '../../shared/ui/UiMoreMenu.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import UiTip from '../../shared/ui/UiTip.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import type { PinAgent } from './pinAgentApi'
import { pinAgentScheduleApi } from './pinAgentScheduleApi'
import type { PinAgentSchedule } from './pinAgentScheduleApi'
import PinAgentScheduleFormDialog from './PinAgentScheduleFormDialog.vue'
import PinAgentScheduleRunsDialog from './PinAgentScheduleRunsDialog.vue'
import { scheduleStatus, scheduleStatusTone, scheduleSummary } from './schedulePresentation'

const props = defineProps<{ agent: PinAgent }>()
const open = defineModel<boolean>({ required: true })
const { busy, perform } = useAsyncAction('schedules.actionFailed')
const enabled = computed(() => props.agent.enabledPlugins?.includes('schedule') ?? false)
const schedules = ref<PinAgentSchedule[]>()
const formOpen = ref(false)
const historyOpen = ref(false)
const confirmOpen = ref(false)
const selected = ref<PinAgentSchedule>()

function fetchSchedules(signal: AbortSignal) {
  return pinAgentScheduleApi.list(props.agent.id, signal).then(result => {
    if (!signal.aborted) schedules.value = result.schedules ?? []
  })
}

function load() {
  return perform(fetchSchedules, 'schedules.loadFailed')
}

function edit(schedule?: PinAgentSchedule) {
  selected.value = schedule
  formOpen.value = true
}

function save(schedule: PinAgentSchedule) {
  const list = schedules.value ?? []
  schedules.value = list.some(({ id }) => id === schedule.id)
    ? list.map(entry => entry.id === schedule.id ? schedule : entry)
    : [schedule, ...list]
}

function toggle(entry: PinAgentSchedule, enabled: boolean) {
  return perform(async (signal) => {
    const { schedule } = await pinAgentScheduleApi.toggle(props.agent.id, entry.id, enabled, signal)
    if (signal.aborted) return
    save(schedule)
    notify.success(t(enabled ? 'schedules.resumed' : 'schedules.paused'))
  })
}

function run(entry: PinAgentSchedule) {
  return perform(async (signal) => {
    const result = await pinAgentScheduleApi.run(props.agent.id, entry.id, signal)
    if (signal.aborted) return
    const status = t('schedules.runResult', { status: scheduleStatus(result.run.status) })
    if (result.run.status === 'failed') notify.error(status)
    else notify.success(status)
    try {
      await fetchSchedules(signal)
    } catch (error) {
      if (!signal.aborted) notify.error(messageFor(error, 'schedules.loadFailed'))
    }
  })
}

function choose(action: 'history' | 'edit' | 'delete', entry: PinAgentSchedule, close: (restoreFocus: boolean) => void) {
  close(true)
  selected.value = entry
  if (action === 'history') historyOpen.value = true
  else if (action === 'edit') formOpen.value = true
  else confirmOpen.value = true
}

function remove() {
  const id = selected.value?.id
  if (!id) return
  return perform(async (signal) => {
    await pinAgentScheduleApi.remove(props.agent.id, id, signal)
    if (signal.aborted) return
    schedules.value = schedules.value?.filter(entry => entry.id !== id)
    confirmOpen.value = false
    notify.success(t('schedules.deleted'))
  })
}

onMounted(load)
</script>

<template>
  <UiSideDrawer
    v-model="open"
    :title="t('schedules.title')"
    :busy="busy"
  >
    <template #header>
      <UiIconButton
        icon="refresh-line"
        :label="t('schedules.refresh')"
        :disabled="busy"
        @click="load"
      />
    </template>
    <UiBox class="pin-dialog-body">
      <UiTip v-if="!enabled" tone="info" icon="information-line">{{ t('schedules.enableHint') }}</UiTip>
      <UiBox class="pin-drawer-toolbar">
        <UiButton class="outline-button pin-dialog-action" :disabled="busy || !schedules" @click="edit()">
          <UiIcon name="add-line" /> {{ t('schedules.create') }}
        </UiButton>
      </UiBox>
      <UiList v-if="schedules?.length" class="pin-records">
        <UiListItem v-for="entry in schedules" :key="entry.id" class="pin-record schedule-record">
          <UiBox class="pin-record-header">
            <UiBox class="pin-record-title">
              <UiInline class="pin-record-name">{{ entry.name }}</UiInline>
              <UiInline class="ui-badge" :data-tone="entry.enabled ? 'success' : 'muted'">
                {{ t(entry.enabled ? 'schedules.active' : 'schedules.paused') }}
              </UiInline>
            </UiBox>
            <UiBox class="pin-record-actions">
              <UiSwitch
                bare
                :model-value="entry.enabled"
                :label="t('schedules.enabledFor', { name: entry.name })"
                :disabled="busy"
                @update:model-value="toggle(entry, $event)"
              />
              <UiButton class="outline-button compact-button" :disabled="busy || !enabled" @click="run(entry)">
                {{ t('schedules.runNow') }}
              </UiButton>
              <UiMoreMenu :label="t('pinAgents.actionsFor', { name: entry.name })" boundary=".drawer-panel" :disabled="busy">
                <template #default="{ close }">
                  <UiButton class="menu-item" @click="choose('history', entry, close)">
                    <UiIcon name="history-line" /> {{ t('schedules.history') }}
                  </UiButton>
                  <UiButton class="menu-item" @click="choose('edit', entry, close)">
                    <UiIcon name="edit-line" /> {{ t('common.edit') }}
                  </UiButton>
                  <UiButton class="menu-item danger" @click="choose('delete', entry, close)">
                    <UiIcon name="delete-bin-line" /> {{ t('common.remove') }}
                  </UiButton>
                </template>
              </UiMoreMenu>
            </UiBox>
          </UiBox>
          <UiBox class="pin-record-meta">
            <UiInline class="ui-badge ui-badge--mono">{{ scheduleSummary(entry) }}</UiInline>
            <UiInline class="ui-badge" :data-tone="scheduleStatusTone(entry.lastStatus)">
              {{ t('schedules.lastStatus', { status: scheduleStatus(entry.lastStatus) }) }}
            </UiInline>
            <UiInline class="pin-help">
              {{ entry.nextRunAt ? t('schedules.nextRun', { time: formatTime(entry.nextRunAt) }) : t('schedules.noNextRun') }}
            </UiInline>
          </UiBox>
          <UiInline v-if="entry.lastError" class="field-error">{{ entry.lastError }}</UiInline>
        </UiListItem>
      </UiList>
      <UiBox v-else-if="schedules" class="pin-dialog-empty">
        <UiIcon name="time-line" />
        <UiInline>{{ t('schedules.empty') }}</UiInline>
      </UiBox>
      <UiBox v-else-if="busy" class="pin-dialog-loading">
        <UiSpinner />
      </UiBox>
      <UiButton v-else class="outline-button pin-dialog-action" @click="load">{{ t('common.retry') }}</UiButton>
    </UiBox>
    <template #footer>
      <UiBox class="pin-drawer-footer">
        <UiButton class="outline-button" :disabled="busy" @click="open = false">{{ t('common.close') }}</UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
  <PinAgentScheduleFormDialog
    v-if="formOpen"
    v-model="formOpen"
    :agent-id="agent.id"
    :schedule="selected"
    @saved="save"
  />
  <PinAgentScheduleRunsDialog
    v-if="historyOpen && selected"
    v-model="historyOpen"
    :agent-id="agent.id"
    :main-session-id="agent.sessionId"
    :schedule="selected"
  />
  <UiConfirmDialog
    v-model="confirmOpen"
    :title="t('schedules.delete')"
    :message="t('schedules.deleteConfirm', { name: selected?.name ?? '' })"
    :busy="busy"
    @confirm="remove"
  />
</template>
