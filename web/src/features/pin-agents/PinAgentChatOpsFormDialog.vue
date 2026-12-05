<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import UiTextarea from '../../shared/ui/UiTextarea.vue'
import { UiBox, UiButton, UiForm, UiInline, UiSection, UiSubheading } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { channelKindLabels } from '../notifications/presentation'
import { parseChatOpsIds } from './chatOpsForm'
import { pinAgentChatOpsApi } from './pinAgentChatOpsApi'
import type { ChatOpsChannel } from './pinAgentChatOpsApi'
import { chatOpsPermissionLabels, chatOpsTransportLabels } from './presentation'

const props = defineProps<{ agentId: string; longPollEnabled: boolean; channel?: ChatOpsChannel }>()
const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ saved: [result: { channel: ChatOpsChannel; callbackUrl?: string }] }>()
const { busy, perform } = useAsyncAction('pinAgents.chatops.actionFailed')
const previous = props.channel
const field = useId()
const draft = ref({
  name: previous?.name ?? '',
  provider: previous?.provider ?? 'telegram',
  transportMode: previous?.transportMode ?? 'webhook',
  botToken: '',
  signingSecret: '',
  clearSigningSecret: false,
  appId: previous?.appId ?? '',
  allowedUsers: previous?.allowedUsers?.join('\n') ?? '',
  allowedChats: previous?.allowedChats?.join('\n') ?? '',
  adminUsers: previous?.adminUsers?.join('\n') ?? '',
  permissionOverride: previous?.permissionOverride ?? 'READ_ONLY',
  enabled: previous?.enabled ?? true,
})
const idFields = [
  { key: 'allowedUsers', label: 'pinAgents.chatops.allowedUsers' },
  { key: 'allowedChats', label: 'pinAgents.chatops.allowedChats' },
  { key: 'adminUsers', label: 'pinAgents.chatops.adminUsers' },
] as const
const providers = ['telegram', 'feishu', 'slack'] as const
const providerChoices = computed(() => providers.map(value => ({ value, label: t(channelKindLabels[value]) })))
const permissionChoices = computed(() =>
  Object.entries(chatOpsPermissionLabels).map(([value, key]) => ({ value, label: t(key) })))
const title = computed(() => t(previous ? 'pinAgents.chatops.edit' : 'pinAgents.chatops.create'))
const isTelegram = computed(() => draft.value.provider === 'telegram')
const isFeishu = computed(() => draft.value.provider === 'feishu')
const transportChoices = computed(() => Object.entries(chatOpsTransportLabels)
  .filter(([value]) => value === 'webhook' || isTelegram.value)
  .map(([value, key]) => ({ value, label: t(key) })))
const providerChanged = computed(() => previous !== undefined && draft.value.provider !== previous.provider)
const needsToken = computed(() => !previous?.hasBotToken || providerChanged.value)
const canClearSigningSecret = computed(() => !!previous?.hasSigningSecret && !providerChanged.value)
const valid = computed(() => {
  const { name, botToken, appId, transportMode } = draft.value
  const canPoll = props.longPollEnabled || previous?.transportMode === 'long_poll'
  return !!name.trim() && Array.from(name.trim()).length <= 191
    && (!needsToken.value || !!botToken.trim()) && (!isFeishu.value || !!appId.trim())
    && (transportMode !== 'long_poll' || canPoll)
})

watch(() => draft.value.provider, () => {
  if (!isTelegram.value) draft.value.transportMode = 'webhook'
  draft.value.clearSigningSecret = false
  draft.value.signingSecret = ''
  draft.value.botToken = ''
})

watch(() => draft.value.clearSigningSecret, (clear) => {
  if (clear) draft.value.signingSecret = ''
})

function save() {
  if (!valid.value) return
  const values = draft.value
  const botToken = values.botToken.trim()
  const signingSecret = values.signingSecret.trim()
  const body = {
    name: values.name.trim(),
    provider: values.provider,
    transportMode: values.transportMode,
    ...(signingSecret ? { signingSecret } : {}),
    appId: isFeishu.value ? values.appId.trim() : '',
    allowedUsers: parseChatOpsIds(values.allowedUsers),
    allowedChats: parseChatOpsIds(values.allowedChats),
    adminUsers: parseChatOpsIds(values.adminUsers),
    permissionOverride: values.permissionOverride,
    enabled: values.enabled,
  }
  const clearSigningSecret = values.clearSigningSecret
    || (providerChanged.value && previous?.hasSigningSecret && !signingSecret)
  return perform(async (signal) => {
    const result = previous
      ? await pinAgentChatOpsApi.update(props.agentId, previous.id, {
        ...body, ...(botToken ? { botToken } : {}), ...(clearSigningSecret ? { clearSigningSecret: true } : {}),
      }, signal)
      : await pinAgentChatOpsApi.create(props.agentId, { ...body, botToken }, signal)
    if (!signal.aborted) emit('saved', result)
  })
}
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
          :label="t('pinAgents.chatops.name')"
          maxlength="191"
          :disabled="busy"
          autofocus
          required
        />
        <UiBox class="pin-dialog-grid">
          <UiChoiceDropdown
            v-model="draft.provider"
            :label="t('pinAgents.chatops.provider')"
            :options="providerChoices"
            :disabled="busy"
            boundary=".drawer-panel"
          />
          <UiBox class="field-group">
            <UiChoiceDropdown
              v-model="draft.transportMode"
              :label="t('pinAgents.chatops.transport')"
              :options="transportChoices"
              :disabled="busy || !isTelegram"
              boundary=".drawer-panel"
            />
            <UiInline v-if="isTelegram && !longPollEnabled" class="field-help">
              {{ t('pinAgents.chatops.pollDisabled') }}
            </UiInline>
          </UiBox>
        </UiBox>
        <UiBox class="pin-dialog-section">
          <UiInput
            v-if="isFeishu"
            :id="field + '-app-id'"
            v-model="draft.appId"
            :label="t('pinAgents.chatops.appId')"
            :disabled="busy"
            autocomplete="off"
            required
          />
          <UiInput
            :id="field + '-token'"
            v-model="draft.botToken"
            :label="t(isFeishu ? 'pinAgents.chatops.appSecret' : 'pinAgents.chatops.botToken')"
            :placeholder="needsToken ? undefined : t('notifications.secretStored')"
            :disabled="busy"
            :required="needsToken"
            type="password"
            autocomplete="new-password"
          />
          <UiInput
            :id="field + '-signing-secret'"
            v-model="draft.signingSecret"
            :label="t('pinAgents.chatops.signingSecret')"
            :placeholder="canClearSigningSecret && !draft.clearSigningSecret ? t('notifications.secretStored') : undefined"
            :disabled="busy || draft.clearSigningSecret"
            type="password"
            autocomplete="new-password"
          />
          <UiSwitch
            v-if="canClearSigningSecret"
            v-model="draft.clearSigningSecret"
            :label="t('pinAgents.chatops.clearSigningSecret')"
            :disabled="busy"
          />
        </UiBox>
        <UiSection class="pin-dialog-section" :aria-labelledby="field + '-permission'">
          <UiSubheading :id="field + '-permission'" class="pin-section-label">{{ t('composer.permission') }}</UiSubheading>
          <UiBox class="field-group">
            <UiInline :id="field + '-id-help'" class="field-help">{{ t('pinAgents.chatops.idsHelp') }}</UiInline>
            <UiBox class="pin-dialog-grid">
              <UiBox
                v-for="{ key, label } in idFields"
                :key="key"
                :class="{ 'pin-dialog-grid-wide': key === 'adminUsers' }"
              >
                <UiTextarea
                  :id="field + '-' + key"
                  v-model="draft[key]"
                  :label="t(label)"
                  :aria-describedby="field + '-id-help'"
                  :disabled="busy"
                  rows="2"
                  spellcheck="false"
                />
              </UiBox>
            </UiBox>
          </UiBox>
          <UiChoiceDropdown
            v-model="draft.permissionOverride"
            :label="t('pinAgents.chatops.permission')"
            :options="permissionChoices"
            :disabled="busy"
            boundary=".drawer-panel"
          />
        </UiSection>
        <UiBox class="pin-dialog-section">
          <UiSwitch v-model="draft.enabled" :label="t('pinAgents.chatops.enabled')" :disabled="busy" />
        </UiBox>
      </UiBox>
    </UiForm>
    <template #footer>
      <UiBox class="pin-drawer-footer">
        <UiButton class="outline-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :form="field + '-form'" :disabled="busy || !valid">{{ t('pinAgents.save') }}</UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
</template>
