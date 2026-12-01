<script setup lang="ts">
import { computed, onMounted, ref, useId, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import { UiBox, UiButton, UiForm, UiInline, UiList, UiListItem, UiSection, UiSubheading } from '../../shared/ui/elements'
import PinAgentCredential from './PinAgentCredential.vue'
import { pinAgentApi } from './pinAgentApi'
import type { A2APeer, A2ATarget, PinAgent } from './pinAgentApi'
import { usePinAgentStore } from './pinAgentStore'
import { usePinAgentDialog } from './usePinAgentDialog'

const props = defineProps<{ agent: PinAgent; issuedToken?: string }>()
const open = defineModel<boolean>({ required: true })
const store = usePinAgentStore()
const field = useId()
const { busy, perform } = usePinAgentDialog('pinAgents.a2a.actionFailed')
const enabled = computed(() => props.agent.enabledPlugins?.includes('a2a'))
const peers = ref<A2APeer[]>([])
const targets = ref<A2ATarget[]>([])
const cardUrl = ref('')
const authToken = ref('')
const issuedToken = ref(props.issuedToken ?? '')
const loaded = ref(false)

async function loadTargets(signal: AbortSignal) {
  if (!enabled.value) return
  const { targets: entries } = await pinAgentApi.listTargets(props.agent.id, signal)
  if (signal.aborted) return
  targets.value = (entries ?? []).filter(({ kind, id, enabled }) => enabled && (kind === 'peer' || id !== props.agent.id))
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
    if (!signal.aborted) issuedToken.value = result.a2aToken
  })
}

function addPeer() {
  const url = cardUrl.value.trim()
  if (!url) return
  void perform(async (signal) => {
    const { peer } = await pinAgentApi.addPeer({ cardUrl: url, authToken: authToken.value || undefined }, signal)
    if (signal.aborted) return
    peers.value = [...peers.value, peer]
    cardUrl.value = ''
    authToken.value = ''
    await loadTargets(signal)
  })
}

function updatePeer(id: string, patch: { enabled?: boolean; refresh?: boolean }) {
  void perform(async (signal) => {
    const { peer } = await pinAgentApi.updatePeer(id, patch, signal)
    if (signal.aborted) return
    peers.value = peers.value.map(entry => entry.id === id ? peer : entry)
    await loadTargets(signal)
  })
}

function removePeer(id: string) {
  void perform(async (signal) => {
    await pinAgentApi.removePeer(id, signal)
    if (signal.aborted) return
    peers.value = peers.value.filter(peer => peer.id !== id)
    await loadTargets(signal)
  })
}

onMounted(load)
watch(enabled, load)
</script>

<template>
  <UiDialog
    v-model="open"
    class="pin-dialog"
    :label="t('pinAgents.a2a.title')"
    :busy="busy"
  >
    <UiSubheading>{{ t('pinAgents.a2a.title') }}</UiSubheading>
    <UiBox class="pin-dialog-body">
      <UiInline v-if="!enabled" class="pin-help">{{ t('pinAgents.a2a.enableHint') }}</UiInline>
      <UiBox v-if="issuedToken" class="pin-issued">
        <UiInline class="pin-help">{{ t('pinAgents.a2a.tokenOnceWarning') }}</UiInline>
        <PinAgentCredential
          :label="t('pinAgents.a2a.bearerToken')"
          :value="issuedToken"
          :copy-label="t('pinAgents.a2a.copyToken')"
        />
      </UiBox>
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
        <UiButton class="secondary-button" :disabled="busy" @click="rotateToken">
          {{ t('pinAgents.a2a.rotateToken') }}
        </UiButton>
      </UiBox>

      <UiSection v-if="enabled" class="pin-dialog-section">
        <UiSubheading>{{ t('pinAgents.a2a.discoverableTargets') }}</UiSubheading>
        <UiList v-if="targets.length" class="pin-records">
          <UiListItem
            v-for="target in targets"
            :key="target.kind + '/' + target.id"
            class="pin-record"
          >
            <UiBox class="pin-record-body">
              <UiInline class="pin-record-name">{{ target.name }}</UiInline>
              <UiInline v-if="target.description" class="pin-help">{{ target.description }}</UiInline>
            </UiBox>
          </UiListItem>
        </UiList>
        <UiInline v-else-if="!busy" class="pin-help">{{ t('pinAgents.a2a.noDiscoverableTargets') }}</UiInline>
      </UiSection>

      <UiSection class="pin-dialog-section">
        <UiSubheading>{{ t('pinAgents.a2a.externalPeers') }}</UiSubheading>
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
            <UiBox class="pin-record-actions">
              <UiIconButton
                icon="refresh-line"
                :label="t('pinAgents.a2a.refreshPeer')"
                :disabled="busy"
                @click="updatePeer(peer.id, { refresh: true })"
              />
              <UiIconButton
                icon="delete-bin-line"
                :label="t('pinAgents.a2a.removePeer')"
                :disabled="busy"
                @click="removePeer(peer.id)"
              />
            </UiBox>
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

      <UiForm @submit.prevent="addPeer">
        <UiSubheading>{{ t('pinAgents.a2a.addPeer') }}</UiSubheading>
        <UiInput
          :id="field + '-url'"
          v-model="cardUrl"
          type="url"
          :label="t('pinAgents.a2a.peerCardUrl')"
          :aria-describedby="field + '-url-help'"
          :disabled="busy"
          required
        />
        <UiInline :id="field + '-url-help'" class="pin-help">{{ t('pinAgents.a2a.addPeerHelp') }}</UiInline>
        <UiInput
          :id="field + '-token'"
          v-model="authToken"
          type="password"
          autocomplete="off"
          :label="t('pinAgents.a2a.peerBearerToken')"
          :disabled="busy"
        />
        <UiBox class="form-actions">
          <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.close') }}</UiButton>
          <UiButton type="submit" :disabled="busy || !cardUrl.trim()">{{ t('pinAgents.a2a.addPeer') }}</UiButton>
        </UiBox>
      </UiForm>
    </UiBox>
  </UiDialog>
</template>
