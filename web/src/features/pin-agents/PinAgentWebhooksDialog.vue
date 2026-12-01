<script setup lang="ts">
import { computed, onMounted, ref, useId } from 'vue'

import { t } from '../../shared/i18n'
import { formatTime } from '../../shared/time'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import { UiBox, UiButton, UiForm, UiInline, UiList, UiListItem, UiSubheading } from '../../shared/ui/elements'
import PinAgentCredential from './PinAgentCredential.vue'
import { pinAgentApi } from './pinAgentApi'
import type { PinAgent, PinWebhook } from './pinAgentApi'
import { usePinAgentDialog } from './usePinAgentDialog'

const props = defineProps<{ agent: PinAgent }>()
const open = defineModel<boolean>({ required: true })
const field = useId()
const { busy, perform } = usePinAgentDialog('pinAgents.webhooks.actionFailed')
const enabled = computed(() => props.agent.enabledPlugins?.includes('webhook'))
const webhooks = ref<PinWebhook[]>([])
const name = ref('')
const timeout = ref('3600')
const maxCalls = ref('1')
const secretMode = ref('none')
const editing = ref<PinWebhook>()
const removing = ref<PinWebhook>()
const confirmOpen = ref(false)
const loaded = ref(false)
const issued = ref<Awaited<ReturnType<typeof pinAgentApi.createWebhook>>>()
const secretModes = {
  none: 'pinAgents.webhooks.secretModeNone',
  bearer: 'pinAgents.webhooks.secretModeBearer',
  hmac: 'pinAgents.webhooks.secretModeHmac',
} as const
const secretChoices = computed(() => Object.entries(secretModes).map(([value, label]) => ({ value, label: t(label) })))
const formTitle = computed(() => t(editing.value ? 'pinAgents.webhooks.edit' : 'pinAgents.webhooks.create'))
const valid = computed(() => !!name.value.trim() && [timeout.value, maxCalls.value].every(value =>
  String(value).trim() !== '' && Number.isSafeInteger(Number(value)) && Number(value) >= 0))

function load() {
  void perform(async (signal) => {
    const { webhooks: entries } = await pinAgentApi.listWebhooks(props.agent.id, signal)
    if (signal.aborted) return
    webhooks.value = entries ?? []
    loaded.value = true
  })
}

function edit(webhook?: PinWebhook) {
  editing.value = webhook
  name.value = webhook?.name ?? ''
  timeout.value = String(webhook?.timeoutSeconds ?? 3600)
  maxCalls.value = String(webhook?.maxCalls ?? 1)
  secretMode.value = webhook?.secretMode ?? 'none'
}

function replace(webhook: PinWebhook) {
  webhooks.value = webhooks.value.map(entry => entry.id === webhook.id ? webhook : entry)
}

function save() {
  const previous = editing.value
  if (!valid.value || (!enabled.value && !previous)) return
  const body = { name: name.value.trim(), timeoutSeconds: Number(timeout.value), maxCalls: Number(maxCalls.value) }
  void perform(async (signal) => {
    if (previous) {
      const changes = {
        ...(body.name === previous.name ? {} : { name: body.name }),
        ...(body.timeoutSeconds === previous.timeoutSeconds ? {} : { timeoutSeconds: body.timeoutSeconds }),
        ...(body.maxCalls === previous.maxCalls ? {} : { maxCalls: body.maxCalls }),
      }
      if (!Object.keys(changes).length) {
        edit()
        return
      }
      const result = await pinAgentApi.updateWebhook(props.agent.id, previous.id, changes, signal)
      if (signal.aborted) return
      replace(result.webhook)
    } else {
      const mode = secretMode.value as PinWebhook['secretMode']
      const result = await pinAgentApi.createWebhook(props.agent.id, { ...body, secretMode: mode }, signal)
      if (signal.aborted) return
      issued.value = result
      webhooks.value = [result.webhook, ...webhooks.value]
    }
    edit()
  })
}

function rotate(webhook: PinWebhook) {
  void perform(async (signal) => {
    const result = await pinAgentApi.rotateWebhook(props.agent.id, webhook.id, signal)
    if (signal.aborted) return
    issued.value = result
    replace(result.webhook)
  })
}

function askDelete(webhook: PinWebhook) {
  removing.value = webhook
  confirmOpen.value = true
}

function remove() {
  const target = removing.value
  if (!target) return
  void perform(async (signal) => {
    await pinAgentApi.removeWebhook(props.agent.id, target.id, signal)
    if (signal.aborted) return
    webhooks.value = webhooks.value.filter(({ id }) => id !== target.id)
    if (editing.value?.id === target.id) edit()
    if (issued.value?.webhook.id === target.id) issued.value = undefined
    confirmOpen.value = false
  })
}

onMounted(load)
</script>

<template>
  <UiDialog
    v-model="open"
    class="pin-dialog"
    :label="t('pinAgents.webhooks.title')"
    :busy="busy"
  >
    <UiSubheading>{{ t('pinAgents.webhooks.title') }}</UiSubheading>
    <UiBox class="pin-dialog-body">
      <UiInline v-if="!enabled" class="pin-help">{{ t('pinAgents.webhooks.enableHint') }}</UiInline>
      <UiBox v-if="issued" class="pin-issued">
        <UiInline class="pin-help">{{ t('pinAgents.webhooks.credentialsOnce') }}</UiInline>
        <PinAgentCredential
          :label="t('pinAgents.webhooks.url')"
          :value="issued.url"
          :copy-label="t('pinAgents.webhooks.copyUrl')"
        />
        <PinAgentCredential
          v-if="issued.secret"
          :label="t('pinAgents.webhooks.secret')"
          :value="issued.secret"
          :copy-label="t('pinAgents.webhooks.copySecret')"
        />
      </UiBox>

      <UiList v-if="webhooks.length" class="pin-records">
        <UiListItem
          v-for="hook in webhooks"
          :key="hook.id"
          class="pin-record"
        >
          <UiBox class="pin-record-body">
            <UiInline class="pin-record-name">{{ hook.name }}</UiInline>
            <UiInline class="pin-help">{{ t(secretModes[hook.secretMode]) }}</UiInline>
            <UiInline class="pin-help">
              {{ hook.maxCalls
                ? t('pinAgents.webhooks.callsRatio', { count: hook.callCount, max: hook.maxCalls })
                : t('pinAgents.webhooks.callsUnlimited', { count: hook.callCount }) }}
            </UiInline>
            <UiInline class="pin-help">
              {{ hook.expiresAt
                ? t('pinAgents.webhooks.expiresAt', { time: formatTime(hook.expiresAt) })
                : t('pinAgents.webhooks.neverExpires') }}
            </UiInline>
          </UiBox>
          <UiBox class="pin-record-actions">
            <UiIconButton
              icon="edit-line"
              :label="t('common.edit')"
              :disabled="busy"
              @click="edit(hook)"
            />
            <UiIconButton
              icon="refresh-line"
              :label="t('pinAgents.webhooks.rotate')"
              :disabled="busy"
              @click="rotate(hook)"
            />
            <UiIconButton
              icon="delete-bin-line"
              :label="t('pinAgents.webhooks.delete')"
              :disabled="busy"
              @click="askDelete(hook)"
            />
          </UiBox>
        </UiListItem>
      </UiList>
      <UiInline v-else-if="loaded" class="pin-help">{{ t('pinAgents.webhooks.empty') }}</UiInline>
      <UiButton
        v-else-if="!busy"
        class="secondary-button"
        @click="load"
      >
        {{ t('common.retry') }}
      </UiButton>

      <UiForm v-if="enabled || editing" @submit.prevent="save">
        <UiSubheading>{{ formTitle }}</UiSubheading>
        <UiInput
          :id="field + '-name'"
          v-model="name"
          :label="t('pinAgents.webhooks.name')"
          :disabled="busy"
          required
        />
        <UiBox class="pin-form-grid">
          <UiBox class="pin-record-body">
            <UiInput
              :id="field + '-timeout'"
              v-model="timeout"
              :label="t('pinAgents.webhooks.timeoutSeconds')"
              :aria-describedby="field + '-timeout-help'"
              type="number"
              min="0"
              :disabled="busy"
            />
            <UiInline :id="field + '-timeout-help'" class="pin-help">{{ t('pinAgents.webhooks.timeoutHelp') }}</UiInline>
          </UiBox>
          <UiBox class="pin-record-body">
            <UiInput
              :id="field + '-calls'"
              v-model="maxCalls"
              :label="t('pinAgents.webhooks.maxCalls')"
              :aria-describedby="field + '-calls-help'"
              type="number"
              min="0"
              :disabled="busy"
            />
            <UiInline :id="field + '-calls-help'" class="pin-help">{{ t('pinAgents.webhooks.maxCallsHelp') }}</UiInline>
          </UiBox>
        </UiBox>
        <UiChoiceDropdown
          v-if="!editing"
          v-model="secretMode"
          :label="t('pinAgents.webhooks.secretMode')"
          :options="secretChoices"
          :disabled="busy"
        />
        <UiBox class="form-actions">
          <UiButton
            v-if="editing"
            class="secondary-button"
            :disabled="busy"
            @click="edit()"
          >
            {{ t('common.cancel') }}
          </UiButton>
          <UiButton type="submit" :disabled="busy || !valid">
            {{ editing ? t('pinAgents.save') : formTitle }}
          </UiButton>
        </UiBox>
      </UiForm>
      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.close') }}</UiButton>
      </UiBox>
    </UiBox>
  </UiDialog>
  <UiDialog v-model="confirmOpen" :label="t('pinAgents.webhooks.delete')" :busy="busy">
    <UiSubheading>{{ t('pinAgents.webhooks.delete') }}</UiSubheading>
    <UiBox class="dialog-message">{{ t('pinAgents.webhooks.deleteConfirm', { name: removing?.name ?? '' }) }}</UiBox>
    <UiBox class="form-actions">
      <UiButton class="secondary-button" :disabled="busy" @click="confirmOpen = false">{{ t('common.cancel') }}</UiButton>
      <UiButton :disabled="busy" @click="remove">{{ t('pinAgents.webhooks.delete') }}</UiButton>
    </UiBox>
  </UiDialog>
</template>
