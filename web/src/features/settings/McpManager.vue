<script setup lang="ts">
import { useId } from 'vue'

import { t } from '../../shared/i18n'
import UiCheckbox from '../../shared/ui/UiCheckbox.vue'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import { UiBox, UiButton, UiForm, UiInline, UiList, UiListItem, UiSection } from '../../shared/ui/elements'
import type { McpSettings } from './mcpSettingsApi'
import { useMcpSettings } from './useMcpSettings'

const settings = defineModel<McpSettings | null>({ required: true })
const props = defineProps<{ disabled: boolean }>()
const formId = useId()
const {
  open, action, draftName, draftUrl, draftAuth, draftToken, draftClientId, draftClientSecret,
  clearClientSecret, busy, authOptions, retainingToken, retainingClientSecret, dialogTitle,
  edit, confirmRemove, confirmReset, save, removeOrReset, toggleConnection,
} = useMcpSettings(settings, () => props.disabled)
</script>

<template>
  <UiSection :aria-label="t('composer.mcp')" class="settings-card mcp-manager">
    <UiBox v-show="settings" class="mcp-toolbar">
      <UiButton class="outline-button" :disabled="disabled || busy" @click="edit(null)">
        <UiIcon name="add-line" /> {{ t('mcp.add') }}
      </UiButton>
      <UiButton
        v-show="settings?.overridden"
        :disabled="disabled || busy"
        class="outline-button danger"
        @click="confirmReset"
      >
        {{ t('mcp.removeAll') }}
      </UiButton>
    </UiBox>
    <UiBox v-show="settings && !settings.servers.length" class="mcp-empty">
      <UiIcon name="plug-line" />
      <UiInline>{{ t('mcp.empty') }}</UiInline>
    </UiBox>
    <UiList v-show="settings?.servers.length" class="mcp-list">
      <UiListItem v-for="server in settings?.servers ?? []" :key="server.name" class="mcp-row">
        <UiBox class="mcp-detail">
          <UiBox class="mcp-heading">
            <UiInline class="mcp-name">{{ server.name }}</UiInline>
            <UiInline
              class="ui-badge"
              :data-tone="server.oauth ? (server.connected ? 'success' : 'warning') : server.hasToken ? 'info' : 'muted'"
            >
              {{ t(server.oauth
                ? (server.connected ? 'mcp.oauthConnectedLabel' : 'mcp.oauth')
                : server.hasToken ? 'mcp.bearer' : 'mcp.noAuth') }}
            </UiInline>
          </UiBox>
          <UiInline class="mcp-url">{{ server.url }}</UiInline>
        </UiBox>
        <UiBox class="mcp-actions">
          <UiButton
            v-show="server.oauth"
            class="outline-button compact-button"
            :aria-label="t(server.connected ? 'mcp.disconnectNamed' : 'mcp.connectNamed', { name: server.name })"
            :disabled="disabled || busy"
            @click="toggleConnection(server)"
          >
            {{ t(server.connected ? 'mcp.disconnect' : 'mcp.connect') }}
          </UiButton>
          <UiButton
            class="outline-button compact-button"
            :aria-label="t('mcp.editNamed', { name: server.name })"
            :disabled="disabled || busy"
            @click="edit(server)"
          >
            {{ t('mcp.edit') }}
          </UiButton>
          <UiButton
            class="outline-button compact-button danger"
            :aria-label="t('mcp.removeNamed', { name: server.name })"
            :disabled="disabled || busy"
            @click="confirmRemove(server)"
          >
            {{ t('mcp.remove') }}
          </UiButton>
        </UiBox>
      </UiListItem>
    </UiList>

    <UiSideDrawer
      v-if="action === 'edit'"
      v-model="open"
      :title="dialogTitle"
      :busy="busy"
    >
      <UiForm :id="formId" @submit.prevent="save">
        <UiInput
          id="mcp-server-name"
          v-model="draftName"
          :label="t('mcp.name')"
          :disabled="busy"
        />
        <UiInput
          id="mcp-server-url"
          v-model="draftUrl"
          :label="t('mcp.url')"
          :disabled="busy"
        />
        <UiChoiceDropdown
          v-model="draftAuth"
          :label="t('mcp.auth')"
          :options="authOptions"
          :disabled="busy"
          boundary=".drawer-panel"
        />
        <UiBox v-show="draftAuth === 'bearer'" class="form-fields">
          <UiInput
            id="mcp-server-token"
            v-model="draftToken"
            :label="t('mcp.bearer')"
            :placeholder="retainingToken ? t('mcp.keepToken') : undefined"
            :disabled="busy"
            type="password"
            autocomplete="new-password"
          />
        </UiBox>
        <UiBox v-if="draftAuth === 'oauth'" class="form-fields">
          <UiInput
            id="mcp-oauth-client-id"
            v-model="draftClientId"
            :label="t('mcp.oauthClientId')"
            :placeholder="t('mcp.oauthAutomatic')"
            :disabled="busy"
          />
          <UiInput
            v-if="draftClientId.trim()"
            id="mcp-oauth-client-secret"
            v-model="draftClientSecret"
            :label="t('mcp.oauthClientSecret')"
            :placeholder="retainingClientSecret && !clearClientSecret ? t('mcp.keepClientSecret') : undefined"
            :disabled="busy || (!!retainingClientSecret && clearClientSecret)"
            type="password"
            autocomplete="new-password"
          />
          <UiCheckbox
            v-if="retainingClientSecret && !draftClientSecret"
            v-model="clearClientSecret"
            :label="t('mcp.clearClientSecret')"
            :disabled="busy"
          >
            {{ t('mcp.clearClientSecret') }}
          </UiCheckbox>
        </UiBox>
      </UiForm>
      <template #footer>
        <UiBox class="drawer-footer-actions">
          <UiButton class="outline-button" :disabled="busy" @click="open = false">{{ t('mcp.cancel') }}</UiButton>
          <UiButton type="submit" :form="formId" :disabled="disabled || busy">{{ t('mcp.save') }}</UiButton>
        </UiBox>
      </template>
    </UiSideDrawer>
    <UiConfirmDialog
      v-else
      v-model="open"
      :title="dialogTitle"
      :confirm-label="t(action === 'reset' ? 'mcp.removeAll' : 'mcp.remove')"
      :cancel-label="t('mcp.cancel')"
      :confirm-disabled="disabled"
      :busy="busy"
      dismiss-while-busy
      spacing="form"
      @confirm="removeOrReset"
    />
  </UiSection>
</template>

<style lang="less" scoped>
.mcp-toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.mcp-list { display: grid; gap: 10px; list-style: none; margin: 0; padding: 0; }
.mcp-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: 8px 12px;
  padding: 12px 14px;
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--surface-2);
  transition: border-color var(--duration-fast);
}
.mcp-row:is(:hover, :focus-within) { border-color: var(--border-hover); }
.mcp-heading { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 8px; }
.mcp-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-inline-start: auto; }
.mcp-empty {
  display: grid;
  justify-items: center;
  gap: 8px;
  padding: 24px 16px;
  border: 1px dashed var(--border-hover);
  border-radius: var(--radius-lg);
  color: var(--muted);
  font-size: 0.875rem;
  text-align: center;
}
.mcp-empty > .ui-icon { color: var(--muted-icon); font-size: 1.35rem; }
.mcp-detail { display: grid; flex: 1 1 14rem; gap: 4px; min-width: 0; overflow-wrap: anywhere; }
.mcp-name { color: var(--foreground); font-size: 0.875rem; font-weight: 650; }
.mcp-url { color: var(--muted); font-size: 0.8125rem; }
</style>
