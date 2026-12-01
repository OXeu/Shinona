<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'

import { t } from '../../shared/i18n'
import { formatTime } from '../../shared/time'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiMoreMenu from '../../shared/ui/UiMoreMenu.vue'
import UiTip from '../../shared/ui/UiTip.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiSubheading } from '../../shared/ui/elements'
import PinAgentCredential from './PinAgentCredential.vue'
import PinAgentWebhookFormDialog from './PinAgentWebhookFormDialog.vue'
import { pinAgentApi } from './pinAgentApi'
import type { PinAgent, PinWebhook } from './pinAgentApi'
import { webhookSecretLabels } from './presentation'
import type { IssuedWebhook } from './presentation'
import { usePinAgentDialog } from './usePinAgentDialog'

const props = defineProps<{ agent: PinAgent }>()
const open = defineModel<boolean>({ required: true })
const { busy, perform } = usePinAgentDialog('pinAgents.webhooks.actionFailed')
const enabled = computed(() => props.agent.enabledPlugins?.includes('webhook') ?? false)
const webhooks = ref<PinWebhook[]>([])
const editing = ref<PinWebhook>()
const removing = ref<PinWebhook>()
const formOpen = ref(false)
const confirmOpen = ref(false)
const loaded = ref(false)
const issued = ref<IssuedWebhook>()

function load() {
  void perform(async (signal) => {
    const { webhooks: entries } = await pinAgentApi.listWebhooks(props.agent.id, signal)
    if (signal.aborted) return
    webhooks.value = entries
    loaded.value = true
  })
}

function openForm(webhook?: PinWebhook) {
  editing.value = webhook
  formOpen.value = true
}

function replace(webhook: PinWebhook) {
  webhooks.value = webhooks.value.map(entry => entry.id === webhook.id ? webhook : entry)
}

function created(result: IssuedWebhook) {
  formOpen.value = false
  webhooks.value = [result.webhook, ...webhooks.value]
  issued.value = result
}

function updated(webhook: PinWebhook) {
  formOpen.value = false
  replace(webhook)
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
    if (issued.value?.webhook.id === target.id) issued.value = undefined
    confirmOpen.value = false
  })
}

watch(open, (opening) => {
  if (opening) return
  formOpen.value = false
  confirmOpen.value = false
})
onMounted(load)
</script>

<template>
  <UiDialog
    v-model="open"
    class="pin-dialog"
    :label="t('pinAgents.webhooks.title')"
    :busy="busy || formOpen || confirmOpen"
  >
    <UiSubheading>{{ t('pinAgents.webhooks.title') }}</UiSubheading>
    <UiBox class="pin-dialog-body">
      <UiTip v-if="!enabled" tone="info" icon="information-line">{{ t('pinAgents.webhooks.enableHint') }}</UiTip>
      <UiTip v-if="issued" tone="warning" icon="information-line">
        <UiInline>{{ t('pinAgents.webhooks.credentialsOnce') }}</UiInline>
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
      </UiTip>

      <UiButton
        class="secondary-button pin-dialog-action"
        :disabled="!enabled || busy"
        @click="openForm()"
      >
        <UiIcon name="add-line" /> {{ t('pinAgents.webhooks.create') }}
      </UiButton>
      <UiList v-if="webhooks.length" class="pin-records">
        <UiListItem
          v-for="hook in webhooks"
          :key="hook.id"
          class="pin-record"
        >
          <UiBox class="pin-record-body">
            <UiInline class="pin-record-name">{{ hook.name }}</UiInline>
            <UiInline class="pin-help">{{ t(webhookSecretLabels[hook.secretMode]) }}</UiInline>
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
          <UiMoreMenu
            :label="t('pinAgents.actionsFor', { name: hook.name })"
            boundary=".pin-dialog"
            :disabled="busy"
          >
            <template #default="{ close }">
              <UiButton
                class="menu-item"
                @click="close(true);
                        openForm(hook)"
              >
                <UiIcon name="edit-line" /> {{ t('common.edit') }}
              </UiButton>
              <UiButton
                class="menu-item"
                @click="close(true);
                        rotate(hook)"
              >
                <UiIcon name="refresh-line" /> {{ t('pinAgents.webhooks.rotate') }}
              </UiButton>
              <UiButton
                class="menu-item danger"
                @click="close(true);
                        askDelete(hook)"
              >
                <UiIcon name="delete-bin-line" /> {{ t('pinAgents.webhooks.delete') }}
              </UiButton>
            </template>
          </UiMoreMenu>
        </UiListItem>
      </UiList>
      <UiInline v-else-if="loaded" class="pin-help">{{ t('pinAgents.webhooks.empty') }}</UiInline>
      <UiButton v-else-if="!busy" class="secondary-button pin-dialog-action" @click="load">
        {{ t('common.retry') }}
      </UiButton>

      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.close') }}</UiButton>
      </UiBox>
    </UiBox>
  </UiDialog>
  <PinAgentWebhookFormDialog
    v-model="formOpen"
    :agent-id="agent.id"
    :enabled="enabled"
    :webhook="editing"
    @created="created"
    @updated="updated"
  />
  <UiDialog v-model="confirmOpen" :label="t('pinAgents.webhooks.delete')" :busy="busy">
    <UiSubheading>{{ t('pinAgents.webhooks.delete') }}</UiSubheading>
    <UiBox class="dialog-message">{{ t('pinAgents.webhooks.deleteConfirm', { name: removing?.name ?? '' }) }}</UiBox>
    <UiBox class="form-actions">
      <UiButton class="secondary-button" :disabled="busy" @click="confirmOpen = false">{{ t('common.cancel') }}</UiButton>
      <UiButton :disabled="busy" @click="remove">{{ t('pinAgents.webhooks.delete') }}</UiButton>
    </UiBox>
  </UiDialog>
</template>
