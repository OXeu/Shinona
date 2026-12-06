<script setup lang="ts">
import { t } from '../../shared/i18n'
import UiCheckbox from '../../shared/ui/UiCheckbox.vue'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import { UiBox, UiButton, UiForm, UiInline, UiList, UiListItem, UiSection } from '../../shared/ui/elements'
import type { McpSettings } from './mcpSettingsApi'
import { useMcpSettings } from './useMcpSettings'

const settings = defineModel<McpSettings | null>({ required: true })
const props = defineProps<{ disabled: boolean }>()
const {
  open, action, draftName, draftUrl, draftAuth, draftToken, draftClientId, draftClientSecret,
  clearClientSecret, busy, authOptions, retainingToken, retainingClientSecret, dialogTitle,
  edit, confirmRemove, confirmReset, save, removeOrReset, toggleConnection,
} = useMcpSettings(settings, () => props.disabled)
</script>

<template>
  <UiSection :aria-label="t('composer.mcp')" class="mcp-manager">
    <UiBox v-show="settings" class="mcp-actions">
      <UiButton :disabled="disabled || busy" @click="edit(null)">{{ t('mcp.add') }}</UiButton>
      <UiButton
        v-show="settings?.overridden"
        :disabled="disabled || busy"
        class="secondary-button"
        @click="confirmReset"
      >
        {{ t('mcp.removeAll') }}
      </UiButton>
    </UiBox>
    <UiBox v-show="settings && !settings.servers.length" class="mcp-empty">{{ t('mcp.empty') }}</UiBox>
    <UiList v-show="settings?.servers.length" class="mcp-list">
      <UiListItem v-for="server in settings?.servers ?? []" :key="server.name" class="mcp-row">
        <UiBox class="mcp-detail">
          <UiInline class="mcp-name">{{ server.name }}</UiInline>
          <UiInline>{{ server.url }}</UiInline>
          <UiInline>
            {{ t(server.oauth
              ? (server.connected ? 'mcp.oauthConnectedLabel' : 'mcp.oauth')
              : server.hasToken ? 'mcp.bearer' : 'mcp.noAuth') }}
          </UiInline>
        </UiBox>
        <UiBox class="mcp-actions">
          <UiButton
            v-show="server.oauth"
            class="secondary-button"
            :aria-label="t(server.connected ? 'mcp.disconnectNamed' : 'mcp.connectNamed', { name: server.name })"
            :disabled="disabled || busy"
            @click="toggleConnection(server)"
          >
            {{ t(server.connected ? 'mcp.disconnect' : 'mcp.connect') }}
          </UiButton>
          <UiButton
            class="secondary-button"
            :aria-label="t('mcp.editNamed', { name: server.name })"
            :disabled="disabled || busy"
            @click="edit(server)"
          >
            {{ t('mcp.edit') }}
          </UiButton>
          <UiButton
            class="secondary-button"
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
      <UiForm @submit.prevent="save">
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
        />
        <UiBox v-show="draftAuth === 'bearer'">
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
        <UiBox v-if="draftAuth === 'oauth'">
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
        <UiBox class="form-actions">
          <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('mcp.cancel') }}</UiButton>
          <UiButton type="submit" :disabled="disabled || busy">{{ t('mcp.save') }}</UiButton>
        </UiBox>
      </UiForm>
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
.mcp-list {
  display: grid;
  gap: 8px;
  list-style: none;
  margin: 12px 0 0;
  padding: 0;
}
.mcp-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--radius-card);
  background: var(--surface-2);
}
.mcp-row .secondary-button { background: var(--surface); }
.mcp-row .secondary-button:hover:not(:disabled) { background: var(--selection-bg); }
.mcp-actions { display: flex; flex-wrap: wrap; gap: 6px; }
.mcp-empty {
  display: grid;
  place-items: center;
  block-size: 9rem;
  margin-block-start: 12px;
  padding: 12px;
  color: var(--muted);
  text-align: center;
}
.mcp-detail { display: grid; gap: 2px; min-width: 0; color: var(--muted); overflow-wrap: anywhere; }
.mcp-name { color: var(--foreground); font-weight: 600; }
</style>
