<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import { UiBox, UiButton, UiForm, UiInline } from '../../shared/ui/elements'
import { pinAgentApi } from './pinAgentApi'
import type { PinWebhook } from './pinAgentApi'
import { webhookSecretLabels } from './presentation'
import type { IssuedWebhook } from './presentation'
import { useAsyncAction } from '../../shared/useAsyncAction'

const props = defineProps<{ agentId: string; enabled: boolean; webhook?: PinWebhook }>()
const emit = defineEmits<{ created: [issued: IssuedWebhook]; updated: [webhook: PinWebhook] }>()
const open = defineModel<boolean>({ required: true })
const field = useId()
const { busy, perform } = useAsyncAction('pinAgents.webhooks.actionFailed')
const name = ref('')
const timeout = ref('3600')
const maxCalls = ref('1')
const secretMode = ref('none')
const title = computed(() => t(props.webhook ? 'pinAgents.webhooks.edit' : 'pinAgents.webhooks.create'))
const secretChoices = computed(() => Object.entries(webhookSecretLabels).map(([value, label]) => ({ value, label: t(label) })))
const valid = computed(() => !!name.value.trim() && [timeout.value, maxCalls.value].every(value =>
  String(value).trim() !== '' && Number.isSafeInteger(Number(value)) && Number(value) >= 0))

watch(open, (opening) => {
  if (!opening) return
  const hook = props.webhook
  name.value = hook?.name ?? ''
  timeout.value = String(hook?.timeoutSeconds ?? 3600)
  maxCalls.value = String(hook?.maxCalls ?? 1)
  secretMode.value = hook?.secretMode ?? 'none'
})

function save() {
  const previous = props.webhook
  if (!valid.value || (!props.enabled && !previous)) return
  const body = { name: name.value.trim(), timeoutSeconds: Number(timeout.value), maxCalls: Number(maxCalls.value) }
  void perform(async (signal) => {
    if (!previous) {
      const mode = secretMode.value as PinWebhook['secretMode']
      const result = await pinAgentApi.createWebhook(props.agentId, { ...body, secretMode: mode }, signal)
      if (!signal.aborted) emit('created', result)
      return
    }
    const changes = {
      ...(body.name === previous.name ? {} : { name: body.name }),
      ...(body.timeoutSeconds === previous.timeoutSeconds ? {} : { timeoutSeconds: body.timeoutSeconds }),
      ...(body.maxCalls === previous.maxCalls ? {} : { maxCalls: body.maxCalls }),
    }
    if (!Object.keys(changes).length) {
      open.value = false
      return
    }
    const { webhook } = await pinAgentApi.updateWebhook(props.agentId, previous.id, changes, signal)
    if (!signal.aborted) emit('updated', webhook)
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
          v-model="name"
          :label="t('pinAgents.webhooks.name')"
          :disabled="busy"
          autofocus
          required
        />
        <UiBox class="pin-dialog-section pin-dialog-grid">
          <UiBox class="field-group">
            <UiInput
              :id="field + '-timeout'"
              v-model="timeout"
              :label="t('pinAgents.webhooks.timeoutSeconds')"
              :aria-describedby="field + '-timeout-help'"
              type="number"
              min="0"
              :disabled="busy"
            />
            <UiInline :id="field + '-timeout-help'" class="field-help">{{ t('pinAgents.webhooks.timeoutHelp') }}</UiInline>
          </UiBox>
          <UiBox class="field-group">
            <UiInput
              :id="field + '-calls'"
              v-model="maxCalls"
              :label="t('pinAgents.webhooks.maxCalls')"
              :aria-describedby="field + '-calls-help'"
              type="number"
              min="0"
              :disabled="busy"
            />
            <UiInline :id="field + '-calls-help'" class="field-help">{{ t('pinAgents.webhooks.maxCallsHelp') }}</UiInline>
          </UiBox>
        </UiBox>
        <UiBox v-if="!webhook" class="pin-dialog-section">
          <UiChoiceDropdown
            v-model="secretMode"
            :label="t('pinAgents.webhooks.secretMode')"
            :options="secretChoices"
            :disabled="busy"
            boundary=".drawer-panel"
          />
        </UiBox>
      </UiBox>
    </UiForm>
    <template #footer>
      <UiBox class="pin-drawer-footer">
        <UiButton class="outline-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :form="field + '-form'" :disabled="busy || !valid || (!enabled && !webhook)">
          {{ webhook ? t('pinAgents.save') : title }}
        </UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
</template>
