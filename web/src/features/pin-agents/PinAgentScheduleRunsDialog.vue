<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'

import { t } from '../../shared/i18n'
import { formatTime } from '../../shared/time'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiAnchor, UiBox, UiButton, UiInline, UiList, UiListItem, UiTime } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import PinAgentDialogHeader from './PinAgentDialogHeader.vue'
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
  <UiDialog v-model="open" class="pin-dialog pin-scroll-dialog" :label="title">
    <PinAgentDialogHeader :title="title" @close="open = false">
      <UiIconButton
        icon="refresh-line"
        :label="t('schedules.refreshHistory')"
        :disabled="busy"
        @click="load"
      />
    </PinAgentDialogHeader>
    <UiBox class="dialog-scroll">
      <UiList v-if="runs?.length" class="pin-records">
        <UiListItem v-for="run in runs" :key="run.id" class="pin-record pin-record-body schedule-run-record">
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
      <UiInline v-else-if="runs" class="pin-help">{{ t('schedules.noRuns') }}</UiInline>
      <UiSpinner v-else-if="busy" />
      <UiInline v-else class="pin-help">{{ t('schedules.historyLoadFailed') }}</UiInline>
    </UiBox>
    <UiBox class="dialog-footer">
      <UiButton class="outline-button" @click="open = false">{{ t('common.close') }}</UiButton>
    </UiBox>
  </UiDialog>
</template>
