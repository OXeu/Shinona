<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { formatTime } from '../../shared/time'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiMoreMenu from '../../shared/ui/UiMoreMenu.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import UiTip from '../../shared/ui/UiTip.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem } from '../../shared/ui/elements'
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
  <UiSideDrawer
    v-model="open"
    :title="t('pinAgents.chatops.title')"
    :busy="busy || formOpen || confirmOpen"
  >
    <template #header>
      <UiIconButton
        icon="refresh-line"
        :label="t('common.refresh')"
        :disabled="busy"
        @click="load"
      />
    </template>
    <UiBox class="pin-dialog-body">
      <UiTip v-if="issued" tone="warning" icon="information-line">
        <UiInline>{{ t('pinAgents.chatops.credentialsOnce', { name: issued.channel.name }) }}</UiInline>
        <PinAgentCredential
          :label="t('pinAgents.chatops.callbackUrl')"
          :value="issued.callbackUrl"
          :copy-label="t('pinAgents.chatops.copyUrl')"
        />
      </UiTip>
      <UiBox class="pin-drawer-toolbar">
        <UiButton class="outline-button pin-dialog-action" :disabled="busy || !channels" @click="add">
          <UiIcon name="add-line" /> {{ t('pinAgents.chatops.create') }}
        </UiButton>
      </UiBox>
      <UiList v-if="channels?.length" class="pin-records">
        <UiListItem v-for="entry in channels" :key="entry.id" class="pin-record chatops-record">
          <UiBox class="pin-record-header">
            <UiBox class="pin-record-title">
              <UiInline class="pin-record-name">{{ entry.name }}</UiInline>
              <UiInline class="ui-badge" data-tone="info">{{ t(channelKindLabels[entry.provider]) }}</UiInline>
              <UiInline class="ui-badge" data-tone="muted">{{ t(chatOpsTransportLabels[entry.transportMode]) }}</UiInline>
            </UiBox>
            <UiBox class="pin-record-actions">
              <UiSwitch
                bare
                :model-value="entry.enabled"
                :label="t('notifications.enabledFor', { name: entry.name })"
                :disabled="busy"
                @update:model-value="toggle(entry, $event)"
              />
              <UiMoreMenu :label="t('pinAgents.actionsFor', { name: entry.name })" boundary=".drawer-panel" :disabled="busy">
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
          </UiBox>
          <UiBox class="pin-record-meta">
            <UiInline class="ui-badge" :data-tone="entry.permissionOverride === 'WORKSPACE' ? 'warning' : 'success'">
              {{ t(chatOpsPermissionLabels[entry.permissionOverride]) }}
            </UiInline>
            <UiInline class="pin-help">
              {{ entry.lastMessageAt
                ? t('pinAgents.chatops.lastMessage', { time: formatTime(entry.lastMessageAt) })
                : t('pinAgents.chatops.noMessages') }}
            </UiInline>
          </UiBox>
          <UiInline v-if="entry.lastError" class="field-error">
            {{ t('notifications.lastError', { error: entry.lastError }) }}
          </UiInline>
        </UiListItem>
      </UiList>
      <UiBox v-else-if="channels" class="pin-dialog-empty">
        <UiIcon name="chat-1-line" />
        <UiInline>{{ t('pinAgents.chatops.empty') }}</UiInline>
      </UiBox>
      <UiBox v-else-if="busy" class="pin-dialog-loading">
        <UiSpinner />
      </UiBox>
      <UiButton v-else class="outline-button pin-dialog-action" @click="load">{{ t('common.retry') }}</UiButton>
    </UiBox>
    <template #footer>
      <UiBox class="pin-drawer-footer">
        <UiButton class="outline-button" :disabled="busy" @click="open = false">{{ t('common.close') }}</UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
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
