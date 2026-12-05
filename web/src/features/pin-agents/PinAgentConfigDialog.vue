<script setup lang="ts">
import { computed, reactive, useId } from 'vue'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiDisclosure from '../../shared/ui/UiDisclosure.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiTextarea from '../../shared/ui/UiTextarea.vue'
import { UiBox, UiButton, UiForm, UiInline } from '../../shared/ui/elements'
import type { ComposerOptions, Project } from '../sessions/sessionModels'
import { useSessionStore } from '../sessions/sessionStore'
import AgentCapabilitySwitches from '../sessions/AgentCapabilitySwitches.vue'
import { thinkingChoices, useArrowJsSwitch } from '../sessions/agentCapabilities'
import type { PinAgent } from './pinAgentApi'
import { createProjectOption, pinAgentCreateInput, pinAgentDraft } from './pinAgentForm'
import { usePinAgentStore } from './pinAgentStore'
import { useAsyncAction } from '../../shared/useAsyncAction'

const props = defineProps<{ agent?: PinAgent | null; projects: Project[]; catalog: ComposerOptions }>()
const emit = defineEmits<{ created: [id: string] }>()
const open = defineModel<boolean>({ required: true })
const store = usePinAgentStore()
const sessions = useSessionStore()
const field = useId()
const { busy, perform } = useAsyncAction('pinAgents.saveFailed')
const draft = reactive(pinAgentDraft(props.agent))

const title = computed(() => t(props.agent ? 'pinAgents.configTitle' : 'pinAgents.new'))
const projects = computed(() => [
  ...(props.agent ? [] : [{ value: createProjectOption, label: t('pinAgents.createDedicatedProject') }]),
  { value: '', label: t('projects.default') },
  ...props.projects.map(({ id, name }) => ({ value: id, label: name })),
])
const models = computed(() => [
  { value: '', label: t('settings.defaultModel') },
  ...props.catalog.models.map(({ id }) => ({ value: id, label: id })),
])
const thinking = computed(() => [
  { value: '', label: t('pinAgents.defaultThinking') },
  ...thinkingChoices.map(({ value, label }) => ({ value, label: t(label) })),
])

const arrowJs = useArrowJsSwitch(
  () => draft.enabledPlugins,
  (enabledPlugins) => { draft.enabledPlugins = enabledPlugins },
)

function save() {
  const name = draft.name.trim()
  if (!name) return
  const { projectName, ...settings } = draft
  void perform(async (signal) => {
    const agent = props.agent
    if (agent) {
      await store.update(agent.id, { ...settings, name })
    } else {
      const result = await store.create(pinAgentCreateInput({ ...settings, projectName }))
      if (result.project) sessions.upsertProject(result.project)
      if (!signal.aborted) emit('created', result.pinAgent.id)
    }
    if (signal.aborted) return
    notify.success(t(agent ? 'pinAgents.saved' : 'pinAgents.created'))
    open.value = false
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
          v-model="draft.name"
          :label="t('pinAgents.name')"
          :disabled="busy"
          required
        />
        <UiInput
          :id="field + '-description'"
          v-model="draft.description"
          :label="t('pinAgents.description')"
          :disabled="busy"
        />
        <UiChoiceDropdown
          v-model="draft.projectId"
          :label="t('pinAgents.project')"
          :options="projects"
          :placeholder="draft.projectId"
          :disabled="busy"
          boundary=".drawer-panel"
        />
        <UiBox v-if="!agent && draft.projectId === createProjectOption" class="pin-project-name">
          <UiInput
            :id="field + '-project-name'"
            v-model="draft.projectName"
            :label="t('pinAgents.projectName')"
            :placeholder="draft.name.trim() || t('pinAgents.projectNamePlaceholder')"
            :aria-describedby="field + '-project-name-help'"
            :disabled="busy"
            maxlength="80"
          />
          <UiInline :id="field + '-project-name-help'" class="pin-help">{{ t('pinAgents.projectNameHelp') }}</UiInline>
        </UiBox>
        <UiBox class="pin-model-row">
          <UiChoiceDropdown
            v-model="draft.model"
            :label="t('pinAgents.model')"
            :options="models"
            :placeholder="draft.model"
            :disabled="busy"
            boundary=".drawer-panel"
          />
          <UiChoiceDropdown
            v-model="draft.thinking"
            :label="t('pinAgents.thinking')"
            :options="thinking"
            :disabled="busy"
            boundary=".drawer-panel"
          />
        </UiBox>
        <UiDisclosure class="pin-prompt-disclosure">
          <template #summary>
            <UiInline class="pin-disclosure-summary">
              <UiIcon name="arrow-right-s-line" />
              <UiInline>{{ t('pinAgents.customSystemPrompt') }}</UiInline>
              <UiInline class="pin-disclosure-status">
                {{ t(draft.systemPrompt.trim() ? 'settings.configured' : 'pinAgents.optional') }}
              </UiInline>
            </UiInline>
          </template>
          <UiTextarea
            :id="field + '-prompt'"
            v-model="draft.systemPrompt"
            :label="t('pinAgents.customSystemPrompt')"
            :placeholder="t('pinAgents.customSystemPromptPlaceholder')"
            :aria-describedby="field + '-prompt-help'"
            :disabled="busy"
            rows="4"
          />
          <UiInline :id="field + '-prompt-help'" class="pin-help">{{ t('pinAgents.customSystemPromptHelp') }}</UiInline>
        </UiDisclosure>
        <AgentCapabilitySwitches
          v-model="draft.mcpServers"
          v-model:enabled-tools="draft.enabledTools"
          v-model:arrow-js="arrowJs"
          v-model:enabled-plugins="draft.enabledPlugins"
          :servers="catalog.mcpServers"
          :disabled="busy"
          compact
          pin-agent-mode
        />
      </UiBox>
    </UiForm>
    <template #footer>
      <UiBox class="pin-drawer-footer">
        <UiButton class="outline-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :form="field + '-form'" :disabled="busy || !draft.name.trim()">
          {{ t(agent ? 'pinAgents.save' : 'pinAgents.new') }}
        </UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
</template>
