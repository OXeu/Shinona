<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'

import { notificationsApi } from '../notifications/notificationsApi'
import type { NotificationChannel, NotificationChannelInput } from '../notifications/notificationsApi'
import { channelKindLabels } from '../notifications/presentation'
import { t } from '../../shared/i18n'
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
const title = computed(() => t(previous ? 'notifications.editChannel' : 'notifications.addChannel'))
const kinds = computed(() => Object.entries(channelKindLabels).map(([value, key]) => ({ value, label: t(key) })))
const telegram = computed(() => draft.value.kind === 'telegram')
const endpoint = computed(() => parseEndpoint(draft.value.endpoint, telegram.value))
const destinationChanged = computed(() => !!previous && (draft.value.kind !== previous.kind ||
  endpoint.value !== parseEndpoint(previous.endpoint, previous.kind === 'telegram')))
const replacesSecret = computed(() => !!previous?.hasSecret && destinationChanged.value)
const needsSecret = computed(() => replacesSecret.value || (telegram.value && !previous?.hasSecret))
const secretPlaceholder = computed(() => previous?.hasSecret && !needsSecret.value
  ? t('notifications.secretStored')
  : undefined)
const canClearSecret = computed(() => !!previous?.hasSecret && !telegram.value && !destinationChanged.value)
const valid = computed(() => {
  const name = draft.value.name.trim()
  const secret = draft.value.secret.trim()
  if (!name || Array.from(name).length > 80 || !endpoint.value || (needsSecret.value && !secret)) return false
  return !telegram.value || (!!draft.value.target.trim() && (!secret || /^[A-Za-z0-9:_-]+$/u.test(secret)))
})

function parseEndpoint(value: string, telegram: boolean) {
  const raw = value.trim() || (telegram ? 'https://api.telegram.org' : '')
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
    target: draft.value.target.trim(),
    enabled: draft.value.enabled,
  }
  if (draft.value.secret.trim()) body.secret = draft.value.secret.trim()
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
        :label="t('notifications.endpoint')"
        type="url"
        autocomplete="off"
        :placeholder="telegram ? 'https://api.telegram.org' : undefined"
        :required="!telegram"
        :aria-invalid="!!draft.endpoint.trim() && !endpoint || undefined"
        :aria-describedby="draft.endpoint.trim() && !endpoint ? field + '-endpoint-help' : undefined"
        :disabled="busy"
      />
      <UiInline v-if="draft.endpoint.trim() && !endpoint" :id="field + '-endpoint-help'" class="channel-help">
        {{ t('notifications.invalidEndpoint') }}
      </UiInline>
      <UiInput
        :id="field + '-target'"
        v-model="draft.target"
        :label="t(telegram ? 'notifications.telegramTarget' : 'notifications.target')"
        :required="telegram"
        :disabled="busy"
      />
      <UiInput
        :id="field + '-secret'"
        v-model="draft.secret"
        :label="t(telegram ? 'notifications.telegramSecret' : 'notifications.secret')"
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
