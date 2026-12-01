<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiMoreMenu from '../../shared/ui/UiMoreMenu.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import UiTip from '../../shared/ui/UiTip.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiSection, UiSubheading } from '../../shared/ui/elements'
import PinAgentCredential from './PinAgentCredential.vue'
import PinAgentPeerFormDialog from './PinAgentPeerFormDialog.vue'
import { pinAgentApi } from './pinAgentApi'
import type { A2APeer, A2ATarget, PinAgent } from './pinAgentApi'
import { usePinAgentStore } from './pinAgentStore'
import { usePinAgentDialog } from './usePinAgentDialog'

const props = defineProps<{ agent: PinAgent }>()
const open = defineModel<boolean>({ required: true })
const store = usePinAgentStore()
const { busy, perform } = usePinAgentDialog('pinAgents.a2a.actionFailed')
const enabled = computed(() => props.agent.enabledPlugins?.includes('a2a'))
const peers = ref<A2APeer[]>([])
const targets = ref<A2ATarget[]>([])
const peerFormOpen = ref(false)
const rotateOpen = ref(false)
const issuedToken = ref('')
const loaded = ref(false)

function isBuiltInTarget({ kind, id }: A2ATarget) {
  return kind === 'agent' && id !== props.agent.id
}

async function loadTargets(signal: AbortSignal) {
  if (!enabled.value) return
  const { targets: entries } = await pinAgentApi.listTargets(props.agent.id, signal)
  if (signal.aborted) return
  targets.value = (entries ?? []).filter(isBuiltInTarget)
}

function toggleTarget(targetId: string, enabled: boolean) {
  void perform(async (signal) => {
    const { targets: entries } = await pinAgentApi.setTarget(props.agent.id, targetId, enabled, signal)
    if (signal.aborted) return
    targets.value = (entries ?? []).filter(isBuiltInTarget)
  })
}

function load() {
  void perform(async (signal) => {
    const { peers: entries } = await pinAgentApi.listPeers(signal)
    if (signal.aborted) return
    peers.value = entries ?? []
    loaded.value = true
    await loadTargets(signal)
  })
}

function rotateToken() {
  void perform(async (signal) => {
    const result = await store.rotateA2AToken(props.agent.id)
    if (signal.aborted || !open.value) return
    issuedToken.value = result.a2aToken
    rotateOpen.value = false
  })
}

function peerAdded(peer: A2APeer) {
  peerFormOpen.value = false
  peers.value = [...peers.value, peer]
}

function updatePeer(id: string, patch: { enabled?: boolean; refresh?: boolean }) {
  void perform(async (signal) => {
    const { peer } = await pinAgentApi.updatePeer(id, patch, signal)
    if (signal.aborted) return
    peers.value = peers.value.map(entry => entry.id === id ? peer : entry)
  })
}

function removePeer(id: string) {
  void perform(async (signal) => {
    await pinAgentApi.removePeer(id, signal)
    if (signal.aborted) return
    peers.value = peers.value.filter(peer => peer.id !== id)
  })
}

watch(open, (opening) => {
  if (opening) return
  peerFormOpen.value = false
  rotateOpen.value = false
  issuedToken.value = ''
})
onMounted(load)
watch(enabled, load)
</script>

<template>
  <UiDialog
    v-model="open"
    class="pin-dialog"
    :label="t('pinAgents.a2a.title')"
    :busy="busy || peerFormOpen || rotateOpen"
  >
    <UiSubheading>{{ t('pinAgents.a2a.title') }}</UiSubheading>
    <UiBox class="pin-dialog-body">
      <UiTip v-if="!enabled" tone="info" icon="information-line">{{ t('pinAgents.a2a.enableHint') }}</UiTip>
      <UiBox class="pin-access">
        <PinAgentCredential
          :label="t('pinAgents.a2a.cardUrl')"
          :value="agent.cardUrl"
          :copy-label="t('pinAgents.a2a.copyCardUrl')"
        />
        <PinAgentCredential
          :label="t('pinAgents.a2a.endpointUrl')"
          :value="agent.a2aEndpointUrl"
          :copy-label="t('pinAgents.a2a.copyEndpointUrl')"
        />
        <UiTip v-if="issuedToken" tone="warning" icon="information-line">
          <UiInline>{{ t('pinAgents.a2a.tokenOnceWarning') }}</UiInline>
          <PinAgentCredential
            :label="t('pinAgents.a2a.bearerToken')"
            :value="issuedToken"
            :copy-label="t('pinAgents.a2a.copyToken')"
          />
        </UiTip>
        <UiBox class="pin-token-row">
          <UiBox v-if="!issuedToken" class="pin-credential">
            <UiInline class="pin-help">{{ t('pinAgents.a2a.bearerToken') }}</UiInline>
            <UiInline class="pin-credential-value pin-help">{{ t('pinAgents.a2a.tokenHidden') }}</UiInline>
          </UiBox>
          <UiButton
            class="secondary-button pin-dialog-action"
            :disabled="busy"
            @click="rotateOpen = true"
          >
            <UiIcon name="key-2-line" /> {{ t('pinAgents.a2a.rotateToken') }}
          </UiButton>
        </UiBox>
      </UiBox>

      <UiSection v-if="enabled" class="pin-dialog-section">
        <UiSubheading>{{ t('pinAgents.a2a.discoverableTargets') }}</UiSubheading>
        <UiList v-if="targets.length" class="pin-records">
          <UiListItem
            v-for="target in targets"
            :key="target.id"
            class="pin-record"
          >
            <UiBox class="pin-record-body">
              <UiSwitch
                :model-value="target.enabled"
                :label="target.name"
                :description="target.description || undefined"
                :disabled="busy"
                compact
                @update:model-value="toggleTarget(target.id, $event)"
              />
            </UiBox>
          </UiListItem>
        </UiList>
        <UiInline v-else-if="!busy" class="pin-help">{{ t('pinAgents.a2a.noDiscoverableTargets') }}</UiInline>
      </UiSection>

      <UiSection class="pin-dialog-section">
        <UiSubheading>{{ t('pinAgents.a2a.externalPeers') }}</UiSubheading>
        <UiButton
          class="secondary-button pin-dialog-action"
          :disabled="busy"
          @click="peerFormOpen = true"
        >
          <UiIcon name="add-line" /> {{ t('pinAgents.a2a.addPeer') }}
        </UiButton>
        <UiList v-if="peers.length" class="pin-records">
          <UiListItem
            v-for="peer in peers"
            :key="peer.id"
            class="pin-record"
          >
            <UiBox class="pin-record-body">
              <UiSwitch
                :model-value="peer.enabled"
                :label="peer.name"
                :description="peer.cardUrl"
                :disabled="busy"
                compact
                @update:model-value="updatePeer(peer.id, { enabled: $event })"
              />
              <UiInline v-if="peer.lastError" class="pin-help">{{ t('pinAgents.error.a2aRemoteFailed') }}</UiInline>
            </UiBox>
            <UiMoreMenu
              :label="t('pinAgents.actionsFor', { name: peer.name })"
              boundary=".pin-dialog"
              :disabled="busy"
            >
              <template #default="{ close }">
                <UiButton
                  class="menu-item"
                  @click="close(true);
                          updatePeer(peer.id, { refresh: true })"
                >
                  <UiIcon name="refresh-line" /> {{ t('pinAgents.a2a.refreshPeer') }}
                </UiButton>
                <UiButton
                  class="menu-item danger"
                  @click="close(true);
                          removePeer(peer.id)"
                >
                  <UiIcon name="delete-bin-line" /> {{ t('pinAgents.a2a.removePeer') }}
                </UiButton>
              </template>
            </UiMoreMenu>
          </UiListItem>
        </UiList>
        <UiInline v-else-if="loaded" class="pin-help">{{ t('pinAgents.a2a.noExternalPeers') }}</UiInline>
        <UiButton
          v-else-if="!busy"
          class="secondary-button"
          @click="load"
        >
          {{ t('common.retry') }}
        </UiButton>
      </UiSection>

      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.close') }}</UiButton>
      </UiBox>
    </UiBox>
  </UiDialog>
  <PinAgentPeerFormDialog v-model="peerFormOpen" @added="peerAdded" />
  <UiDialog v-model="rotateOpen" :label="t('pinAgents.a2a.rotateToken')" :busy="busy">
    <UiSubheading>{{ t('pinAgents.a2a.rotateToken') }}</UiSubheading>
    <UiBox class="dialog-message">{{ t('pinAgents.a2a.rotateTokenConfirm') }}</UiBox>
    <UiBox class="form-actions">
      <UiButton class="secondary-button" :disabled="busy" @click="rotateOpen = false">{{ t('common.cancel') }}</UiButton>
      <UiButton :disabled="busy" @click="rotateToken">{{ t('pinAgents.a2a.rotateToken') }}</UiButton>
    </UiBox>
  </UiDialog>
</template>
