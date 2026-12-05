<script setup lang="ts">
import { computed, onMounted, reactive, ref, useId } from 'vue'

import { notificationsApi } from '../notifications/notificationsApi'
import type { NotificationChannel } from '../notifications/notificationsApi'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiCheckbox from '../../shared/ui/UiCheckbox.vue'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiTextarea from '../../shared/ui/UiTextarea.vue'
import { UiBox, UiButton, UiForm, UiInline } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { isTimeZone } from '../../shared/timezone'
import { setCapability } from '../sessions/agentCapabilities'
import { pinAgentScheduleApi } from './pinAgentScheduleApi'
import type { PinAgentSchedule } from './pinAgentScheduleApi'
import { cronPresets, futureRunAt, isScheduleInteger, scheduleDraft, scheduleInput } from './scheduleForm'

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
const invalidTimezone = computed(() => !isTimeZone(draft.timezone.trim()))
const invalidCron = computed(() => !draft.cronExpr.trim())
const invalidDelay = computed(() => !isScheduleInteger(draft.delaySeconds, 1))
const limitFields = [
  { key: 'maxRuns', label: 'schedules.maxRuns' },
  { key: 'timeoutSeconds', label: 'schedules.timeoutSeconds' },
] as const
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
  <UiSideDrawer
    v-model="open"
    :title="title"
    :busy="busy"
  >
    <UiForm :id="field + '-form'" class="ui-form--custom pin-dialog-form" @submit.prevent="save">
      <UiBox class="pin-dialog-body">
        <UiInput
          :id="field + '-name'"
          v-model="draft.name"
          :label="t('pinAgents.name')"
          maxlength="80"
          :disabled="busy"
          autofocus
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
        <UiBox class="pin-dialog-section pin-dialog-grid">
          <UiChoiceDropdown
            v-model="draft.kind"
            :label="t('schedules.kind')"
            :options="kindOptions"
            :disabled="busy"
            boundary=".drawer-panel"
          />
          <UiBox class="field-group">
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
            <UiInline v-if="invalidTimezone" :id="field + '-zone-help'" class="field-error">
              {{ t('notifications.invalidTimezone') }}
            </UiInline>
          </UiBox>
          <template v-if="draft.kind === 'cron'">
            <UiChoiceDropdown
              :model-value="preset"
              :label="t('schedules.cronPreset')"
              :options="presetOptions"
              :disabled="busy"
              boundary=".drawer-panel"
              @update:model-value="draft.cronExpr = $event"
            />
            <UiBox class="field-group">
              <UiInput
                :id="field + '-cron'"
                v-model="draft.cronExpr"
                :label="t('schedules.cronExpression')"
                :aria-describedby="field + '-cron-help'"
                :aria-invalid="invalidCron || undefined"
                placeholder="0 9 * * *"
                :disabled="busy"
                required
              />
              <UiInline v-if="invalidCron" :id="field + '-cron-help'" class="field-error">
                {{ t('pinAgents.error.invalid') }}
              </UiInline>
              <UiInline v-else :id="field + '-cron-help'" class="field-help">
                {{ cronPresets[2].value }} · {{ t(cronPresets[2].key) }}
              </UiInline>
            </UiBox>
          </template>
          <template v-else>
            <UiChoiceDropdown
              v-model="draft.timing"
              :label="t('schedules.oneShotTiming')"
              :options="timingOptions"
              :disabled="busy"
              boundary=".drawer-panel"
            />
            <UiBox v-if="draft.timing === 'date'" class="field-group">
              <UiInput
                :id="field + '-run-at'"
                v-model="draft.runAt"
                :label="t('schedules.localRunAt')"
                :aria-describedby="!draft.runAt || invalidRunAt ? field + '-run-at-help' : undefined"
                :aria-invalid="invalidRunAt || undefined"
                type="datetime-local"
                :disabled="busy"
                required
              />
              <UiInline
                v-if="!draft.runAt || invalidRunAt"
                :id="field + '-run-at-help'"
                :class="invalidRunAt ? 'field-error' : 'field-help'"
              >
                {{ t('schedules.futureRunAt') }}
              </UiInline>
            </UiBox>
            <UiBox v-else class="field-group">
              <UiInput
                :id="field + '-delay'"
                :model-value="draft.delaySeconds"
                :label="t('schedules.delaySeconds')"
                :aria-describedby="invalidDelay ? field + '-delay-help' : undefined"
                :aria-invalid="invalidDelay || undefined"
                type="number"
                min="1"
                :disabled="busy"
                required
                @update:model-value="draft.delaySeconds = String($event)"
              />
              <UiInline v-if="invalidDelay" :id="field + '-delay-help'" class="field-error">
                {{ t('pinAgents.error.invalid') }}
              </UiInline>
            </UiBox>
          </template>
        </UiBox>
        <UiBox class="pin-dialog-section pin-dialog-grid">
          <UiChoiceDropdown
            v-model="draft.sessionMode"
            :label="t('schedules.sessionMode')"
            :options="sessionOptions"
            :disabled="busy"
            boundary=".drawer-panel"
          />
          <UiChoiceDropdown
            v-model="draft.overlapPolicy"
            :label="t('schedules.overlap')"
            :options="overlapOptions"
            :disabled="busy"
            boundary=".drawer-panel"
          />
          <UiBox v-for="{ key, label } in limitFields" :key="key" class="field-group">
            <UiInput
              :id="field + '-' + key"
              :model-value="draft[key]"
              :label="t(label)"
              :aria-describedby="isScheduleInteger(draft[key], 0) ? undefined : field + '-' + key + '-help'"
              :aria-invalid="!isScheduleInteger(draft[key], 0) || undefined"
              type="number"
              min="0"
              :disabled="busy"
              required
              @update:model-value="draft[key] = String($event)"
            />
            <UiInline v-if="!isScheduleInteger(draft[key], 0)" :id="field + '-' + key + '-help'" class="field-error">
              {{ t('pinAgents.error.invalid') }}
            </UiInline>
          </UiBox>
          <UiChoiceDropdown
            v-model="draft.notifyMode"
            :label="t('schedules.notifyMode')"
            :options="notifyOptions"
            :disabled="busy"
            boundary=".drawer-panel"
          />
          <UiBox
            v-if="automaticNotifications"
            class="field-group pin-dialog-grid-wide"
            role="group"
            :aria-labelledby="field + '-channels'"
          >
            <UiInline :id="field + '-channels'" class="pin-section-label">{{ t('notifications.channels') }}</UiInline>
            <UiInline class="field-help">{{ t('schedules.channelsDefault') }}</UiInline>
            <UiBox v-if="availableChannels.length" class="pin-record-row">
              <UiCheckbox
                v-for="channel in availableChannels"
                :key="channel.id"
                class="outline-button compact-button pin-channel-pill"
                :model-value="draft.notifyChannels.includes(channel.id)"
                :label="channel.label"
                :disabled="busy || channel.disabled && !draft.notifyChannels.includes(channel.id)"
                @update:model-value="selectChannel(channel.id, $event)"
              >
                {{ channel.label }}
              </UiCheckbox>
            </UiBox>
            <UiInline v-else-if="channels" class="field-help">{{ t('notifications.noChannels') }}</UiInline>
            <UiButton v-else-if="!channelLoad.busy.value" class="outline-button pin-dialog-action" @click="loadChannels">
              {{ t('notifications.retryChannels') }}
            </UiButton>
          </UiBox>
        </UiBox>
      </UiBox>
    </UiForm>
    <template #footer>
      <UiBox class="pin-drawer-footer">
        <UiButton class="outline-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :form="field + '-form'" :disabled="busy || !body">{{ t('pinAgents.save') }}</UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
</template>
