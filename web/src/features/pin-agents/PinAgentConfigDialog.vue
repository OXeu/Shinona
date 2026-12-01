<script setup lang="ts">
import { computed, reactive, useId } from 'vue'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiDisclosure from '../../shared/ui/UiDisclosure.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiTextarea from '../../shared/ui/UiTextarea.vue'
import { UiBox, UiButton, UiForm, UiInline, UiSubheading } from '../../shared/ui/elements'
import type { ComposerOptions, Project } from '../sessions/sessionApi'
import AgentCapabilitySwitches from './AgentCapabilitySwitches.vue'
import { setCapability, thinkingChoices } from './agentCapabilities'
import type { PinAgent } from './pinAgentApi'
import { usePinAgentStore } from './pinAgentStore'
import { usePinAgentDialog } from './usePinAgentDialog'

const props = defineProps<{ agent?: PinAgent | null; projects: Project[]; catalog: ComposerOptions }>()
const emit = defineEmits<{ created: [id: string] }>()
const open = defineModel<boolean>({ required: true })
const store = usePinAgentStore()
const field = useId()
const { busy, perform } = usePinAgentDialog('pinAgents.saveFailed')
const initial = props.agent
const draft = reactive({
  name: initial?.name ?? '',
  description: initial?.description ?? '',
  projectId: initial?.projectId ?? '',
  model: initial?.model ?? '',
  thinking: initial?.thinking ?? '',
  systemPrompt: initial?.systemPrompt ?? '',
  enabledTools: [...(initial?.enabledTools ?? ['read', 'write', 'bash'])],
  enabledPlugins: [...(initial?.enabledPlugins ?? [])],
  mcpServers: [...(initial?.mcpServers ?? [])],
})

const title = computed(() => t(props.agent ? 'pinAgents.configTitle' : 'pinAgents.new'))
const projects = computed(() => [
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

function plugin(name: string) {
  return computed({
    get: () => draft.enabledPlugins.includes(name),
    set: (enabled: boolean) => { draft.enabledPlugins = setCapability(draft.enabledPlugins, name, enabled) },
  })
}
const arrowJs = plugin('arrow_js')
const a2a = plugin('a2a')
const webhook = plugin('webhook')

function save() {
  const name = draft.name.trim()
  if (!name) return
  const settings = { ...draft, name }
  void perform(async (signal) => {
    const agent = props.agent
    if (agent) {
      await store.update(agent.id, settings)
    } else {
      const result = await store.create(settings)
      if (!signal.aborted) emit('created', result.pinAgent.id)
    }
    if (signal.aborted) return
    notify.success(t(agent ? 'pinAgents.saved' : 'pinAgents.created'))
    open.value = false
  })
}
</script>

<template>
  <UiDialog
    v-model="open"
    class="pin-dialog"
    :label="title"
    :busy="busy"
  >
    <UiSubheading>{{ title }}</UiSubheading>
    <UiForm @submit.prevent="save">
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
      />
      <UiBox class="pin-model-row">
        <UiChoiceDropdown
          v-model="draft.model"
          :label="t('pinAgents.model')"
          :options="models"
          :placeholder="draft.model"
          :disabled="busy"
        />
        <UiChoiceDropdown
          v-model="draft.thinking"
          :label="t('pinAgents.thinking')"
          :options="thinking"
          :disabled="busy"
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
        v-model:a2a="a2a"
        v-model:webhook="webhook"
        :servers="catalog.mcpServers"
        :disabled="busy"
        compact
        pin-agent-mode
      />
      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :disabled="busy || !draft.name.trim()">
          {{ t(agent ? 'pinAgents.save' : 'pinAgents.new') }}
        </UiButton>
      </UiBox>
    </UiForm>
  </UiDialog>
</template>
