<script lang="ts">
import { defineAsyncComponent } from 'vue'

const PinAgentChatOpsDialog = defineAsyncComponent(() => import('./PinAgentChatOpsDialog.vue'))
const PinAgentSchedulesDialog = defineAsyncComponent(() => import('./PinAgentSchedulesDialog.vue'))
</script>

<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref, watch } from 'vue'
import { useRouter } from 'vue-router'

import { usePageWake } from '../../shared/usePageWake'
import { messageFor } from '../../shared/errors'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiChatFrame from '../../shared/ui/UiChatFrame.vue'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiBox, UiButton, UiSection, UiSubheading } from '../../shared/ui/elements'
import AgentPage from '../workbench/AgentPage.vue'
import { useSessionStore } from '../sessions/sessionStore'
import { useWorkbench } from '../workbench/workbench'
import PinAgentA2ADialog from './PinAgentA2ADialog.vue'
import PinAgentConfigDialog from './PinAgentConfigDialog.vue'
import PinAgentList from './PinAgentList.vue'
import PinAgentNavPanel from './PinAgentNavPanel.vue'
import PinAgentWebhooksDialog from './PinAgentWebhooksDialog.vue'
import type { PinAgent, PinAgentPatch } from './pinAgentApi'
import { usePinAgentStore } from './pinAgentStore'
import type { PinAgentAction } from './presentation'
import './styles/pin-agents.less'

const props = defineProps<{ id?: string }>()
const router = useRouter()
const store = usePinAgentStore()
const sessions = useSessionStore()
const { sessionSelected } = useWorkbench()
const selected = computed(() => store.pinAgents.find(agent => agent.id === props.id) ?? null)
const dialogAgent = ref<PinAgent | null>(null)
const dialogAction = ref<PinAgentAction>()
const currentDialogAgent = computed(() => store.pinAgents.find(agent => agent.id === dialogAgent.value?.id) ?? dialogAgent.value)
const dialogOpen = computed({
  get: () => !!dialogAction.value,
  set: (open: boolean) => {
    if (open) return
    dialogAction.value = undefined
    dialogAgent.value = null
  },
})
const saving = ref(false)
const removing = ref(false)
const ready = ref(false)
const loadFailed = ref(false)
const lookup = ref<'loading' | 'failed'>()
const lookupAttempt = ref(0)
const emptyState = computed(() => {
  if (loadFailed.value || lookup.value === 'failed') return 'failed'
  if (!ready.value || lookup.value === 'loading') return 'loading'
  return props.id ? 'notFound' : 'welcome'
})
const emptyHeadings = {
  failed: 'pinAgents.loadFailed',
  loading: 'pinAgents.loading',
  notFound: 'pinAgents.error.notFound',
  welcome: 'pinAgents.title',
} as const
const listBusy = computed(() => saving.value || removing.value || (!ready.value && store.loading))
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

function openAction(action: PinAgentAction, agent: PinAgent | null) {
  dialogAgent.value = agent
  dialogAction.value = action
  if (action === 'config') void sessions.refresh(scope.signal).catch(() => undefined)
}

function openCreate() {
  sessionSelected()
  openAction('config', null)
}

async function created(id: string) {
  await router.push({ name: 'pin-agent', params: { id } })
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

async function remove() {
  const agent = currentDialogAgent.value
  if (!agent || removing.value || agent.active) return
  removing.value = true
  try {
    await store.remove(agent.id)
    if (scope.signal.aborted) return
    sessions.remove(agent.sessionId)
    dialogOpen.value = false
    notify.success(t('pinAgents.deleted'))
    if (props.id === agent.id) await router.replace({ name: 'pin-agents' })
  } catch (error) {
    if (!scope.signal.aborted) notify.error(messageFor(error, 'pinAgents.deleteFailed'))
  } finally {
    removing.value = false
  }
}

function retry() {
  loadFailed.value = false
  lookupAttempt.value++
  void load()
}

watch([() => props.id, lookupAttempt], ([id], _, onCleanup) => {
  dialogOpen.value = false
  lookup.value = undefined
  if (!id || selected.value) return
  lookup.value = 'loading'
  const request = new AbortController()
  onCleanup(() => request.abort())
  void store.load().then(async () => {
    if (!request.signal.aborted && !selected.value) await store.loadAgent(id, request.signal)
  }).catch(async (error: unknown) => {
    if (request.signal.aborted || (error instanceof HttpError && error.status === 404)) return
    if (error instanceof HttpError && error.status === 401) {
      await router.replace({ name: 'login' })
      return
    }
    lookup.value = 'failed'
  }).finally(() => {
    if (!request.signal.aborted && lookup.value === 'loading') lookup.value = undefined
  })
}, { immediate: true })

const pollInterval = 5_000
let timer: ReturnType<typeof setInterval> | undefined
function refresh() {
  void load()
}
usePageWake({ visibility: refresh, online: refresh })
onMounted(() => {
  timer = setInterval(refresh, pollInterval)
  refresh()
})
onScopeDispose(() => {
  scope.abort()
  clearInterval(timer)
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
        :busy="listBusy"
        @select="sessionSelected"
        @create="openCreate"
        @action="openAction"
      />
    </template>
    <template #toolbar="{ catalog }">
      <PinAgentConfigDialog
        v-if="dialogAction === 'config'"
        v-model="dialogOpen"
        :agent="currentDialogAgent"
        :projects="sessions.projects"
        :catalog="catalog"
        @created="created"
      />
    </template>
    <template #empty>
      <UiChatFrame class="pin-welcome" :composer-visible="false" centered>
        <UiBox class="conversation-intro">
          <UiSpinner v-if="emptyState === 'loading'" />
          <UiSubheading>{{ t(emptyHeadings[emptyState]) }}</UiSubheading>
        </UiBox>
        <UiButton
          v-if="emptyState === 'failed' || emptyState === 'notFound'"
          class="secondary-button pin-welcome-action"
          @click="retry"
        >
          {{ t('common.retry') }}
        </UiButton>
        <UiButton
          v-else-if="emptyState === 'welcome'"
          class="session-nav-new pin-welcome-action"
          :disabled="listBusy"
          @click="openCreate"
        >
          <UiIcon name="add-line" /> {{ t('pinAgents.new') }}
        </UiButton>
        <UiSection v-if="emptyState === 'welcome' && store.pinAgents.length" class="welcome-recent">
          <PinAgentList
            :agents="store.pinAgents"
            :busy="listBusy"
            boundary=".welcome-recent"
            @select="sessionSelected"
            @action="openAction"
          />
        </UiSection>
      </UiChatFrame>
    </template>
  </AgentPage>
  <PinAgentA2ADialog
    v-if="dialogAction === 'a2a' && currentDialogAgent"
    v-model="dialogOpen"
    :agent="currentDialogAgent"
  />
  <PinAgentWebhooksDialog
    v-if="dialogAction === 'webhooks' && currentDialogAgent"
    v-model="dialogOpen"
    :agent="currentDialogAgent"
  />
  <PinAgentChatOpsDialog
    v-if="dialogAction === 'chatops' && currentDialogAgent"
    v-model="dialogOpen"
    :agent-id="currentDialogAgent.id"
  />
  <PinAgentSchedulesDialog
    v-if="dialogAction === 'schedules' && currentDialogAgent"
    v-model="dialogOpen"
    :agent="currentDialogAgent"
  />
  <UiConfirmDialog
    v-if="dialogAction === 'delete' && currentDialogAgent"
    v-model="dialogOpen"
    :title="t('pinAgents.delete')"
    :message="t('pinAgents.deleteConfirm', { name: currentDialogAgent.name })"
    :busy="removing"
    :confirm-disabled="currentDialogAgent.active"
    @confirm="remove"
  />
</template>
