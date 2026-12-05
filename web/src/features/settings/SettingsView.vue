<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { useAsyncAction } from '../../shared/useAsyncAction'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiLanguagePicker from '../../shared/ui/UiLanguagePicker.vue'
import { UiBox, UiButton, UiHeading, UiNav, UiSection, UiSubheading } from '../../shared/ui/elements'
import { runningAction, setRunningAction } from '../sessions/composerPreferences'
import InstanceSettings from './InstanceSettings.vue'
import NotificationSettingsSection from './NotificationSettingsSection.vue'
import SSHServerSettings from './SSHServerSettings.vue'
import type { McpSettings } from './mcpSettingsApi'
import { settingsApi } from './settingsApi'
import type { SettingField, SSHServer } from './settingsApi'

type Section = 'preferences' | 'model' | 'sandbox' | 'ssh' | 'mcp' | 'oauth' | 'notifications'

const { busy: savingInstance, signal, perform } = useAsyncAction('settings.saveFailed')
const fields = ref<SettingField[]>([])
const modelFields = ref<SettingField[]>([])
const sshServers = ref<SSHServer[]>([])
const mcp = ref<McpSettings | null>(null)
const route = useRoute()
const router = useRouter()
const active = ref<Section>(route.query.section === 'ssh' ? 'ssh' : 'preferences')
const sections = computed(() => {
  const administrator = fields.value.length > 0
  const entries: { id: Section; label: string; visible: boolean }[] = [
    { id: 'preferences', label: t('settings.preferences'), visible: true },
    { id: 'notifications', label: t('notifications.title'), visible: true },
    { id: 'model', label: t('settings.model'), visible: modelFields.value.length > 0 },
    { id: 'sandbox', label: t('workspace.sandbox'), visible: administrator },
    { id: 'ssh', label: t('ssh.servers'), visible: true },
    { id: 'mcp', label: t('composer.mcp'), visible: mcp.value !== null },
    { id: 'oauth', label: t('settings.singleSignOn'), visible: administrator },
  ]
  return entries.filter(({ visible }) => visible)
})
const runningActions = computed(() => [
  { value: 'queue', label: t('composer.queue') },
  { value: 'steer', label: t('composer.steer') },
])
async function load() {
  const response = await settingsApi.load(signal)
  fields.value = response.applicationSettings
  modelFields.value = response.modelSettings
  mcp.value = response.mcpSettings
  sshServers.value = response.sshServers
}

onMounted(async () => {
  try {
    await load()
    const { mcpOAuth, ...query } = route.query
    if (!signal.aborted && (mcpOAuth === 'connected' || mcpOAuth === 'failed')) {
      if (mcp.value) active.value = 'mcp'
      if (mcpOAuth === 'connected') notify.success(t('mcp.oauthConnected'))
      else notify.error(t('mcp.oauthFailed'))
      await router.replace({ query })
    }
  } catch {
    if (!signal.aborted) notify.error(t('settings.loadFailed'))
  }
})

function saveInstance(changes: { key: string; value: string | null }[]) {
  if (!changes.length) return
  return perform(async (signal) => {
    if (active.value === 'model') {
      const updateModelSettings = await settingsApi.saveModel(changes, signal)
      modelFields.value = updateModelSettings
    } else {
      const updateApplicationSettings = await settingsApi.save(changes, signal)
      fields.value = updateApplicationSettings
    }
    if (!signal.aborted) notify.success(t('settings.saved'))
    try {
      await load()
    } catch {
      if (!signal.aborted) notify.error(t('settings.refreshFailed'))
    }
  })
}
</script>

<template>
  <UiBox class="page">
    <UiHeading class="settings-heading">{{ t('nav.settings') }}</UiHeading>
    <UiNav class="settings-nav" :aria-label="t('settings.sections')">
      <UiButton
        v-for="section in sections"
        :key="section.id"
        class="settings-tab"
        :aria-pressed="active === section.id"
        @click="active = section.id"
      >
        {{ section.label }}
      </UiButton>
    </UiNav>
    <UiSection v-show="active === 'preferences'" class="settings-card" :aria-label="t('settings.preferences')">
      <UiBox class="settings-card-header">
        <UiSubheading>{{ t('settings.preferences') }}</UiSubheading>
      </UiBox>
      <UiLanguagePicker />
      <UiChoiceDropdown
        :label="t('composer.runningDefault')"
        :model-value="runningAction"
        :options="runningActions"
        @update:model-value="setRunningAction"
      />
    </UiSection>
    <NotificationSettingsSection v-if="active === 'notifications'" />
    <SSHServerSettings v-model="sshServers" :active="active === 'ssh'" />
    <InstanceSettings
      :key="active === 'model' ? 'model' : 'instance'"
      v-model:mcp="mcp"
      :section="active"
      :fields="active === 'model' ? modelFields : fields"
      :saving="savingInstance"
      @save="saveInstance"
    />
  </UiBox>
</template>

<style lang="less" scoped>
.settings-heading { margin-bottom: 1rem; }
.settings-nav {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  padding-bottom: 8px;
  margin-bottom: 16px;
}
.settings-tab {
  padding: 6px 11px;
  border: 1px solid transparent;
  border-radius: var(--radius-md);
  color: var(--muted);
  background: transparent;
}
.settings-tab:hover { color: var(--foreground); background: var(--selection-bg); }
.settings-tab[aria-pressed='true'] {
  border-color: var(--border);
  color: var(--foreground);
  background: var(--surface);
}
</style>
