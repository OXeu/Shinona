<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from 'vue'

import { messageFor } from '../../shared/errors'
import { t } from '../../shared/i18n'
import type { MessageKey } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiDisclosure from '../../shared/ui/UiDisclosure.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiSwitch from '../../shared/ui/UiSwitch.vue'
import { UiBox, UiButton, UiForm, UiInline, UiSection, UiSubheading } from '../../shared/ui/elements'
import InstanceSettingField from './InstanceSettingField.vue'
import McpManager from './McpManager.vue'
import type { McpSettings } from './mcpSettingsApi'
import { settingsApi } from './settingsApi'
import type { SettingField } from './settingsApi'

const props = defineProps<{ fields: SettingField[]; saving: boolean; section: string }>()
const mcp = defineModel<McpSettings | null>('mcp', { required: true })
const emit = defineEmits<{ save: [changes: { key: string; value: string | null }[]] }>()

const groups: Partial<Record<string, { label: MessageKey; fields: Record<string, MessageKey> }>> = {
  sandbox: { label: 'workspace.sandbox', fields: {} },
  model: { label: 'settings.model', fields: {
    modelBaseUrl: 'composer.baseUrl', modelApiKey: 'settings.modelKey',
  } },
  mcp: { label: 'composer.mcp', fields: {} },
  oauth: { label: 'auth.oauth', fields: {
    oauthIssuer: 'settings.issuer', oauthClientId: 'settings.clientId', oauthClientSecret: 'settings.clientSecret',
  } },
  network: { label: 'settings.network', fields: {} },
}
const e2bFields: Record<string, MessageKey> = {
  e2bApiKey: 'settings.e2bKey', e2bTemplate: 'settings.e2bTemplate', e2bBaseUrl: 'settings.e2bBaseUrl',
  e2bTimeout: 'sandbox.timeout',
}
const connectionFields: Record<string, MessageKey> = {
  e2bProxyUrl: 'settings.e2bProxy', e2bDomain: 'settings.e2bDomain',
  e2bApiVersion: 'settings.e2bApiVersion',
  e2bWorkspaceUser: 'settings.e2bWorkspaceUser',
  e2bWorkDirectory: 'settings.e2bWorkDirectory',
}
const group = computed(() => groups[props.section])
const drafts = reactive<Record<string, string | null>>({})

function labeledFields(labels: Record<string, MessageKey>) {
  return Object.entries(labels).flatMap(([key, label]) => {
    const field = props.fields.find((item) => item.key === key)
    return field ? [{ field, label }] : []
  })
}
const displayedFields = computed(() => labeledFields(group.value?.fields ?? {}))
const e2b = computed(() => props.section === 'sandbox' ? labeledFields(e2bFields) : [])
const connection = computed(() => props.section === 'sandbox' ? labeledFields(connectionFields) : [])
const timeoutField = computed(() => props.fields.find((field) => field.key === 'e2bOnTimeout'))
const timeoutOptions = computed(() => [
  { value: 'pause', label: t('sandbox.pause') },
  { value: 'kill', label: t('sandbox.kill') },
])
const modelsField = computed(() => props.fields.find((field) => field.key === 'modelId'))
const selectedModel = computed(() => drafts.modelId === undefined ? modelsField.value?.value ?? '' : drafts.modelId ?? '')
const allowAdminPrivateField = computed(() => props.fields.find((field) => field.key === 'allowAdminPrivateEndpoints'))
const allowAdminPrivatePendingReset = computed(() => drafts.allowAdminPrivateEndpoints === null)
const allowAdminPrivate = computed(() =>
  (drafts.allowAdminPrivateEndpoints ?? allowAdminPrivateField.value?.value) === 'true',
)
const showNetworkReset = computed(() =>
  Boolean(allowAdminPrivateField.value?.overridden) && !allowAdminPrivatePendingReset.value,
)
const fetching = ref(false)
const fetched = ref<{ value: string; label: string }[]>([])
const fetchRequest = new AbortController()
const dirty = computed(() => Object.keys(drafts).length > 0)

watch([() => props.fields, () => props.section], () => {
  for (const key of Object.keys(drafts)) updateDraft(key, undefined)
})

function updateDraft(key: string, next: string | null | undefined) {
  if (key === 'modelBaseUrl' || key === 'modelApiKey') fetched.value = []
  if (next === undefined) delete drafts[key]
  else drafts[key] = next
}

function edit(field: SettingField, next: string) {
  updateDraft(field.key, next === (field.value ?? '') ? undefined : next)
}

function toggleAllowAdminPrivate(next: boolean) {
  if (allowAdminPrivateField.value) edit(allowAdminPrivateField.value, next ? 'true' : 'false')
}

function resetAllowAdminPrivate() {
  updateDraft('allowAdminPrivateEndpoints', null)
}

async function fetchModels() {
  if (fetching.value || props.saving) return
  fetching.value = true
  try {
    const fetchModels = await settingsApi.fetchModels(
      drafts.modelBaseUrl === null ? '' : drafts.modelBaseUrl,
      drafts.modelApiKey === null ? '' : drafts.modelApiKey,
      fetchRequest.signal,
    )
    fetched.value = fetchModels.map(({ id }) => ({ value: id, label: id }))
    if (!fetchRequest.signal.aborted) {
      notify.success(t(fetchModels.length ? 'composer.modelsLoaded' : 'composer.noModels'))
    }
  } catch (error) {
    if (!fetchRequest.signal.aborted) notify.error(messageFor(error, 'composer.modelsFailed'))
  } finally {
    fetching.value = false
  }
}

onUnmounted(() => fetchRequest.abort())

function save() {
  emit('save', Object.entries(drafts).map(([key, value]) => ({ key, value })))
}
</script>

<template>
  <UiSection
    v-show="group && (section === 'mcp' ? mcp : props.fields.length)"
    class="settings-card"
    :aria-label="group ? t(group.label) : undefined"
  >
    <McpManager
      v-show="section === 'mcp'"
      v-model="mcp"
      :disabled="saving || fetching"
    />
    <UiForm v-show="section !== 'mcp'" @submit.prevent="save">
      <InstanceSettingField
        v-for="{ field, label } in displayedFields"
        :key="field.key"
        :field="field"
        :label="t(label)"
        :reset-label="section === 'model' ? t('settings.clearValue') : undefined"
        :draft="drafts[field.key]"
        :disabled="saving || fetching"
        @edit="edit(field, $event)"
        @clear="updateDraft(field.key, '')"
        @reset="updateDraft(field.key, null)"
      />
      <UiSection v-show="e2b.length" class="provider-fields form-fields" :aria-label="t('sandbox.e2b')">
        <UiSubheading>{{ t('sandbox.e2b') }}</UiSubheading>
        <InstanceSettingField
          v-for="{ field, label } in e2b"
          :key="field.key"
          :field="field"
          :label="t(label)"
          :draft="drafts[field.key]"
          :disabled="saving || fetching"
          @edit="edit(field, $event)"
          @clear="updateDraft(field.key, '')"
          @reset="updateDraft(field.key, null)"
        />
        <UiBox class="settings-field">
          <UiChoiceDropdown
            :label="t('sandbox.onTimeout')"
            :options="timeoutOptions"
            :model-value="drafts.e2bOnTimeout === null ? '' : drafts.e2bOnTimeout || timeoutField?.value || 'pause'"
            :placeholder="t('settings.useStartup')"
            :disabled="saving || fetching"
            @update:model-value="timeoutField && edit(timeoutField, $event)"
          />
          <UiBox class="settings-input-actions">
            <UiButton
              v-show="timeoutField?.overridden && drafts.e2bOnTimeout !== null"
              class="secondary-button"
              :disabled="saving || fetching"
              @click="updateDraft('e2bOnTimeout', null)"
            >
              {{ t('settings.useStartup') }}
            </UiButton>
          </UiBox>
        </UiBox>
        <UiDisclosure class="connection-details">
          <template #summary>
            <UiIcon name="arrow-right-s-line" /> {{ t('settings.e2bConnection') }}
          </template>
          <UiBox class="form-fields">
            <InstanceSettingField
              v-for="{ field, label } in connection"
              :key="field.key"
              :field="field"
              :label="t(label)"
              :draft="drafts[field.key]"
              :disabled="saving || fetching"
              @edit="edit(field, $event)"
              @reset="updateDraft(field.key, null)"
            />
          </UiBox>
        </UiDisclosure>
      </UiSection>
      <UiBox v-show="section === 'model'" class="form-fields">
        <UiChoiceDropdown
          :label="t('settings.defaultModel')"
          :options="fetched"
          :model-value="selectedModel"
          :placeholder="selectedModel || undefined"
          :disabled="saving || fetching"
          @update:model-value="modelsField && edit(modelsField, $event)"
        />
        <UiBox class="settings-input-actions">
          <UiButton class="secondary-button" :disabled="saving || fetching" @click="fetchModels">
            {{ t(fetching ? 'composer.fetchingModels' : 'composer.fetchModels') }}
          </UiButton>
          <UiButton
            v-show="modelsField?.overridden && drafts.modelId !== null"
            class="secondary-button"
            :disabled="saving || fetching"
            @click="updateDraft('modelId', null)"
          >
            {{ t('settings.clearValue') }}
          </UiButton>
        </UiBox>
      </UiBox>
      <UiBox
        v-if="section === 'network' && allowAdminPrivateField"
        class="settings-field network-setting"
        :data-reset-pending="allowAdminPrivatePendingReset || undefined"
      >
        <UiSwitch
          class="network-switch"
          :model-value="allowAdminPrivate"
          :label="t('settings.allowAdminPrivateEndpoints')"
          :description="t('settings.allowAdminPrivateEndpointsDescription')"
          :disabled="saving || fetching"
          @update:model-value="toggleAllowAdminPrivate"
        />
        <UiBox v-if="showNetworkReset || allowAdminPrivatePendingReset" class="settings-input-actions network-setting-actions">
          <UiButton
            v-if="showNetworkReset"
            class="secondary-button"
            :disabled="saving || fetching"
            @click="resetAllowAdminPrivate"
          >
            {{ t('settings.useStartup') }}
          </UiButton>
          <UiInline v-if="allowAdminPrivatePendingReset" class="settings-card-description">
            {{ t('settings.startupPending') }}
          </UiInline>
        </UiBox>
      </UiBox>
      <UiBox class="form-actions">
        <UiButton type="submit" :disabled="!dirty || saving || fetching">{{ t(saving ? 'settings.saving' : 'settings.save') }}</UiButton>
      </UiBox>
    </UiForm>
  </UiSection>
</template>

<style lang="less" scoped>
.provider-fields { padding-block-start: 4px; }
:deep(.settings-input-actions) { display: flex; flex-wrap: wrap; gap: 4px; }
:deep(.settings-field .settings-input-actions > .secondary-button) { margin-block-start: 6px; }
.connection-details :deep(summary) { display: flex; align-items: center; gap: 4px; color: var(--muted); padding-block: 6px; }
.connection-details[open] :deep(summary .ui-icon) { transform: rotate(90deg); }
.network-switch { margin-inline: -10px; width: calc(100% + 20px); border-radius: var(--radius-sm); }
.network-switch :deep(.ui-switch-text) { gap: 4px; font-weight: 500; }
.network-switch :deep(.ui-switch-description) { line-height: 1.5; }
.network-setting[data-reset-pending] .network-switch :deep(.ui-switch-track) { opacity: 0.6; }
.network-setting-actions { align-items: center; margin-block-start: 6px; }
.network-setting-actions > .secondary-button { margin-block-start: 0; }
</style>
