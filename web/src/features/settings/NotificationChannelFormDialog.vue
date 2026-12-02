<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'

import { decodeEmailTarget, encodeEmailTarget, isEmailAddress, normalizeSmtpEndpoint } from '../notifications/emailTarget'
import { notificationsApi } from '../notifications/notificationsApi'
import type { NotificationChannel, NotificationChannelInput } from '../notifications/notificationsApi'
import { channelKindLabels } from '../notifications/presentation'
import { t } from '../../shared/i18n'
import type { MessageKey } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import { UiBox, UiButton, UiForm, UiInline, UiSubheading } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'

const props = defineProps<{ channel?: NotificationChannel }>()
const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ saved: [channel: NotificationChannel] }>()
const field = useId()
const { busy, perform } = useAsyncAction('notifications.channelActionFailed')
const previous = props.channel
const draft = ref({
  name: previous?.name ?? '',
  kind: previous?.kind ?? 'webhook' as const,
  endpoint: previous?.endpoint ?? '',
  target: previous?.target ?? '',
  enabled: previous?.enabled ?? true,
  secret: '',
  clearSecret: false,
})
const emailTarget = ref(decodeEmailTarget(
  previous?.kind === 'email_resend' || previous?.kind === 'email_smtp' ? previous.target : '',
))
const addressFields = [
  { key: 'from', label: 'notifications.emailFrom' },
  { key: 'to', label: 'notifications.emailTo' },
] as const
const secretLabels: Partial<Record<NotificationChannel['kind'], MessageKey>> = {
  telegram: 'notifications.telegramSecret',
  email_resend: 'notifications.resendApiKey',
  email_smtp: 'notifications.smtpPassword',
}
const endpointLabels: Partial<Record<NotificationChannel['kind'], MessageKey>> = {
  email_smtp: 'notifications.smtpEndpoint',
  email_resend: 'notifications.resendEndpoint',
}
const defaultEndpoints: Partial<Record<NotificationChannel['kind'], string>> = {
  telegram: 'https://api.telegram.org',
  email_resend: 'https://api.resend.com',
}
const title = computed(() => t(previous ? 'notifications.editChannel' : 'notifications.addChannel'))
const kinds = computed(() => Object.entries(channelKindLabels).map(([value, key]) => ({ value, label: t(key) })))
const telegram = computed(() => draft.value.kind === 'telegram')
const resend = computed(() => draft.value.kind === 'email_resend')
const smtp = computed(() => draft.value.kind === 'email_smtp')
const email = computed(() => resend.value || smtp.value)
const endpoint = computed(() => parseEndpoint(draft.value.endpoint, draft.value.kind))
const destinationChanged = computed(() => !!previous && (draft.value.kind !== previous.kind ||
  endpoint.value !== parseEndpoint(previous.endpoint, previous.kind)))
const replacesSecret = computed(() => !!previous?.hasSecret && destinationChanged.value)
const requiresCredential = computed(() => telegram.value || resend.value)
const needsSecret = computed(() => replacesSecret.value || (requiresCredential.value && !previous?.hasSecret))
const secretPlaceholder = computed(() => previous?.hasSecret && !needsSecret.value
  ? t('notifications.secretStored')
  : undefined)
const canClearSecret = computed(() => !!previous?.hasSecret && !requiresCredential.value && !destinationChanged.value)
const secret = computed(() => smtp.value ? draft.value.secret : draft.value.secret.trim())
const valid = computed(() => {
  const name = draft.value.name.trim()
  if (!name || Array.from(name).length > 80 || !endpoint.value || (needsSecret.value && !secret.value.trim())) return false
  if (email.value) return addressFields.every(({ key }) => isEmailAddress(emailTarget.value[key]))
  return !telegram.value || (!!draft.value.target.trim() && (!secret.value || /^[A-Za-z0-9:_-]+$/u.test(secret.value)))
})

function parseEndpoint(value: string, kind: NotificationChannel['kind']) {
  if (kind === 'email_smtp') return normalizeSmtpEndpoint(value)
  const raw = value.trim() || defaultEndpoints[kind] || ''
  if (!/^https?:\/\//iu.test(raw) || raw.includes('#')) return
  try {
    const url = new URL(raw)
    if (url.hostname && !url.username && !url.password) return url.href
  } catch {
    return undefined
  }
}

watch(() => draft.value.clearSecret, (clear) => {
  if (clear) draft.value.secret = ''
})

watch(canClearSecret, (canClear) => {
  if (!canClear) draft.value.clearSecret = false
})

function save() {
  if (!valid.value) return
  const body: NotificationChannelInput = {
    name: draft.value.name.trim(),
    kind: draft.value.kind,
    endpoint: draft.value.endpoint.trim(),
    target: email.value
      ? encodeEmailTarget({ ...emailTarget.value, username: smtp.value ? emailTarget.value.username : '' })
      : draft.value.target.trim(),
    enabled: draft.value.enabled,
  }
  if (secret.value) body.secret = secret.value
  return perform(async (signal) => {
    const { channel } = previous
      ? await notificationsApi.updateChannel(previous.id, { ...body, ...(draft.value.clearSecret ? { clearSecret: true } : {}) }, signal)
      : await notificationsApi.createChannel(body, signal)
    if (signal.aborted) return
    emit('saved', channel)
    notify.success(t('notifications.channelSaved'))
    open.value = false
  })
}
</script>

<template>
  <UiDialog
    v-model="open"
    class="channel-dialog"
    :label="title"
    :busy="busy"
  >
    <UiSubheading>{{ title }}</UiSubheading>
    <UiForm @submit.prevent="save">
      <UiInput
        :id="field + '-name'"
        v-model="draft.name"
        :label="t('notifications.channelName')"
        maxlength="80"
        :disabled="busy"
        required
      />
      <UiChoiceDropdown
        v-model="draft.kind"
        :label="t('notifications.channelKind')"
        :options="kinds"
        :disabled="busy"
      />
      <UiInput
        :id="field + '-endpoint'"
        v-model="draft.endpoint"
        :label="t(endpointLabels[draft.kind] ?? 'notifications.endpoint')"
        :type="smtp ? 'text' : 'url'"
        autocomplete="off"
        :placeholder="smtp ? 'smtp.example.com:587' : defaultEndpoints[draft.kind]"
        :required="!defaultEndpoints[draft.kind]"
        :aria-invalid="!!draft.endpoint.trim() && !endpoint || undefined"
        :aria-describedby="draft.endpoint.trim() && !endpoint ? field + '-endpoint-help' : undefined"
        :disabled="busy"
      />
      <UiInline v-if="draft.endpoint.trim() && !endpoint" :id="field + '-endpoint-help'" class="channel-help">
        {{ t(smtp ? 'notifications.invalidSmtpEndpoint' : 'notifications.invalidEndpoint') }}
      </UiInline>
      <template v-if="email">
        <template v-for="{ key, label } in addressFields" :key="key">
          <UiInput
            :id="field + '-' + key"
            v-model="emailTarget[key]"
            :label="t(label)"
            :aria-invalid="!!emailTarget[key].trim() && !isEmailAddress(emailTarget[key]) || undefined"
            :aria-describedby="emailTarget[key].trim() && !isEmailAddress(emailTarget[key]) ? field + '-' + key + '-help' : undefined"
            type="email"
            autocomplete="off"
            maxlength="254"
            :disabled="busy"
            required
          />
          <UiInline
            v-if="emailTarget[key].trim() && !isEmailAddress(emailTarget[key])"
            :id="field + '-' + key + '-help'"
            class="channel-help"
          >
            {{ t('notifications.emailInvalidAddress') }}
          </UiInline>
        </template>
        <UiInput
          v-if="smtp"
          :id="field + '-username'"
          v-model="emailTarget.username"
          :label="t('notifications.smtpUsername')"
          :placeholder="emailTarget.from || undefined"
          autocomplete="off"
          :disabled="busy"
        />
      </template>
      <UiInput
        v-else
        :id="field + '-target'"
        v-model="draft.target"
        :label="t(telegram ? 'notifications.telegramTarget' : 'notifications.target')"
        :required="telegram"
        :disabled="busy"
      />
      <UiInput
        :id="field + '-secret'"
        v-model="draft.secret"
        :label="t(secretLabels[draft.kind] ?? 'notifications.secret')"
        :required="needsSecret"
        :aria-describedby="replacesSecret ? field + '-secret-help' : undefined"
        type="password"
        autocomplete="new-password"
        :placeholder="secretPlaceholder"
        :disabled="busy || draft.clearSecret"
      />
      <UiInline v-if="replacesSecret" :id="field + '-secret-help'" class="channel-help">
        {{ t('notifications.replaceSecret') }}
      </UiInline>
      <UiSwitch
        v-if="canClearSecret"
        v-model="draft.clearSecret"
        :label="t('notifications.clearSecret')"
        :disabled="busy"
      />
      <UiSwitch v-model="draft.enabled" :label="t('notifications.channelEnabled')" :disabled="busy" />
      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :disabled="busy || !valid">{{ t('settings.save') }}</UiButton>
      </UiBox>
    </UiForm>
  </UiDialog>
</template>

<style lang="less" scoped>
.ui-dialog.channel-dialog { width: min(32rem, calc(100% - 2rem)); }
.channel-help { color: var(--muted); font-size: 0.875rem; }
</style>
