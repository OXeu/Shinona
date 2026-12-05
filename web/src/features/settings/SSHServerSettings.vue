<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { useAsyncAction } from '../../shared/useAsyncAction'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiFilePicker from '../../shared/ui/UiFilePicker.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiSecretPaste from '../../shared/ui/UiSecretPaste.vue'
import UiTooltip from '../../shared/ui/UiTooltip.vue'
import { UiBox, UiButton, UiForm, UiInline, UiList, UiListItem, UiSection, UiSubheading } from '../../shared/ui/elements'
import { settingsApi } from './settingsApi'
import type { SSHServer, SSHServerInput } from './settingsApi'

const props = defineProps<{ active: boolean }>()
const servers = defineModel<SSHServer[]>({ required: true })
const prefix = useId()
const draft = ref<SSHServerInput>()
const removing = ref<SSHServer>()
const removeOpen = ref(false)
const { busy, perform } = useAsyncAction('settings.saveFailed')
const testing = ref<SSHServer>()
const readingKey = ref(false)
const maxKeyBytes = 64 << 10
const hostFingerprintCommand = 'ssh-keygen -l -E sha256 -f /etc/ssh/ssh_host_ed25519_key.pub'
const canTest = computed(() => !!draft.value?.address.trim() &&
  !!draft.value.user.trim() && !!draft.value.hostFingerprint.trim() && (!!draft.value.id || !!draft.value.privateKey.trim()))
const drawerOpen = computed({
  get: () => !!draft.value,
  set: (open) => { if (!open) draft.value = undefined },
})
const canSave = computed(() => canTest.value && !!draft.value?.name.trim())

function edit(server?: SSHServer) {
  draft.value = {
    id: '', name: '', address: '', user: '', hostFingerprint: '', template: '',
    ...server, privateKey: '',
  }
}

async function readKey(file: File) {
  const input = draft.value
  if (!input || readingKey.value) return
  readingKey.value = true
  try {
    if (file.size > maxKeyBytes) throw new Error('key is too large')
    const key = await file.text()
    if (draft.value === input && props.active) input.privateKey = key
  } catch {
    if (props.active) notify.error(t('ssh.readKeyFailed'))
  } finally {
    readingKey.value = false
  }
}

function save() {
  const input = draft.value
  if (!input || !canSave.value) return
  return perform(async (signal) => {
    const saved = await settingsApi.saveSSHServer(input, signal)
    if (signal.aborted) return
    servers.value = [...servers.value.filter((server) => server.id !== saved.id), saved]
      .sort((a, b) => a.name.localeCompare(b.name))
    draft.value = undefined
    notify.success(t('settings.saved'))
  })
}

function testConnection(server: SSHServer, privateKey = '') {
  if (readingKey.value) return
  return perform(async (signal) => {
    testing.value = server
    try {
      await settingsApi.testSSHServer({ ...server, privateKey }, signal)
      if (!signal.aborted) notify.success(t('ssh.testSucceeded'))
    } finally {
      testing.value = undefined
    }
  }, 'ssh.testFailed')
}

function testDraft() {
  if (draft.value) return testConnection(draft.value, draft.value.privateKey)
}

function confirmRemove(server: SSHServer) {
  removing.value = server
  removeOpen.value = true
}

function remove() {
  const id = removing.value?.id
  if (id === undefined) return
  return perform(async (signal) => {
    await settingsApi.removeSSHServer(id, signal)
    if (signal.aborted) return
    servers.value = servers.value.filter((server) => server.id !== id)
    if (draft.value?.id === id) draft.value = undefined
    removeOpen.value = false
    notify.success(t('ssh.removed'))
  })
}

watch(() => props.active, (active) => {
  if (!active) draft.value = undefined
})
</script>

<template>
  <UiSection v-show="active" class="settings-card" :aria-label="t('ssh.servers')">
    <UiBox class="settings-card-header">
      <UiSubheading>{{ t('ssh.servers') }}</UiSubheading>
      <UiButton
        v-show="!draft"
        class="outline-button"
        :disabled="busy"
        @click="edit()"
      >
        <UiIcon name="add-line" /> {{ t('ssh.add') }}
      </UiButton>
    </UiBox>
    <UiList v-show="servers.length" class="servers">
      <UiListItem v-for="server in servers" :key="server.id" class="server">
        <UiBox class="server-details">
          <UiInline class="server-name">{{ server.name }}</UiInline>
          <UiInline class="server-address">{{ server.user }}@{{ server.address }}</UiInline>
        </UiBox>
        <UiBox class="server-actions">
          <UiButton class="outline-button compact-button" :disabled="busy || readingKey" @click="testConnection(server)">
            {{ t(testing === server ? 'ssh.testing' : 'ssh.test') }}
          </UiButton>
          <UiButton class="outline-button compact-button" :disabled="busy" @click="edit(server)">{{ t('common.edit') }}</UiButton>
          <UiButton class="outline-button compact-button danger" :disabled="busy" @click="confirmRemove(server)">
            {{ t('common.remove') }}
          </UiButton>
        </UiBox>
      </UiListItem>
    </UiList>
  </UiSection>
  <UiSideDrawer
    v-if="draft"
    v-model="drawerOpen"
    :title="t(draft.id ? 'ssh.edit' : 'ssh.add')"
    :busy="busy || readingKey"
  >
    <UiForm :id="`${prefix}-form`" @submit.prevent="save">
      <UiInput
        :id="`${prefix}-name`"
        v-model="draft.name"
        :label="t('ssh.name')"
        :disabled="busy"
        maxlength="160"
      />
      <UiInput
        :id="`${prefix}-host`"
        v-model="draft.address"
        :label="t('settings.sshAddress')"
        :disabled="busy"
        maxlength="255"
      />
      <UiInput
        :id="`${prefix}-user`"
        v-model="draft.user"
        :label="t('settings.sshUser')"
        :disabled="busy"
        maxlength="255"
      />
      <UiInput
        :id="`${prefix}-fingerprint`"
        v-model="draft.hostFingerprint"
        :label="t('settings.sshHostFingerprint')"
        placeholder="SHA256:…"
        :disabled="busy"
        maxlength="64"
      >
        <template #help>
          <UiTooltip
            :label="t('common.helpFor', { label: t('settings.sshHostFingerprint') })"
            :text="t('ssh.fingerprintHelp', { command: hostFingerprintCommand })"
          />
        </template>
      </UiInput>
      <UiInput
        :id="`${prefix}-image`"
        v-model="draft.template"
        :label="t('sandbox.image')"
        placeholder="buildpack-deps:bookworm-scm"
        :disabled="busy"
        maxlength="255"
      />
      <UiBox class="field-group">
        <UiSecretPaste
          :id="`${prefix}-key`"
          v-model="draft.privateKey"
          :label="t('ssh.privateKey')"
          :placeholder="t(draft.id ? 'ssh.keepKey' : 'ssh.pasteKey')"
          :disabled="busy || readingKey"
          :max-bytes="maxKeyBytes"
          @too-large="notify.error(t('ssh.readKeyFailed'))"
        >
          <template #help>
            <UiTooltip
              :label="t('common.helpFor', { label: t('ssh.privateKey') })"
              :text="t('ssh.privateKeyHelp')"
            />
          </template>
        </UiSecretPaste>
        <UiFilePicker :label="t('ssh.selectKey')" :disabled="busy || readingKey" @select="readKey" />
      </UiBox>
    </UiForm>
    <template #footer>
      <UiBox class="drawer-footer-actions">
        <UiButton class="outline-button" :disabled="busy" @click="draft = undefined">{{ t('common.cancel') }}</UiButton>
        <UiButton class="outline-button" :disabled="busy || readingKey || !canTest" @click="testDraft">
          {{ t(testing === draft ? 'ssh.testing' : 'ssh.test') }}
        </UiButton>
        <UiButton type="submit" :form="`${prefix}-form`" :disabled="busy || readingKey || !canSave">
          {{ t(busy && !testing ? 'settings.saving' : 'settings.save') }}
        </UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
  <UiConfirmDialog
    v-model="removeOpen"
    :title="t('ssh.remove')"
    :message="t('ssh.confirmRemove', { name: removing?.name ?? '' })"
    :busy="busy"
    @confirm="remove"
  />
</template>

<style scoped lang="less">
.servers { display: grid; gap: 10px; margin: 0; padding: 0; list-style: none; }
.server {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px 12px;
  flex-wrap: wrap;
  padding: 12px 14px;
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--surface-2);
  transition: border-color var(--duration-fast);
}
.server:is(:hover, :focus-within) { border-color: var(--border-hover); }
.server-details { display: grid; flex: 1 1 12rem; gap: 4px; min-width: 0; }
.server-actions { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; margin-inline-start: auto; }
.server-name, .server-address { display: block; overflow-wrap: anywhere; }
.server-name { font-size: 0.875rem; font-weight: 650; }
.server-address { color: var(--muted); font-size: 0.8125rem; }
</style>
