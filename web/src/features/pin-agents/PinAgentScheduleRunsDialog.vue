<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'

import { t } from '../../shared/i18n'
import { formatTime } from '../../shared/time'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiSubheading, UiTime } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { pinAgentScheduleApi } from './pinAgentScheduleApi'
import type { PinAgentSchedule, PinAgentScheduleRun } from './pinAgentScheduleApi'
import { scheduleStatus } from './schedulePresentation'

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

onMounted(load)
</script>

<template>
  <UiDialog v-model="open" class="pin-dialog" :label="title">
    <UiBox class="pin-dialog-body">
      <UiBox class="history-heading">
        <UiSubheading>{{ title }}</UiSubheading>
        <UiIconButton
          icon="refresh-line"
          :label="t('schedules.refreshHistory')"
          :disabled="busy"
          @click="load"
        />
      </UiBox>
      <UiList v-if="runs?.length" class="pin-records">
        <UiListItem v-for="run in runs" :key="run.id" class="pin-record">
          <UiBox class="pin-record-body">
            <UiInline class="pin-record-name">
              {{ scheduleStatus(run.status) }} · {{ t(run.trigger === 'manual' ? 'schedules.manual' : 'schedules.scheduled') }}
            </UiInline>
            <UiTime class="pin-help" :datetime="run.createdAt">{{ formatTime(run.createdAt) }}</UiTime>
            <UiInline v-if="run.summary" class="pin-help">{{ run.summary }}</UiInline>
            <UiInline v-if="run.errorText" class="pin-help">{{ run.errorText }}</UiInline>
            <RouterLink
              v-if="run.sessionId"
              :to="run.sessionId === mainSessionId ? { name: 'pin-agent', params: { id: agentId } }
                : { name: 'session', params: { id: run.sessionId } }"
              @click="open = false"
            >
              {{ t('notifications.openSession') }}
            </RouterLink>
          </UiBox>
        </UiListItem>
      </UiList>
      <UiInline v-else-if="runs" class="pin-help">{{ t('schedules.noRuns') }}</UiInline>
      <UiSpinner v-else-if="busy" />
      <UiInline v-else class="pin-help">{{ t('schedules.historyLoadFailed') }}</UiInline>
      <UiBox class="form-actions">
        <UiButton class="secondary-button" @click="open = false">{{ t('common.close') }}</UiButton>
      </UiBox>
    </UiBox>
  </UiDialog>
</template>

<style lang="less" scoped>
.history-heading {
  display: flex;
  justify-content: space-between;
  align-items: start;
  gap: 8px;
  overflow-wrap: anywhere;
}
</style>
