<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'

import { t } from '../../shared/i18n'
import { formatTime } from '../../shared/time'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiAnchor, UiBox, UiButton, UiInline, UiList, UiListItem, UiTime } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { pinAgentScheduleApi } from './pinAgentScheduleApi'
import type { PinAgentSchedule, PinAgentScheduleRun } from './pinAgentScheduleApi'
import { scheduleStatus, scheduleStatusTone } from './schedulePresentation'

const props = defineProps<{ agentId: string; mainSessionId: string; schedule: PinAgentSchedule }>()
const open = defineModel<boolean>({ required: true })
const runs = ref<PinAgentScheduleRun[]>()
const { busy, perform } = useAsyncAction('schedules.historyLoadFailed')
const title = computed(() => t('schedules.historyFor', { name: props.schedule.name }))

function load() {
  return perform(async (signal) => {
    const result = await pinAgentScheduleApi.runs(props.agentId, props.schedule.id, signal)
    if (!signal.aborted) runs.value = result.runs ?? []
  })
}

function sessionRoute(sessionId: string) {
  return sessionId === props.mainSessionId
    ? { name: 'pin-agent', params: { id: props.agentId } }
    : { name: 'session', params: { id: sessionId } }
}

function openSession(event: MouseEvent, navigate: (event: MouseEvent) => Promise<unknown>) {
  void navigate(event)
  open.value = false
}

onMounted(load)
</script>

<template>
  <UiSideDrawer v-model="open" :title="title">
    <template #header>
      <UiIconButton
        icon="refresh-line"
        :label="t('schedules.refreshHistory')"
        :disabled="busy"
        @click="load"
      />
    </template>
    <UiBox class="pin-dialog-body">
      <UiList v-if="runs?.length" class="pin-records">
        <UiListItem v-for="run in runs" :key="run.id" class="pin-record schedule-run-record">
          <UiBox class="pin-record-row">
            <UiInline class="ui-badge" :data-tone="scheduleStatusTone(run.status)">{{ scheduleStatus(run.status) }}</UiInline>
            <UiInline class="ui-badge" data-tone="muted">
              {{ t(run.trigger === 'manual' ? 'schedules.manual' : 'schedules.scheduled') }}
            </UiInline>
            <UiTime class="pin-help" :datetime="run.createdAt">{{ formatTime(run.createdAt) }}</UiTime>
          </UiBox>
          <UiInline v-if="run.summary" class="schedule-run-summary">{{ run.summary }}</UiInline>
          <UiInline v-if="run.errorText" class="field-error">{{ run.errorText }}</UiInline>
          <RouterLink
            v-if="run.sessionId"
            v-slot="{ href, navigate }"
            :to="sessionRoute(run.sessionId)"
            custom
          >
            <UiAnchor class="outline-button compact-button pin-dialog-action" :href="href" @click="openSession($event, navigate)">
              <UiIcon name="chat-1-line" /> {{ t('notifications.openSession') }}
            </UiAnchor>
          </RouterLink>
        </UiListItem>
      </UiList>
      <UiBox v-else-if="runs" class="pin-dialog-empty">
        <UiIcon name="history-line" />
        <UiInline>{{ t('schedules.noRuns') }}</UiInline>
      </UiBox>
      <UiBox v-else-if="busy" class="pin-dialog-loading">
        <UiSpinner />
      </UiBox>
      <UiButton v-else class="outline-button pin-dialog-action" @click="load">{{ t('common.retry') }}</UiButton>
    </UiBox>
    <template #footer>
      <UiBox class="pin-drawer-footer">
        <UiButton class="outline-button" @click="open = false">{{ t('common.close') }}</UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
</template>
