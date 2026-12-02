<script setup lang="ts">
import { computed, onMounted, reactive, ref, useId } from 'vue'

import { notificationsApi } from '../notifications/notificationsApi'
import type { NotificationChannel } from '../notifications/notificationsApi'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiCheckbox from '../../shared/ui/UiCheckbox.vue'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiTextarea from '../../shared/ui/UiTextarea.vue'
import { UiBox, UiButton, UiForm, UiInline, UiSubheading } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { isTimeZone } from '../../shared/timezone'
import { setCapability } from '../sessions/agentCapabilities'
import { pinAgentScheduleApi } from './pinAgentScheduleApi'
import type { PinAgentSchedule } from './pinAgentScheduleApi'
import { cronPresets, futureRunAt, scheduleDraft, scheduleInput } from './scheduleForm'

const props = defineProps<{ agentId: string; schedule?: PinAgentSchedule }>()
const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ saved: [schedule: PinAgentSchedule] }>()
const field = useId()
const draft = reactive(scheduleDraft(props.schedule))
const originalRunAt = draft.runAt
const { busy, perform } = useAsyncAction('schedules.actionFailed')
const channelLoad = useAsyncAction('notifications.channelsLoadFailed')
const channels = ref<NotificationChannel[]>()
const title = computed(() => t(props.schedule ? 'schedules.edit' : 'schedules.create'))
const body = computed(() => scheduleInput(draft, props.schedule))
const automaticNotifications = computed(() => draft.notifyMode === 'always' || draft.notifyMode === 'on_error')
const invalidRunAt = computed(() => !!draft.runAt && draft.runAt !== originalRunAt && !futureRunAt(draft.runAt))
const invalidTimezone = computed(() => !!draft.timezone.trim() && !isTimeZone(draft.timezone.trim()))
const availableChannels = computed(() => {
  const options = (channels.value ?? []).map(({ id, name, enabled }) => ({
    id, disabled: !enabled, label: enabled ? name : t('notifications.disabledChannel', { name }),
  }))
  return [...options, ...draft.notifyChannels.filter(id => !options.some(option => option.id === id)).map(id => ({
    id, disabled: true, label: t('schedules.unavailableChannel', { id }),
  }))]
})
const kindOptions = computed(() => [
  { value: 'cron', label: t('schedules.cron') },
  { value: 'once', label: t('schedules.once') },
])
const timingOptions = computed(() => [
  { value: 'date', label: t('schedules.dateTime') },
  { value: 'delay', label: t('schedules.delay') },
])
const presetOptions = computed(() => [
  ...cronPresets.map(({ value, key }) => ({ value, label: t(key) })),
  { value: '', label: t('schedules.customCron') },
])
const preset = computed(() => cronPresets.find(({ value }) => value === draft.cronExpr)?.value ?? '')
const sessionOptions = computed(() => [
  { value: 'main', label: t('schedules.mainSession') },
  { value: 'isolated', label: t('schedules.isolatedSession') },
])
const overlapOptions = computed(() => [
  { value: 'skip', label: t('schedules.skipOverlap') },
  { value: 'queue', label: t('schedules.queueOverlap') },
])
const notifyOptions = computed(() => [
  { value: 'always', label: t('schedules.notifyAlways') },
  { value: 'on_error', label: t('schedules.notifyOnError') },
  { value: 'agent', label: t('schedules.notifyAgent') },
  { value: 'silent', label: t('schedules.notifySilent') },
])

function loadChannels() {
  return channelLoad.perform(async (signal) => {
    const result = await notificationsApi.listChannels(signal)
    if (signal.aborted) return
    const entries = result.channels ?? []
    const ids = new Set(entries.map(({ id }) => id))
    const names = new Map(entries.map(({ id, name }) => [name, id]))
    draft.notifyChannels = [...new Set(draft.notifyChannels.map(value => ids.has(value) ? value : names.get(value) ?? value))]
    channels.value = entries
  })
}

function selectChannel(id: string, selected: boolean) {
  draft.notifyChannels = setCapability(draft.notifyChannels, id, selected)
}

function save() {
  const input = scheduleInput(draft, props.schedule)
  if (!input) return
  const previous = props.schedule
  return perform(async (signal) => {
    const { schedule } = previous
      ? await pinAgentScheduleApi.update(props.agentId, previous.id, input, signal)
      : await pinAgentScheduleApi.create(props.agentId, input, signal)
    if (signal.aborted) return
    emit('saved', schedule)
    notify.success(t('schedules.saved'))
    open.value = false
  })
}

onMounted(loadChannels)
</script>

<template>
  <UiDialog
    v-model="open"
    class="pin-dialog"
    :label="title"
    :busy="busy"
  >
    <UiSubheading>{{ title }}</UiSubheading>
    <UiForm @submit.prevent="save">
      <UiInput
        :id="field + '-name'"
        v-model="draft.name"
        :label="t('pinAgents.name')"
        maxlength="80"
        :disabled="busy"
        required
      />
      <UiTextarea
        :id="field + '-prompt'"
        v-model="draft.prompt"
        :label="t('schedules.prompt')"
        maxlength="4000"
        :disabled="busy"
        rows="3"
        required
      />
      <UiBox class="pin-form-grid">
        <UiChoiceDropdown
          v-model="draft.kind"
          :label="t('schedules.kind')"
          :options="kindOptions"
          :disabled="busy"
        />
        <UiBox class="pin-record-body">
          <UiInput
            :id="field + '-zone'"
            v-model="draft.timezone"
            :label="t('notifications.timezone')"
            :aria-describedby="invalidTimezone ? field + '-zone-help' : undefined"
            :aria-invalid="invalidTimezone || undefined"
            placeholder="UTC"
            :disabled="busy"
            required
          />
          <UiInline v-if="invalidTimezone" :id="field + '-zone-help'" class="pin-help">{{ t('notifications.invalidTimezone') }}</UiInline>
        </UiBox>
      </UiBox>
      <UiBox v-if="draft.kind === 'cron'" class="pin-form-grid">
        <UiChoiceDropdown
          :model-value="preset"
          :label="t('schedules.cronPreset')"
          :options="presetOptions"
          :disabled="busy"
          @update:model-value="draft.cronExpr = $event"
        />
        <UiInput
          :id="field + '-cron'"
          v-model="draft.cronExpr"
          :label="t('schedules.cronExpression')"
          placeholder="0 9 * * *"
          :disabled="busy"
          required
        />
      </UiBox>
      <UiBox v-else class="pin-form-grid">
        <UiChoiceDropdown
          v-model="draft.timing"
          :label="t('schedules.oneShotTiming')"
          :options="timingOptions"
          :disabled="busy"
        />
        <UiBox v-if="draft.timing === 'date'" class="pin-record-body">
          <UiInput
            :id="field + '-run-at'"
            v-model="draft.runAt"
            :label="t('schedules.localRunAt')"
            :aria-describedby="invalidRunAt ? field + '-run-at-help' : undefined"
            :aria-invalid="invalidRunAt || undefined"
            type="datetime-local"
            :disabled="busy"
            required
          />
          <UiInline v-if="invalidRunAt" :id="field + '-run-at-help'" class="pin-help">{{ t('schedules.futureRunAt') }}</UiInline>
        </UiBox>
        <UiInput
          v-else
          :id="field + '-delay'"
          v-model="draft.delaySeconds"
          :label="t('schedules.delaySeconds')"
          type="number"
          min="1"
          :disabled="busy"
          required
        />
      </UiBox>
      <UiBox class="pin-form-grid">
        <UiChoiceDropdown
          v-model="draft.sessionMode"
          :label="t('schedules.sessionMode')"
          :options="sessionOptions"
          :disabled="busy"
        />
        <UiChoiceDropdown
          v-model="draft.overlapPolicy"
          :label="t('schedules.overlap')"
          :options="overlapOptions"
          :disabled="busy"
        />
      </UiBox>
      <UiBox class="pin-form-grid">
        <UiInput
          :id="field + '-max'"
          v-model="draft.maxRuns"
          :label="t('schedules.maxRuns')"
          type="number"
          min="0"
          :disabled="busy"
          required
        />
        <UiInput
          :id="field + '-timeout'"
          v-model="draft.timeoutSeconds"
          :label="t('schedules.timeoutSeconds')"
          type="number"
          min="0"
          :disabled="busy"
          required
        />
      </UiBox>
      <UiChoiceDropdown
        v-model="draft.notifyMode"
        :label="t('schedules.notifyMode')"
        :options="notifyOptions"
        :disabled="busy"
      />
      <UiBox
        v-if="automaticNotifications"
        class="pin-record-body"
        role="group"
        :aria-labelledby="field + '-channels'"
      >
        <UiInline :id="field + '-channels'" class="field-label">{{ t('notifications.channels') }}</UiInline>
        <UiInline class="pin-help">{{ t('schedules.channelsDefault') }}</UiInline>
        <UiCheckbox
          v-for="channel in availableChannels"
          :key="channel.id"
          :model-value="draft.notifyChannels.includes(channel.id)"
          :label="channel.label"
          :disabled="busy || channel.disabled && !draft.notifyChannels.includes(channel.id)"
          @update:model-value="selectChannel(channel.id, $event)"
        >
          {{ channel.label }}
        </UiCheckbox>
        <UiInline v-if="channels && !availableChannels.length" class="pin-help">{{ t('notifications.noChannels') }}</UiInline>
        <UiButton v-if="!channels && !channelLoad.busy.value" class="secondary-button pin-dialog-action" @click="loadChannels">
          {{ t('notifications.retryChannels') }}
        </UiButton>
      </UiBox>
      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :disabled="busy || !body">{{ t('pinAgents.save') }}</UiButton>
      </UiBox>
    </UiForm>
  </UiDialog>
</template>
