<script setup lang="ts">
import { computed, nextTick, onMounted, onScopeDispose, ref, watch } from 'vue'
import { useRouter } from 'vue-router'

import { messageFor } from '../../shared/errors'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiBox, UiButton, UiInline, UiSubheading } from '../../shared/ui/elements'
import AgentPage from '../sessions/AgentPage.vue'
import { useSessionStore } from '../sessions/sessionStore'
import { useWorkbench } from '../sessions/workbench'
import PinAgentA2ADialog from './PinAgentA2ADialog.vue'
import PinAgentConfigDialog from './PinAgentConfigDialog.vue'
import PinAgentNavPanel from './PinAgentNavPanel.vue'
import PinAgentWebhooksDialog from './PinAgentWebhooksDialog.vue'
import type { PinAgent, PinAgentPatch } from './pinAgentApi'
import { usePinAgentStore } from './pinAgentStore'
import './styles/pin-agents.less'

const props = defineProps<{ id?: string }>()
const router = useRouter()
const store = usePinAgentStore()
const sessions = useSessionStore()
const { sessionSelected } = useWorkbench()
const selected = computed(() => store.pinAgents.find(agent => agent.id === props.id) ?? null)
const configOpen = ref(false)
const creating = ref(false)
const a2aOpen = ref(false)
const webhooksOpen = ref(false)
const deleteOpen = ref(false)
const deleting = ref<PinAgent | null>(null)
const issuedToken = ref<{ id: string; token: string }>()
const saving = ref(false)
const removing = ref(false)
const ready = ref(false)
const loadFailed = ref(false)
const scope = new AbortController()

async function load() {
  if (document.hidden || scope.signal.aborted) return
  try {
    await store.load()
    if (scope.signal.aborted) return
    ready.value = true
    loadFailed.value = false
  } catch (error) {
    if (scope.signal.aborted) return
    if (error instanceof HttpError && error.status === 401) {
      await router.replace({ name: 'login' })
      return
    }
    if (!loadFailed.value) notify.error(messageFor(error, 'pinAgents.loadFailed'))
    loadFailed.value = true
  }
}

function openConfig(create: boolean) {
  if (create) sessionSelected()
  creating.value = create
  configOpen.value = true
  void sessions.refresh(scope.signal).catch(() => undefined)
}

function openA2A() {
  issuedToken.value = undefined
  a2aOpen.value = true
}

async function created(id: string, token: string) {
  issuedToken.value = { id, token }
  sessionSelected()
  await router.push({ name: 'pin-agent', params: { id } })
  await nextTick()
  if (!scope.signal.aborted && props.id === id && token) a2aOpen.value = true
}

async function saveComposer(patch: PinAgentPatch) {
  const agent = selected.value
  if (!agent || saving.value || removing.value) return
  saving.value = true
  try {
    await store.update(agent.id, patch)
    if (!scope.signal.aborted) notify.success(t('pinAgents.saved'))
  } catch (error) {
    if (!scope.signal.aborted) notify.error(messageFor(error, 'pinAgents.saveFailed'))
  } finally {
    saving.value = false
  }
}

function askDelete(agent: PinAgent) {
  deleting.value = agent
  deleteOpen.value = true
}

async function remove() {
  const agent = deleting.value
  if (!agent || removing.value) return
  removing.value = true
  try {
    await store.remove(agent.id)
    if (scope.signal.aborted) return
    sessions.remove(agent.sessionId)
    deleteOpen.value = false
    notify.success(t('pinAgents.deleted'))
    if (props.id === agent.id) await router.replace({ name: 'pin-agents' })
  } catch (error) {
    if (!scope.signal.aborted) notify.error(messageFor(error, 'pinAgents.deleteFailed'))
  } finally {
    removing.value = false
  }
}

watch(() => props.id, (id, _, onCleanup) => {
  configOpen.value = false
  a2aOpen.value = false
  webhooksOpen.value = false
  deleteOpen.value = false
  if (issuedToken.value?.id !== id) issuedToken.value = undefined
  if (!id || selected.value) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  void store.load().then(async () => {
    if (!request.signal.aborted && !selected.value) await store.loadAgent(id, request.signal)
  }).catch((error: unknown) => {
    if (!request.signal.aborted && !(error instanceof HttpError && error.status === 404)) {
      void load()
    }
  })
}, { immediate: true })

watch(a2aOpen, (open, wasOpen) => {
  if (wasOpen && !open) issuedToken.value = undefined
})

const pollInterval = 5_000
let timer: ReturnType<typeof setInterval> | undefined
function refresh() {
  void load()
}
onMounted(() => {
  timer = setInterval(refresh, pollInterval)
  document.addEventListener('visibilitychange', refresh)
  window.addEventListener('online', refresh)
  refresh()
})
onScopeDispose(() => {
  scope.abort()
  clearInterval(timer)
  document.removeEventListener('visibilitychange', refresh)
  window.removeEventListener('online', refresh)
})
</script>

<template>
  <AgentPage
    :id="selected?.sessionId"
    :pin-agent="selected"
    :pin-agent-saving="saving"
    @update-pin-agent="saveComposer"
  >
    <template #navigation="{ id: navId, session }">
      <PinAgentNavPanel
        :id="navId"
        :agents="store.pinAgents"
        :selected-id="id"
        :session="session"
        :busy="saving || removing || (!ready && store.loading)"
        @select="sessionSelected"
        @create="openConfig(true)"
        @remove="askDelete"
      />
    </template>
    <template #toolbar="{ session, catalog }">
      <UiBox v-if="selected" class="pin-toolbar">
        <UiBox class="pin-toolbar-title">
          <UiIcon name="pushpin-line" />
          <UiInline class="pin-record-name">{{ selected.name }}</UiInline>
          <UiInline v-if="session?.active || selected.active" class="pin-toolbar-active">
            <UiSpinner /> {{ t('sessions.active') }}
          </UiInline>
          <UiInline v-else-if="session?.unread ?? selected.unread" class="pin-toolbar-active">
            <UiInline class="pin-unread" /> {{ t('sessions.unread') }}
          </UiInline>
        </UiBox>
        <UiBox class="pin-toolbar-actions">
          <UiButton class="ghost-button" :disabled="saving" @click="openConfig(false)">
            <UiIcon name="settings-3-line" /> {{ t('pinAgents.config') }}
          </UiButton>
          <UiButton class="ghost-button" :disabled="saving" @click="openA2A">
            <UiIcon name="links-line" /> {{ t('pinAgents.a2a.title') }}
          </UiButton>
          <UiButton class="ghost-button" :disabled="saving" @click="webhooksOpen = true">
            <UiIcon name="webhook-line" /> {{ t('pinAgents.webhooks.title') }}
          </UiButton>
          <UiButton
            class="ghost-button"
            :disabled="(session?.active || selected.active) || saving || removing"
            @click="askDelete(selected)"
          >
            <UiIcon name="delete-bin-line" /> {{ t('pinAgents.delete') }}
          </UiButton>
        </UiBox>
      </UiBox>
      <PinAgentConfigDialog
        v-if="configOpen"
        v-model="configOpen"
        :agent="creating ? null : selected"
        :projects="sessions.projects"
        :catalog="catalog"
        @created="created"
      />
    </template>
    <template #empty>
      <UiBox class="pin-empty">
        <UiIcon v-if="ready" name="pushpin-line" />
        <UiSpinner v-else-if="!loadFailed" />
        <UiInline v-if="!ready && loadFailed">{{ t('pinAgents.loadFailed') }}</UiInline>
        <UiInline v-else-if="ready && id">{{ t('pinAgents.error.notFound') }}</UiInline>
        <UiInline v-else-if="ready">{{ t('pinAgents.selectPrompt') }}</UiInline>
        <UiInline v-else>{{ t('pinAgents.loading') }}</UiInline>
        <UiButton v-if="loadFailed" class="secondary-button" @click="load">{{ t('common.retry') }}</UiButton>
        <UiButton
          v-else-if="ready && !id && !store.pinAgents.length"
          class="secondary-button"
          @click="openConfig(true)"
        >
          {{ t('pinAgents.new') }}
        </UiButton>
      </UiBox>
    </template>
  </AgentPage>
  <PinAgentA2ADialog
    v-if="a2aOpen && selected"
    v-model="a2aOpen"
    :agent="selected"
    :issued-token="issuedToken?.token"
  />
  <PinAgentWebhooksDialog v-if="webhooksOpen && selected" v-model="webhooksOpen" :agent="selected" />
  <UiDialog v-model="deleteOpen" :label="t('pinAgents.delete')" :busy="removing">
    <UiSubheading>{{ t('pinAgents.delete') }}</UiSubheading>
    <UiBox class="dialog-message">{{ t('pinAgents.deleteConfirm', { name: deleting?.name ?? '' }) }}</UiBox>
    <UiBox class="form-actions">
      <UiButton class="secondary-button" :disabled="removing" @click="deleteOpen = false">{{ t('common.cancel') }}</UiButton>
      <UiButton :disabled="removing" @click="remove">{{ t('pinAgents.delete') }}</UiButton>
    </UiBox>
  </UiDialog>
</template>
