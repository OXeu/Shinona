<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'

import { languageTag, t } from '../../shared/i18n'
import UiSplitPanel from '../../shared/ui/UiSplitPanel.vue'
import { UiBox } from '../../shared/ui/elements'
import type { ManagedComposerSettings, ManagedComposerPatch } from '../sessions/useManagedComposer'
import ChattingPanel from '../sessions/ChattingPanel.vue'
import RevertMessageDialog from '../sessions/RevertMessageDialog.vue'
import RightSidePanel from './RightSidePanel.vue'
import SessionActionDialog from '../sessions/SessionActionDialog.vue'
import SessionNavPanel from '../sessions/SessionNavPanel.vue'
import { sessionTitle } from '../sessions/presentation'
import { projectTargetFromId } from '../sessions/projectScope'
import { useSessionStore } from '../sessions/sessionStore'
import { useComposerCatalog } from '../sessions/useComposerCatalog'
import { usePacedTranscript } from '../sessions/usePacedTranscript'
import { useSessionTranscript } from '../sessions/useSessionTranscript'
import { useTurnActions } from '../sessions/useTurnActions'
import type { TurnActionError } from '../sessions/useTurnActions'
import { useWorkbench } from './workbench'

interface ManagedSession extends ManagedComposerSettings {
  projectId: string | null
  name: string
  active: boolean
  turnCount: number
  updatedAt: string
}

const props = defineProps<{ id?: string; pinAgent?: ManagedSession | null; pinAgentSaving?: boolean }>()
const emit = defineEmits<{ updatePinAgent: [patch: ManagedComposerPatch] }>()
const pinAgentMode = computed(() => props.pinAgent !== undefined)
const sessionId = () => props.id
const store = useSessionStore()
const sessionActions = useTemplateRef('sessionActions')
const router = useRouter()
const route = useRoute()
const { compact, sessionsId, sessionsOpen, sessionSelected, workspaceOpen, setHeader } = useWorkbench()

type ChatErrorSource = TurnActionError | 'load' | 'copy' | 'attachment'
const chatErrors = ref<Partial<Record<ChatErrorSource, string>>>({})

function setChatError(source: ChatErrorSource, message: string) {
  if (message) chatErrors.value[source] = message
  else delete chatErrors.value[source]
}

async function missingSession() {
  if (pinAgentMode.value) {
    setChatError('load', t('sessions.notFound'))
    return
  }
  await router.replace({ name: 'sessions' })
  if (route.name === 'sessions' && !props.id) setChatError('load', t('sessions.notFound'))
}

function returnToLogin() {
  void router.replace({ name: 'login' })
}

const transcript = useSessionTranscript(sessionId, {
  missing: missingSession,
  unauthorized: returnToLogin,
  loadError: (message) => setChatError('load', message),
}, () => !pinAgentMode.value)
const { session, summary, chatSession, hasOlder, loadingOlder, refreshPaused, resume: resumeSession, updateSummary: updated } = transcript
const { displayedSession, turnReveals } = usePacedTranscript(chatSession)
const {
  prompt, images, submitting, reverting, revertOpen,
  submit, retryTurn, stop, changePending, askRevert, revertMessage,
} = useTurnActions(sessionId, transcript, setChatError)
const { catalog, savingDefaults, saveComposerDefaults, resume: resumeCatalog } = useComposerCatalog(returnToLogin)
const runningTurnId = computed(() => transcript.runningTurn.value?.id)
const activeSessionProjectId = computed(() => {
  if (props.pinAgent) return props.pinAgent.projectId || null
  const current = session.value
  return current && current.id === props.id ? current.projectId : summary.value?.projectId
})
const title = computed(() => {
  if (pinAgentMode.value) return props.pinAgent?.name ?? t('pinAgents.title')
  const entry = summary.value ?? session.value
  return entry ? sessionTitle(entry) : t('nav.agent')
})

setHeader({ title })

const sessionQuery = ref('')
const matchingSessions = computed(() => {
  const query = sessionQuery.value.trim()
  if (!query) return store.recent
  const language = languageTag()
  const terms = query.toLocaleLowerCase(language).split(/\s+/u)
  return store.recent.filter((item) => {
    const project = item.projectId ? store.projectNames.get(item.projectId) : t('projects.default')
    const searchable = [sessionTitle(item), project].join(' ').toLocaleLowerCase(language)
    return terms.every((term) => searchable.includes(term))
  })
})

const sessionSize = ref(22)
const chatSize = ref(60)

watch(sessionId, (id) => {
  chatErrors.value = {}
  if (!id) {
    store.leaveSession()
    return
  }
  const known = activeSessionProjectId.value
  store.openSession(id, known === undefined ? undefined : projectTargetFromId(known))
}, { immediate: true })

watch(() => [props.pinAgent?.turnCount, props.pinAgent?.active, props.pinAgent?.updatedAt], () => {
  if (session.value && session.value.id === props.id) void transcript.updates()?.refresh()
})

watch(activeSessionProjectId, (projectId) => {
  if (props.id && projectId !== undefined) {
    store.resolveSessionProject(props.id, projectTargetFromId(projectId))
  }
})

function startNewSession() {
  if (!props.id) return
  sessionSelected()
  void router.push({ name: 'sessions' })
}

function loadOlder() {
  if (!reverting.value) void transcript.loadOlder()
}

async function archived(id: string) {
  if (id === props.id) await router.replace({ name: 'sessions' })
}

function resumeRequests() {
  transcript.resumeVisible()
  resumeCatalog()
}

const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  clock = setInterval(() => {
    now.value = Date.now()
  }, 30_000)
  document.addEventListener('visibilitychange', resumeRequests)
  window.addEventListener('online', resumeRequests)
  window.addEventListener('focus', resumeRequests)
  resumeRequests()
})
onUnmounted(() => {
  clearInterval(clock)
  document.removeEventListener('visibilitychange', resumeRequests)
  window.removeEventListener('online', resumeRequests)
  window.removeEventListener('focus', resumeRequests)
})
</script>

<template>
  <UiSplitPanel
    v-model="sessionSize"
    :start-min="216"
    :end-min="workspaceOpen ? 570 : 302"
    :start-collapsed="!sessionsOpen"
    :end-collapsed="compact && sessionsOpen"
    :label="t(pinAgentMode ? 'pinAgents.resize' : 'sessions.resize')"
  >
    <template #start>
      <slot :id="sessionsId" name="navigation" :session="session">
        <SessionNavPanel
          :id="sessionsId"
          v-model="sessionQuery"
          :selected-id="id"
          :sessions="matchingSessions"
          :now="now"
          @select="sessionSelected"
          @new-session="startNewSession"
          @action="(action, entry) => sessionActions?.perform(action, entry)"
        />
      </slot>
    </template>
    <template #end>
      <UiSplitPanel
        v-model="chatSize"
        :start-min="302"
        :end-min="250"
        :start-collapsed="compact && workspaceOpen"
        :end-collapsed="!workspaceOpen"
        :label="t('workspace.resizePanel')"
      >
        <template #start>
          <UiBox class="workbench-conversation">
            <slot name="toolbar" :session="session" :catalog="catalog" />
            <slot v-if="pinAgentMode && !pinAgent" name="empty" />
            <ChattingPanel
              v-else
              v-model="prompt"
              v-model:images="images"
              :session="displayedSession"
              :turn-reveals="turnReveals"
              :has-older="hasOlder"
              :loading-older="loadingOlder"
              :refresh-paused="refreshPaused"
              :recent-sessions="pinAgentMode ? [] : matchingSessions"
              :now="now"
              :has-selection="!!id"
              :busy="submitting || reverting || !!pinAgentSaving"
              :reverting="reverting"
              :catalog="catalog"
              :saving-defaults="savingDefaults"
              :errors="chatErrors"
              :pin-agent="pinAgent"
              :pin-agent-saving="pinAgentSaving"
              @update-pin-agent="emit('updatePinAgent', $event)"
              @load-older="loadOlder"
              @refresh="resumeSession"
              @submit="submit"
              @stop="stop"
              @pending="changePending"
              @revert="askRevert"
              @retry="retryTurn"
              @save-defaults="saveComposerDefaults"
              @error="setChatError"
              @action="(action, entry) => sessionActions?.perform(action, entry)"
            />
          </UiBox>
        </template>
        <template #end>
          <RightSidePanel
            :key="id"
            :session-id="id"
            :account-id="store.account"
            :project-id="activeSessionProjectId"
            :active="!!pinAgent?.active || (session?.active ?? summary?.active ?? false)"
            :running-turn-id="runningTurnId"
            @unauthorized="returnToLogin"
          />
        </template>
      </UiSplitPanel>
    </template>
  </UiSplitPanel>
  <SessionActionDialog
    v-if="!pinAgentMode"
    ref="sessionActions"
    @updated="updated"
    @archived="archived"
  />
  <RevertMessageDialog v-model="revertOpen" :busy="reverting" @confirm="revertMessage" />
</template>

<style lang="less" scoped>
.workbench-conversation {
  display: flex;
  flex-direction: column;
  height: 100%;
}

.workbench-conversation > :deep(.conversation) { flex: 1 1 0; }
</style>
