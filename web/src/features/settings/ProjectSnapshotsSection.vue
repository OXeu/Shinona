<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'

import { messageFor } from '../../shared/errors'
import { formatNumber } from '../../shared/formatters'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { formatTime } from '../../shared/time'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiSection, UiSubheading, UiTime } from '../../shared/ui/elements'
import { useAsyncAction } from '../../shared/useAsyncAction'
import CreateSnapshotDialog from './CreateSnapshotDialog.vue'
import { applySnapshotToProject, createProjectSnapshot, deleteSnapshot, listSnapshots } from './snapshotApi'
import type { SandboxSnapshot } from './snapshotApi'

const props = defineProps<{
  projectId: string | null
  canSave: boolean
  disabled: boolean
  dirty: boolean
  providers: { value: string; label: string }[]
}>()
const emit = defineEmits<{ applied: [] }>()
const snapshots = ref<SandboxSnapshot[]>([])
const loading = ref(false)
const loadError = ref('')
const createOpen = ref(false)
const confirmOpen = ref(false)
const selection = shallowRef<{ action: 'apply' | 'delete'; snapshot: SandboxSnapshot }>()
const { busy, signal, perform } = useAsyncAction('snapshots.saveFailed')
const controlsDisabled = computed(() => props.disabled || loading.value || busy.value)
const confirmLabel = computed(() => t(selection.value?.action === 'apply' ? 'snapshots.apply' : 'snapshots.delete'))
const confirmMessage = computed(() => {
  const selected = selection.value
  if (!selected) return ''
  const { action, snapshot: { name } } = selected
  if (action === 'delete') return t('snapshots.confirmDelete', { name })
  const warning = t('snapshots.confirmApply', { name })
  return props.dirty ? warning + ' ' + t('snapshots.discardDraft') : warning
})

function providerLabel(provider: string) {
  const configured = props.providers.find(({ value }) => value === provider)
  if (configured) return configured.label
  if (provider === 'e2b') return t('sandbox.e2b')
  if (provider === 'ssh') return t('sandbox.instanceSSH')
  return provider
}

function formatSize(bytes: number) {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  const index = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1)
  return formatNumber(Math.round(bytes / 1024 ** index * 10) / 10) + ' ' + units[index]
}

async function load() {
  if (loading.value || busy.value) return
  loading.value = true
  loadError.value = ''
  try {
    const result = await listSnapshots(signal)
    if (!signal.aborted) snapshots.value = result.snapshots ?? []
  } catch (error) {
    if (!signal.aborted) loadError.value = messageFor(error, 'snapshots.loadFailed')
  } finally {
    loading.value = false
  }
}

function save(input: { name: string; description?: string }) {
  if (controlsDisabled.value || !props.canSave) return
  return perform(async (scope) => {
    const { snapshot } = await createProjectSnapshot(props.projectId, input, scope)
    if (scope.aborted) return
    snapshots.value.unshift(snapshot)
    createOpen.value = false
    notify.success(t('snapshots.saved'))
  })
}

function prepare(action: 'apply' | 'delete', snapshot: SandboxSnapshot) {
  if (controlsDisabled.value) return
  selection.value = { action, snapshot }
  confirmOpen.value = true
}

function confirm() {
  const selected = selection.value
  if (!selected || controlsDisabled.value) return
  const { action, snapshot: { id } } = selected
  if (action === 'apply') {
    return perform(async (scope) => {
      await applySnapshotToProject(props.projectId, id, scope)
      if (scope.aborted) return
      confirmOpen.value = false
      emit('applied')
      notify.success(t('snapshots.applied'))
    }, 'snapshots.applyFailed')
  }
  return perform(async (scope) => {
    await deleteSnapshot(id, scope)
    if (scope.aborted) return
    snapshots.value = snapshots.value.filter((snapshot) => snapshot.id !== id)
    confirmOpen.value = false
    notify.success(t('snapshots.deleted'))
  }, 'snapshots.deleteFailed')
}

defineExpose({ busy })
onMounted(load)
</script>

<template>
  <UiSection class="settings-card" :aria-label="t('snapshots.heading')" :aria-busy="loading || busy">
    <UiBox class="settings-card-header">
      <UiSubheading>{{ t('snapshots.heading') }}</UiSubheading>
      <UiButton class="outline-button" :disabled="controlsDisabled || !canSave" @click="createOpen = true">
        {{ t('snapshots.save') }}
      </UiButton>
    </UiBox>
    <UiBox v-if="loading" class="snapshot-note">{{ t('snapshots.loading') }}</UiBox>
    <UiBox v-else-if="loadError" class="snapshot-state">
      <UiInline class="snapshot-note">{{ loadError }}</UiInline>
      <UiButton class="outline-button compact-button" :disabled="busy" @click="load">{{ t('common.retry') }}</UiButton>
    </UiBox>
    <UiBox v-else-if="!snapshots.length" class="snapshot-note">{{ t('snapshots.empty') }}</UiBox>
    <UiList v-if="snapshots.length" class="snapshot-list">
      <UiListItem v-for="snapshot in snapshots" :key="snapshot.id" class="snapshot-row">
        <UiBox class="snapshot-details">
          <UiBox class="snapshot-identity">
            <UiInline class="snapshot-name">{{ snapshot.name }}</UiInline>
            <UiInline class="ui-badge" data-tone="info">{{ providerLabel(snapshot.provider) }}</UiInline>
            <UiInline class="ui-badge ui-badge--mono">{{ snapshot.templateRef }}</UiInline>
          </UiBox>
          <UiBox class="snapshot-meta">
            <UiInline v-if="snapshot.sizeBytes > 0">{{ formatSize(snapshot.sizeBytes) }}</UiInline>
            <UiTime :datetime="snapshot.createdAt">{{ formatTime(snapshot.createdAt) }}</UiTime>
          </UiBox>
          <UiBox v-if="snapshot.description" class="snapshot-description">{{ snapshot.description }}</UiBox>
        </UiBox>
        <UiBox class="snapshot-actions">
          <UiButton class="outline-button compact-button" :disabled="controlsDisabled" @click="prepare('apply', snapshot)">
            {{ t('snapshots.apply') }}
          </UiButton>
          <UiButton class="outline-button compact-button danger" :disabled="controlsDisabled" @click="prepare('delete', snapshot)">
            {{ t('snapshots.delete') }}
          </UiButton>
        </UiBox>
      </UiListItem>
    </UiList>
    <CreateSnapshotDialog v-model="createOpen" :busy="busy" @save="save" />
    <UiConfirmDialog
      v-model="confirmOpen"
      :title="confirmLabel"
      :message="confirmMessage"
      :busy="busy"
      :confirm-disabled="controlsDisabled"
      :confirm-class="selection?.action === 'delete' ? 'outline-button danger' : undefined"
      @confirm="confirm"
    />
  </UiSection>
</template>

<style lang="less" scoped>
.snapshot-row, .snapshot-identity, .snapshot-meta, .snapshot-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.snapshot-note, .snapshot-description, .snapshot-meta { color: var(--muted); font-size: 0.8125rem; }
.snapshot-state { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; }
.snapshot-list { display: grid; gap: 10px; margin: 0; padding: 0; list-style: none; }
.snapshot-row {
  padding: 12px 14px;
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--surface-2);
  transition: border-color var(--duration-fast);
}
.snapshot-row:is(:hover, :focus-within) { border-color: var(--border-hover); }
.snapshot-details { display: grid; flex: 1 1 14rem; min-width: 0; gap: 4px; overflow-wrap: anywhere; }
.snapshot-name { font-weight: 600; }
.snapshot-description { white-space: pre-wrap; }
.snapshot-identity .ui-badge { max-inline-size: 100%; white-space: normal; }
.snapshot-actions { justify-content: flex-end; margin-inline-start: auto; }
</style>
