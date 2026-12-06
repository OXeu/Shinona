<script setup lang="ts">
import { computed, ref, useTemplateRef } from 'vue'

import { formatCompactTokens, formatNumber } from '../../shared/formatters'
import { t } from '../../shared/i18n'
import UiDropdown from '../../shared/ui/UiDropdown.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiImagePicker from '../../shared/ui/UiImagePicker.vue'
import UiTextarea from '../../shared/ui/UiTextarea.vue'
import { UiBox, UiButton, UiForm, UiImage, UiInline } from '../../shared/ui/elements'
import type { ManagedComposerSettings, ManagedComposerPatch } from './useManagedComposer'
import { useManagedComposer } from './useManagedComposer'
import ComposerConfigOptions from './ComposerConfigOptions.vue'
import ComposerPluginSelector from './ComposerPluginSelector.vue'
import PendingMessages from './PendingMessages.vue'
import { resolveComposerDefaults, runningAction } from './composerPreferences'
import type { ComposerSelection } from './composerPreferences'
import type {
  AgentSession, ComposerAction, ComposerDefaults, ComposerOptions, ComposerPayload, ComposerRunOptions,
  ImageAttachment, PendingAction, PendingMessage,
} from './sessionModels'
import { useSessionStore } from './sessionStore'
import { useComposerAttachments } from './useComposerAttachments'

const props = defineProps<{
  session: AgentSession | null
  catalog: ComposerOptions
  busy: boolean
  draft?: boolean
  draftLocked?: boolean
  savingDefaults: boolean
  pinAgent?: ManagedComposerSettings | null
  pinAgentSaving?: boolean
}>()
const emit = defineEmits<{
  send: [action: ComposerAction, payload: ComposerPayload]
  stop: [id: string]
  pending: [message: PendingMessage, action: PendingAction, runId: string | undefined, options: ComposerRunOptions]
  copy: [prompt: string, attachments?: string[]]
  error: [message: string]
  saveDefaults: [options: ComposerDefaults]
  updatePinAgent: [patch: ManagedComposerPatch]
}>()
const prompt = defineModel<string>({ required: true })
const images = defineModel<ImageAttachment[]>('images', { required: true })
const store = useSessionStore()
const sessionId = computed(() => props.session?.id ?? null)
const selection = computed(() => store.composerSelection(sessionId.value))
const lastOptions = computed(() => props.session?.lastOptions)
const pinned = useManagedComposer(() => props.pinAgent, (patch) => emit('updatePinAgent', patch))
const { enabledTools, enabledPlugins } = pinned
const mcp = computed({
  get: () => props.pinAgent ? props.pinAgent.mcpServers ?? [] : selection.value.mcpServers ?? lastOptions.value?.mcpServers ?? [],
  set: (mcpServers: string[]) => {
    if (props.pinAgent) emit('updatePinAgent', { mcpServers })
    else choose({ mcpServers })
  },
})
const arrowJs = computed({
  get: () => props.pinAgent ? pinned.arrowJs.value : selection.value.arrowJs ?? lastOptions.value?.arrowJs ?? false,
  set: (enabled: boolean) => {
    if (props.pinAgent) pinned.arrowJs.value = enabled
    else choose({ arrowJs: enabled })
  },
})
const { reading, paste, drop, attach, remove } = useComposerAttachments(images, () => props.busy, (message) => emit('error', message))
const actionMenu = useTemplateRef('actionMenu')
const actionMenuOpen = ref(false)

const defaults = computed(() => resolveComposerDefaults(props.catalog))
const selectedModel = computed(() => {
  if (props.pinAgent) return props.pinAgent.model || defaults.value.model
  const model = selectedOption('model')
  const { models, modelsLoading } = props.catalog
  return modelsLoading || !models.length || models.some(({ id }) => id === model) ? model : defaults.value.model
})
const permission = computed({
  get: () => props.pinAgent ? 'WORKSPACE' : selectedOption('permission'),
  set: (permission: string) => choose({ permission }),
})
const thinking = computed({
  get: () => props.pinAgent ? props.pinAgent.thinking || defaults.value.thinking : selectedOption('thinking'),
  set: (thinking: string) => choose({ thinking }),
})
const runOptions = computed<ComposerRunOptions>(() => ({
  model: selectedModel.value,
  permission: permission.value,
  thinking: thinking.value,
  mcpServers: permission.value === 'READ_ONLY' ? [] : props.catalog.mcpServers.filter(name => mcp.value.includes(name)),
  arrowJs: arrowJs.value,
  ...(props.pinAgent ? pinned.options.value : {}),
}))
defineExpose({ runOptions })

const turns = computed(() => {
  const { turns = [], earlierTurn } = props.session ?? {}
  return earlierTurn ? [earlierTurn, ...turns] : turns
})
const active = computed(() => turns.value.find((turn) => turn.status === 'RUNNING'))
const queued = computed(() => turns.value.filter((turn) => turn.status === 'QUEUED' && !turn.startedAt)
  .sort((a, b) => a.sequence - b.sequence))
const pending = computed<PendingMessage[]>(() => {
  const turn = active.value
  const steering = turn?.steering.flatMap((message) => message.delivered || !message.id ? [] : [{
    kind: 'steering' as const, id: message.id, runId: turn.id, prompt: message.text,
  }]) ?? []
  return [...steering, ...queued.value.map(({ id, prompt, attachments }) => ({ kind: 'queue' as const, id, prompt, attachments }))]
})
const stopTarget = computed(() => active.value ?? queued.value[0])
const hasDraft = computed(() => !!prompt.value.trim() || images.value.length > 0)
const primaryAction = computed<ComposerAction | 'stop'>(() => {
  if (stopTarget.value && !hasDraft.value) return 'stop'
  return props.session?.active ? 'queue' : 'send'
})
const keyboardAction = computed<ComposerAction>(() => {
  if (!props.session?.active) return 'send'
  return active.value && !images.value.length ? runningAction.value : 'queue'
})
const actionMenuAvailable = computed(() => primaryAction.value === 'queue' && canSend('queue'))
const contextUsage = computed(() => {
  const running = active.value
  const model = running ? running.model || props.catalog.defaultModel : selectedModel.value
  const matching = turns.value.filter(turn => (turn.model || props.catalog.defaultModel) === model)
  const live = running?.liveContext
  return {
    tokens: (live && !live.estimated ? live.tokens : 0) ||
      matching.findLast(turn => turn.contextTokens > 0)?.contextTokens || 0,
    window: props.catalog.models.find(entry => entry.id === model)?.contextWindow || live?.window ||
      matching.findLast(turn => turn.contextWindow > 0)?.contextWindow || 0,
  }
})
const usage = computed(() => {
  const { tokens, window } = contextUsage.value
  if (!tokens) return ''
  const used = formatNumber(tokens)
  return window ? t('composer.contextUsage', { used, total: formatNumber(window) }) : t('composer.contextTokens', { used })
})
const usageValue = computed(() => {
  const { tokens, window } = contextUsage.value
  if (!tokens) return ''
  const used = formatCompactTokens(tokens)
  return window ? `${used}/${formatCompactTokens(window)}` : used
})

function selectedOption(key: keyof ComposerDefaults) {
  const selected = selection.value[key]
  return selected === null ? defaults.value[key] : selected || lastOptions.value?.[key] || defaults.value[key]
}

function choose(patch: ComposerSelection) {
  store.chooseComposerOptions(sessionId.value, patch)
}

function resetOptions() {
  choose({ model: null, permission: null, thinking: null })
}

function label(action: ComposerAction | 'stop') {
  if (action === 'stop') return t('composer.stop')
  if (action === 'steer') return t('composer.steer')
  return t(action === 'queue' ? 'composer.queue' : 'chat.send')
}

function canSend(action: ComposerAction) {
  if ((!props.session && !props.draft) || props.busy || reading.value) return false
  return action === 'steer'
    ? !!active.value && !!prompt.value.trim() && !images.value.length
    : hasDraft.value
}

function send(action: ComposerAction) {
  if (!canSend(action)) return
  emit('send', action, { ...runOptions.value, images: images.value })
}

function stop() {
  if (!props.busy && stopTarget.value) emit('stop', stopTarget.value.id)
}

function submit() {
  const action = primaryAction.value
  if (action === 'stop') stop()
  else send(action)
}

function openActionMenu(event: MouseEvent | KeyboardEvent) {
  if (!actionMenuAvailable.value || !(event.currentTarget instanceof HTMLElement)) return
  if (event instanceof KeyboardEvent && event.key !== 'ContextMenu' && !(event.shiftKey && event.key === 'F10')) return
  event.preventDefault()
  actionMenu.value?.openFrom(event.currentTarget, event instanceof MouseEvent ? event.clientX : undefined)
}

function keydown(event: KeyboardEvent) {
  if (event.key !== 'Enter' || event.shiftKey || event.isComposing) return
  event.preventDefault()
  send(keyboardAction.value)
}


function chooseAction(action: ComposerAction | 'stop', close: (restoreFocus?: boolean) => void) {
  close(true)
  if (action === 'stop') stop()
  else send(action)
}
</script>

<template>
  <PendingMessages
    :messages="pending"
    :has-active-turn="!!active"
    :busy="busy"
    @action="(message, action) => emit('pending', message, action, active?.id, runOptions)"
    @copy="(text, attachments) => emit('copy', text, attachments)"
  />
  <UiForm
    class="chat-composer ui-form--custom"
    @submit.prevent="submit"
    @dragover.prevent
    @drop.prevent="drop"
  >
    <UiBox v-show="images.length" class="composer-images">
      <UiBox
        v-for="(image, index) in images"
        :key="index"
        class="composer-image"
      >
        <UiImage :src="'data:' + image.mediaType + ';base64,' + image.data" :alt="image.name" />
        <UiIconButton
          icon="close-line"
          :label="t('composer.removeImage', { name: image.name })"
          :disabled="busy"
          @click="remove(index)"
        />
      </UiBox>
    </UiBox>
    <UiTextarea
      id="agent-prompt"
      v-model="prompt"
      :label="t('chat.prompt')"
      :placeholder="t('chat.placeholder')"
      :disabled="draftLocked"
      rows="2"
      @keydown="keydown"
      @paste="paste"
    />
    <UiBox class="composer-toolbar">
      <UiBox class="composer-tools">
        <UiImagePicker :label="t('composer.attach')" :disabled="busy || reading || images.length >= 4" @files="attach" />
        <ComposerPluginSelector
          v-model="mcp"
          v-model:arrow-js="arrowJs"
          v-model:enabled-tools="enabledTools"
          v-model:enabled-plugins="enabledPlugins"
          :servers="catalog.mcpServers"
          :pin-agent-mode="!!pinAgent"
          :saving="pinAgentSaving"
          :mcp-disabled="permission === 'READ_ONLY'"
          :disabled="busy && !pinAgentSaving"
        />
        <ComposerConfigOptions
          v-if="!pinAgent"
          v-model:permission="permission"
          v-model:thinking="thinking"
          :model-value="selectedModel"
          :models="catalog.models"
          :defaults="catalog.defaults"
          :saving-defaults="savingDefaults"
          @update:model-value="choose({ model: $event })"
          @save-defaults="emit('saveDefaults', $event)"
          @reset="resetOptions"
        />
      </UiBox>
      <UiBox class="composer-submit">
        <UiInline
          v-show="usageValue"
          class="composer-context"
          :title="usage"
          :aria-label="usage"
        >
          {{ usageValue }}
        </UiInline>
        <UiBox class="composer-action">
          <UiButton
            type="submit"
            class="composer-send"
            :data-action="primaryAction"
            :title="label(primaryAction)"
            :aria-label="label(primaryAction)"
            :aria-expanded="actionMenuAvailable ? actionMenuOpen : undefined"
            :aria-keyshortcuts="actionMenuAvailable ? 'Shift+F10' : undefined"
            :disabled="primaryAction === 'stop' ? busy : !canSend(primaryAction)"
            @contextmenu="openActionMenu"
            @keydown="openActionMenu"
          >
            <UiIcon :name="primaryAction === 'stop' ? 'stop-circle-line' : primaryAction === 'queue' ? 'list-check-3' : 'arrow-up-line'" />
          </UiButton>
          <UiDropdown
            v-show="actionMenuAvailable"
            ref="actionMenu"
            :label="t('composer.otherAction')"
            :disabled="!actionMenuAvailable"
            boundary=".composer-toolbar"
            side="top"
            floating
            @open-change="actionMenuOpen = $event"
          >
            <template #trigger>
              <UiBox class="composer-action-icon">
                <UiIcon name="arrow-up-s-line" />
              </UiBox>
            </template>
            <template #default="{ close }">
              <UiButton class="menu-item" @click="chooseAction('queue', close)">{{ label('queue') }}</UiButton>
              <UiButton class="menu-item" :disabled="!canSend('steer')" @click="chooseAction('steer', close)">
                {{ label('steer') }}
              </UiButton>
              <UiButton class="menu-item" :disabled="!stopTarget" @click="chooseAction('stop', close)">{{ label('stop') }}</UiButton>
            </template>
          </UiDropdown>
        </UiBox>
      </UiBox>
    </UiBox>
  </UiForm>
</template>

<style lang="less" scoped>
.composer-toolbar, .composer-tools, .composer-submit {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
}
.composer-toolbar { justify-content: space-between; }
.composer-context {
  display: flex;
  align-items: center;
  gap: 4px;
  min-height: 32px;
  padding: 0 6px;
  color: var(--muted);
  font-size: 0.8125rem;
  border-radius: var(--radius-sm);
}
.composer-context { font-variant-numeric: tabular-nums; white-space: nowrap; }
.composer-action { display: flex; align-items: center; gap: 2px; }
.composer-action-icon {
  display: grid;
  width: 22px;
  height: 34px;
  place-items: center;
  border-radius: var(--radius-full);
  color: var(--muted);
  font-size: 1rem;
}
.composer-action-icon:hover { background: var(--sidebar-bg); color: var(--foreground); }
.composer-send {
  display: grid;
  width: 34px;
  height: 34px;
  place-items: center;
  padding: 0;
  border-radius: var(--radius-full);
  font-size: 1.05rem;
}
.composer-send[data-action='stop'] { color: var(--foreground); background: transparent; border-color: var(--border); }
.composer-images { display: flex; gap: 8px; flex-wrap: wrap; margin-bottom: 6px; }
.composer-image { position: relative; }
.composer-image img { display: block; width: 66px; height: 56px; object-fit: cover; border-radius: var(--radius-md); }
.composer-image button { position: absolute; top: 0; right: 0; min-width: 24px; height: 24px; background: var(--elevated); }
</style>
