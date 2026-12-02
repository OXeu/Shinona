<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { formatTime } from '../../shared/time'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiMoreMenu from '../../shared/ui/UiMoreMenu.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import UiTip from '../../shared/ui/UiTip.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiSubheading } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { channelKindLabels } from '../notifications/presentation'
import PinAgentChatOpsFormDialog from './PinAgentChatOpsFormDialog.vue'
import PinAgentCredential from './PinAgentCredential.vue'
import { pinAgentChatOpsApi } from './pinAgentChatOpsApi'
import type { ChatOpsChannel, IssuedChatOps } from './pinAgentChatOpsApi'
import { chatOpsPermissionLabels, chatOpsTransportLabels } from './presentation'

const props = defineProps<{ agentId: string }>()
const open = defineModel<boolean>({ required: true })
const { busy, perform } = useAsyncAction('pinAgents.chatops.actionFailed')
const channels = ref<ChatOpsChannel[]>()
const longPollEnabled = ref(false)
const selected = ref<ChatOpsChannel>()
const formOpen = ref(false)
const confirmOpen = ref(false)
const destructiveAction = ref<'delete' | 'rotate'>('delete')
const issued = ref<IssuedChatOps>()
const confirmationTitle = computed(() => t(destructiveAction.value === 'delete' ? 'pinAgents.chatops.delete' : 'pinAgents.chatops.rotate'))
const confirmationMessage = computed(() => t(
  destructiveAction.value === 'delete' ? 'pinAgents.chatops.deleteConfirm' : 'pinAgents.chatops.rotateConfirm',
  { name: selected.value?.name ?? '' },
))

function load() {
  return perform(async (signal) => {
    const result = await pinAgentChatOpsApi.list(props.agentId, signal)
    if (signal.aborted) return
    channels.value = result.channels ?? []
    longPollEnabled.value = result.longPollEnabled
  }, 'pinAgents.chatops.loadFailed')
}

function add() {
  selected.value = undefined
  formOpen.value = true
}

function save(result: { channel: ChatOpsChannel; callbackUrl?: string }) {
  const { channel, callbackUrl } = result
  const list = [...(channels.value ?? [])]
  const index = list.findIndex(entry => entry.id === channel.id)
  if (index < 0) list.unshift(channel)
  else list[index] = channel
  channels.value = list
  if (callbackUrl) issued.value = { channel, callbackUrl }
  formOpen.value = false
  notify.success(t('pinAgents.chatops.saved'))
}

function toggle(entry: ChatOpsChannel, enabled: boolean) {
  return perform(async (signal) => {
    const result = await pinAgentChatOpsApi.update(props.agentId, entry.id, { enabled }, signal)
    if (!signal.aborted) save(result)
  })
}

function choose(action: 'edit' | 'delete' | 'rotate', entry: ChatOpsChannel, close: (restoreFocus: boolean) => void) {
  close(true)
  selected.value = entry
  if (action === 'edit') {
    formOpen.value = true
    return
  }
  destructiveAction.value = action
  confirmOpen.value = true
}

function confirm() {
  const id = selected.value?.id
  if (!id) return
  return perform(async (signal) => {
    if (destructiveAction.value === 'rotate') {
      const result = await pinAgentChatOpsApi.rotate(props.agentId, id, signal)
      if (!signal.aborted) save(result)
    } else {
      await pinAgentChatOpsApi.remove(props.agentId, id, signal)
      if (signal.aborted) return
      channels.value = channels.value?.filter(entry => entry.id !== id)
      if (issued.value?.channel.id === id) issued.value = undefined
      notify.success(t('pinAgents.chatops.deleted'))
    }
    confirmOpen.value = false
  })
}

onMounted(load)
</script>

<template>
  <UiDialog
    v-model="open"
    class="pin-dialog"
    :label="t('pinAgents.chatops.title')"
    :busy="busy || formOpen || confirmOpen"
  >
    <UiSubheading>{{ t('pinAgents.chatops.title') }}</UiSubheading>
    <UiBox class="pin-dialog-body">
      <UiTip v-if="issued" tone="warning" icon="information-line">
        <UiInline>{{ t('pinAgents.chatops.credentialsOnce', { name: issued.channel.name }) }}</UiInline>
        <PinAgentCredential
          :label="t('pinAgents.chatops.callbackUrl')"
          :value="issued.callbackUrl"
          :copy-label="t('pinAgents.chatops.copyUrl')"
        />
      </UiTip>
      <UiButton
        class="secondary-button pin-dialog-action"
        :disabled="busy || !channels"
        @click="add"
      >
        <UiIcon name="add-line" /> {{ t('pinAgents.chatops.create') }}
      </UiButton>
      <UiList v-if="channels?.length" class="pin-records">
        <UiListItem v-for="entry in channels" :key="entry.id" class="pin-record chatops-record">
          <UiBox class="pin-record-body">
            <UiInline class="pin-record-name">{{ entry.name }}</UiInline>
            <UiBox class="chatops-badges">
              <UiInline>{{ t(channelKindLabels[entry.provider]) }}</UiInline>
              <UiInline>{{ t(chatOpsTransportLabels[entry.transportMode]) }}</UiInline>
              <UiInline>{{ t(chatOpsPermissionLabels[entry.permissionOverride]) }}</UiInline>
            </UiBox>
            <UiInline class="pin-help">
              {{ entry.lastMessageAt
                ? t('pinAgents.chatops.lastMessage', { time: formatTime(entry.lastMessageAt) })
                : t('pinAgents.chatops.noMessages') }}
            </UiInline>
            <UiInline v-if="entry.lastError" class="pin-help chatops-error">
              {{ t('notifications.lastError', { error: entry.lastError }) }}
            </UiInline>
          </UiBox>
          <UiBox class="chatops-actions">
            <UiSwitch
              compact
              :model-value="entry.enabled"
              :label="t('notifications.enabledFor', { name: entry.name })"
              :disabled="busy"
              @update:model-value="toggle(entry, $event)"
            />
            <UiMoreMenu :label="t('pinAgents.actionsFor', { name: entry.name })" boundary=".pin-dialog" :disabled="busy">
              <template #default="{ close }">
                <UiButton class="menu-item" @click="choose('edit', entry, close)">
                  <UiIcon name="edit-line" /> {{ t('common.edit') }}
                </UiButton>
                <UiButton class="menu-item" @click="choose('rotate', entry, close)">
                  <UiIcon name="refresh-line" /> {{ t('pinAgents.chatops.rotate') }}
                </UiButton>
                <UiButton class="menu-item danger" @click="choose('delete', entry, close)">
                  <UiIcon name="delete-bin-line" /> {{ t('pinAgents.chatops.delete') }}
                </UiButton>
              </template>
            </UiMoreMenu>
          </UiBox>
        </UiListItem>
      </UiList>
      <UiInline v-else-if="channels" class="pin-help">{{ t('pinAgents.chatops.empty') }}</UiInline>
      <UiSpinner v-else-if="busy" />
      <UiButton v-else class="secondary-button pin-dialog-action" @click="load">{{ t('common.retry') }}</UiButton>
    </UiBox>
    <UiBox class="form-actions">
      <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.close') }}</UiButton>
    </UiBox>
  </UiDialog>
  <PinAgentChatOpsFormDialog
    v-if="formOpen"
    v-model="formOpen"
    :agent-id="agentId"
    :long-poll-enabled="longPollEnabled"
    :channel="selected"
    @saved="save"
  />
  <UiConfirmDialog
    v-model="confirmOpen"
    :title="confirmationTitle"
    :message="confirmationMessage"
    :busy="busy"
    @confirm="confirm"
  />
</template>

<style lang="less" scoped>
.chatops-record { flex-wrap: wrap; }
.chatops-badges, .chatops-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.chatops-badges > * {
  padding: 1px 7px;
  border-radius: var(--radius-full);
  background: var(--selection-bg);
  color: var(--muted);
  font-size: 0.75rem;
}
.chatops-actions { margin-inline-start: auto; }
.chatops-error { color: var(--danger); }
</style>
