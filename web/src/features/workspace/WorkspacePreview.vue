<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref, useId } from 'vue'

import { copyText } from '../../shared/clipboard'
import { messageFor } from '../../shared/errors'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import {
  UiAnchor, UiBox, UiButton, UiForm, UiHeader, UiInline, UiList, UiListItem, UiSection, UiSubheading,
} from '../../shared/ui/elements'
import { listPreviewPorts, requestPreviewAccess } from './previewApi'
import type { ListeningPort, PreviewAccess } from './previewApi'
import { previewTargetUrl } from './previewFrame'

const props = defineProps<{ sessionId: string }>()
const emit = defineEmits<{ unauthorized: [] }>()
const portId = useId()
const pathId = useId()
const port = ref('')
const path = ref('/')
const ports = ref<ListeningPort[]>([])
const access = ref<PreviewAccess>()
const loading = ref(false)
const forwardingPort = ref<number>()
const loadError = ref('')
const unsupported = ref(false)
const controller = new AbortController()
const { signal } = controller
const origin = window.location.origin
const modeTones = {
  direct_proxy: 'accent',
  isolated_origin: 'success',
  e2b_native: 'info',
} satisfies Record<PreviewAccess['mode'], string>
const busy = computed(() => loading.value || forwardingPort.value !== undefined)
const validPort = computed(() => /^\d{1,5}$/.test(port.value) && Number(port.value) > 0 && Number(port.value) <= 65535)
const invalidPort = computed(() => Boolean(port.value) && !validPort.value)
const targetUrl = computed(() => access.value && previewTargetUrl(access.value.mode, access.value.url, path.value, origin))
const invalidPath = computed(() => Boolean(access.value) && !targetUrl.value)
const portsMessage = computed(() => {
  if (loading.value) return t('portPreview.refreshing')
  if (unsupported.value) return t('portPreview.unsupported')
  if (loadError.value) return loadError.value
  return t('portPreview.noPorts')
})

function handlePreviewError(error: unknown) {
  if (signal.aborted) return true
  if (error instanceof HttpError && error.status === 401) {
    emit('unauthorized')
    return true
  }
  if (error instanceof HttpError && error.code === 'PREVIEW_UNSUPPORTED') {
    unsupported.value = true
    ports.value = []
    access.value = undefined
    return true
  }
  return false
}

async function refreshPorts() {
  if (busy.value) return
  loading.value = true
  loadError.value = ''
  try {
    const result = await listPreviewPorts(props.sessionId, signal)
    if (signal.aborted) return
    ports.value = result.ports ?? []
    unsupported.value = false
  } catch (error) {
    if (!handlePreviewError(error)) loadError.value = messageFor(error, 'portPreview.portsFailed')
  } finally {
    loading.value = false
  }
}

async function forwardPort(selectedPort: number) {
  if (busy.value || unsupported.value) return
  forwardingPort.value = selectedPort
  try {
    const result = await requestPreviewAccess(props.sessionId, selectedPort, signal)
    if (signal.aborted) return
    if (!previewTargetUrl(result.access.mode, result.access.url, '/', origin)) {
      notify.error(t('portPreview.connectFailed'))
      return
    }
    path.value = '/'
    access.value = result.access
  } catch (error) {
    if (!handlePreviewError(error)) notify.error(messageFor(error, 'portPreview.connectFailed'))
  } finally {
    forwardingPort.value = undefined
  }
}

function forwardManualPort() {
  if (validPort.value) void forwardPort(Number(port.value))
}

async function copyForwardedUrl() {
  if (!targetUrl.value) return
  try {
    await copyText(targetUrl.value)
    notify.success(t('portPreview.copiedUrl'))
  } catch {
    notify.error(t('portPreview.copyFailed'))
  }
}

onMounted(refreshPorts)
onScopeDispose(() => controller.abort())
</script>

<template>
  <UiSection class="workspace-card" :aria-label="t('portPreview.heading')">
    <UiHeader class="workspace-card-header">
      <UiSubheading class="workspace-card-title">{{ t('portPreview.heading') }}</UiSubheading>
      <UiBox class="workspace-card-end">
        <UiButton class="outline-button compact-button" :disabled="busy" @click="refreshPorts">
          <UiIcon name="refresh-line" />
          {{ t('portPreview.refreshPorts') }}
        </UiButton>
      </UiBox>
    </UiHeader>
    <UiBox class="forward-content workspace-scroll">
      <UiBox v-if="ports.length" class="forward-section">
        <UiSubheading class="forward-section-title">{{ t('portPreview.detectedPorts') }}</UiSubheading>
        <UiList class="forward-ports">
          <UiListItem
            v-for="entry in ports"
            :key="entry.port"
            class="forward-port"
            :class="{ 'forward-port--active': access?.port === entry.port }"
          >
            <UiBox class="forward-port-details">
              <UiBox class="forward-port-label">
                <UiInline class="forward-live-dot" />
                <UiInline class="forward-port-number">:{{ entry.port }}</UiInline>
                <UiInline v-if="entry.process" class="forward-process">{{ entry.process }}</UiInline>
              </UiBox>
              <UiInline class="ui-badge ui-badge--mono forward-address">{{ entry.protocol }} · {{ entry.address }}</UiInline>
            </UiBox>
            <UiAnchor
              v-if="access?.port === entry.port && targetUrl"
              class="outline-button compact-button"
              :href="targetUrl"
              target="_blank"
              rel="noopener noreferrer"
              :aria-label="t('portPreview.openPort', { port: entry.port })"
            >
              {{ t('portPreview.open') }}
            </UiAnchor>
            <UiButton
              v-else
              class="outline-button compact-button"
              :disabled="busy"
              :aria-label="t('portPreview.forwardPort', { port: entry.port })"
              @click="forwardPort(entry.port)"
            >
              {{ t(forwardingPort === entry.port ? 'portPreview.connecting' : 'portPreview.connect') }}
            </UiButton>
          </UiListItem>
        </UiList>
      </UiBox>

      <UiBox v-if="!unsupported" class="forward-section">
        <UiSubheading class="forward-section-title">{{ t('portPreview.manual') }}</UiSubheading>
        <UiBox class="field-group">
          <UiForm class="ui-form--custom forward-form" @submit.prevent="forwardManualPort">
            <UiInput
              :id="portId"
              v-model="port"
              class="compact-input"
              :label="t('portPreview.port')"
              inputmode="numeric"
              :disabled="forwardingPort !== undefined"
              :aria-invalid="invalidPort"
              :aria-describedby="invalidPort ? portId + '-error' : undefined"
            />
            <UiButton type="submit" class="compact-button" :disabled="!validPort || busy">
              {{ t(forwardingPort === Number(port) ? 'portPreview.connecting' : 'portPreview.connect') }}
            </UiButton>
          </UiForm>
          <UiBox v-if="invalidPort" :id="portId + '-error'" class="field-error">
            {{ t('portPreview.invalidPort') }}
          </UiBox>
        </UiBox>
      </UiBox>

      <UiBox v-if="access" class="forward-endpoint">
        <UiBox class="forward-endpoint-title">
          <UiInline class="forward-port-number">:{{ access.port }}</UiInline>
          <UiInline class="ui-badge" :data-tone="modeTones[access.mode]">{{ t(`portPreview.mode.${access.mode}`) }}</UiInline>
        </UiBox>
        <UiBox class="field-group">
          <UiInput
            :id="pathId"
            v-model="path"
            class="compact-input"
            :label="t('portPreview.path')"
            spellcheck="false"
            :aria-invalid="invalidPath"
            :aria-describedby="invalidPath ? pathId + '-error' : undefined"
          />
          <UiBox v-if="invalidPath" :id="pathId + '-error'" class="field-error">{{ t('portPreview.invalidPath') }}</UiBox>
        </UiBox>
        <template v-if="targetUrl">
          <UiBox class="forward-url">
            <UiAnchor :href="targetUrl" target="_blank" rel="noopener noreferrer">{{ targetUrl }}</UiAnchor>
          </UiBox>
          <UiBox class="forward-actions">
            <UiAnchor
              class="forward-open-button compact-button"
              :href="targetUrl"
              target="_blank"
              rel="noopener noreferrer"
            >
              <UiIcon name="external-link-line" />
              {{ t('portPreview.newTab') }}
            </UiAnchor>
            <UiButton class="outline-button compact-button" @click="copyForwardedUrl">
              <UiIcon name="file-copy-line" />
              {{ t('portPreview.copyUrl') }}
            </UiButton>
          </UiBox>
        </template>
      </UiBox>

      <UiBox v-if="!ports.length && !access" class="workspace-empty-state">
        <UiIcon name="global-line" />
        <UiInline>{{ portsMessage }}</UiInline>
      </UiBox>
      <UiBox v-else-if="loadError" class="workspace-note">{{ loadError }}</UiBox>
    </UiBox>
  </UiSection>
</template>

<style lang="less" scoped>
.forward-content {
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding: 12px;
}

.forward-section,
.forward-endpoint {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
}

.forward-section-title {
  color: var(--foreground-soft);
  font-size: 0.75rem;
  font-weight: 600;
}

.forward-ports {
  display: grid;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.forward-port {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
}

.forward-port--active {
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 8%, var(--surface));
}

.forward-port-details {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  min-width: 0;
}

.forward-port-label,
.forward-endpoint-title,
.forward-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.forward-live-dot {
  flex: none;
  width: 7px;
  height: 7px;
  border-radius: var(--radius-full);
  background: var(--success);
}

.forward-port-number,
.forward-url {
  font-family: ui-monospace, monospace;
}

.forward-port-number {
  font-size: 0.8125rem;
  font-weight: 700;
}

.forward-process {
  overflow: hidden;
  color: var(--foreground-soft);
  font-size: 0.75rem;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.forward-address {
  white-space: normal;
  overflow-wrap: anywhere;
}

.forward-form {
  display: flex;
  align-items: end;
  gap: 6px;
}

.forward-form :deep(.field) {
  flex: 0 1 8rem;
  min-width: 0;
}

.forward-content :deep(.field label) {
  margin-bottom: 4px;
  color: var(--foreground-soft);
  font-size: 0.75rem;
}

.forward-form > .compact-button {
  flex: none;
  height: 30px;
}

.forward-endpoint {
  gap: 10px;
  padding: 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
}

.forward-url {
  padding: 7px 8px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--sidebar-bg);
  font-size: 0.75rem;
  overflow-wrap: anywhere;
  user-select: text;
}

.forward-actions { flex-wrap: wrap; }

.forward-open-button {
  gap: 6px;
  border-radius: var(--radius-sm);
  background: var(--primary);
  color: var(--on-primary);
  font-weight: 600;
  text-decoration: none;
}

.forward-open-button:hover {
  background: var(--primary-hover);
  color: var(--on-primary);
}
</style>
