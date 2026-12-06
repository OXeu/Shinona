<script setup lang="ts">
import { computed, onMounted, ref, useId } from 'vue'

import { notificationsApi } from '../notifications/notificationsApi'
import type { NotificationPreferences, NotificationPreferencesInput } from '../notifications/notificationsApi'
import { severityLabels } from '../notifications/presentation'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import { UiBox, UiButton, UiForm, UiInline, UiSection, UiSubheading } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { isTimeZone } from '../../shared/timezone'

const field = useId()
const { busy, perform } = useAsyncAction('notifications.preferencesSaveFailed')
const draft = ref<NotificationPreferencesInput>()
const severityOptions = computed(() => Object.entries(severityLabels).map(([value, key]) => ({ value, label: t(key) })))
const invalidTimezone = computed(() => !!draft.value?.timezone.trim() && !isTimeZone(draft.value.timezone.trim()))
const valid = computed(() => {
  const input = draft.value
  if (!input || !isTimeZone(input.timezone.trim())) return false
  const time = /^(?:[01]\d|2[0-3]):[0-5]\d$/u
  return [input.quietStart, input.quietEnd].every(value => time.test(value))
})

function setDraft({ quietHoursEnabled, quietStart, quietEnd, timezone, minExternalSeverity }: NotificationPreferences) {
  draft.value = { quietHoursEnabled, quietStart, quietEnd, timezone, minExternalSeverity }
}

function load() {
  return perform(async (signal) => {
    const { preferences } = await notificationsApi.getPreferences(signal)
    if (!signal.aborted) setDraft(preferences)
  }, 'notifications.preferencesLoadFailed')
}

function save() {
  const input = draft.value
  if (!input || !valid.value) return
  return perform(async (signal) => {
    const { preferences } = await notificationsApi.updatePreferences({ ...input, timezone: input.timezone.trim() }, signal)
    if (signal.aborted) return
    setDraft(preferences)
    notify.success(t('notifications.preferencesSaved'))
  })
}

onMounted(load)
</script>

<template>
  <UiSection class="settings-card" :aria-labelledby="field + '-heading'">
    <UiBox class="settings-card-header">
      <UiSubheading :id="field + '-heading'">{{ t('notifications.preferences') }}</UiSubheading>
    </UiBox>
    <UiForm v-if="draft" @submit.prevent="save">
      <UiBox class="quiet-hours" :data-enabled="draft.quietHoursEnabled">
        <UiSwitch v-model="draft.quietHoursEnabled" :label="t('notifications.quietHours')" :disabled="busy" />
        <UiBox v-if="draft.quietHoursEnabled" class="quiet-time-fields">
          <UiInput
            :id="field + '-start'"
            v-model="draft.quietStart"
            :label="t('notifications.quietStart')"
            type="time"
            :disabled="busy"
            required
          />
          <UiInput
            :id="field + '-end'"
            v-model="draft.quietEnd"
            :label="t('notifications.quietEnd')"
            type="time"
            :disabled="busy"
            required
          />
        </UiBox>
      </UiBox>
      <UiBox class="field-group">
        <UiInput
          :id="field + '-timezone'"
          v-model="draft.timezone"
          :label="t('notifications.timezone')"
          :aria-describedby="invalidTimezone ? field + '-timezone-help' : undefined"
          :aria-invalid="invalidTimezone || undefined"
          placeholder="UTC"
          :disabled="busy"
          required
        />
        <UiInline v-if="invalidTimezone" :id="field + '-timezone-help'" class="field-error">
          {{ t('notifications.invalidTimezone') }}
        </UiInline>
      </UiBox>
      <UiChoiceDropdown
        v-model="draft.minExternalSeverity"
        :label="t('notifications.minExternalSeverity')"
        :options="severityOptions"
        :disabled="busy"
      />
      <UiBox class="form-actions">
        <UiButton type="submit" :disabled="busy || !valid">{{ t('settings.save') }}</UiButton>
      </UiBox>
    </UiForm>
    <UiSpinner v-else-if="busy" />
    <UiBox v-else class="form-fields">
      <UiInline class="notification-help">{{ t('notifications.preferencesLoadFailed') }}</UiInline>
      <UiButton class="secondary-button" @click="load">{{ t('common.retry') }}</UiButton>
    </UiBox>
  </UiSection>
</template>

<style lang="less" scoped>
.quiet-hours[data-enabled='true'] {
  display: grid;
  gap: 6px;
  padding: 4px 0 10px;
  border-radius: var(--radius-card);
  background: var(--sidebar-bg);
}
.quiet-hours[data-enabled='true'] :deep(.input) {
  background: var(--surface);
}
.quiet-hours[data-enabled='true'] :deep(.input:hover:where(:not(:disabled))) {
  background: var(--surface-hover);
}
.quiet-hours[data-enabled='true'] :deep(.ui-switch:hover:not(:disabled)) {
  background: var(--selection-bg);
}
.quiet-time-fields {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 8rem), 1fr));
  gap: 10px;
  padding-inline: 10px;
}
.notification-help { color: var(--muted); font-size: 0.875rem; }
</style>
