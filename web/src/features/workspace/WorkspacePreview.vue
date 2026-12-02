<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref, useId } from 'vue'
import { useRouter } from 'vue-router'

import { messageFor } from '../../shared/errors'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import { UiAnchor, UiBox, UiButton, UiForm, UiHeader, UiIframe, UiInline, UiSection, UiSubheading } from '../../shared/ui/elements'
import { listPreviewPorts, requestPreviewAccess } from './previewApi'
import type { ListeningPort, PreviewAccess } from './previewApi'
import { previewFrame, previewTabFragment } from './previewFrame'

const props = defineProps<{ sessionId: string }>()
const emit = defineEmits<{ unauthorized: [] }>()
const router = useRouter()
const portId = useId()
const pathId = useId()
const port = ref('')
const path = ref('/')
const activePath = ref('/')
const ports = ref<ListeningPort[]>()
const access = ref<PreviewAccess>()
const loading = ref(false)
const connecting = ref(false)
const loadError = ref('')
const unsupported = ref(false)
const invalidPath = ref(false)
const generation = ref(0)
const controller = new AbortController()
const { signal } = controller
const origin = window.location.origin
const modeTones = {
  isolated_origin: 'success',
  e2b_native: 'info',
  sandboxed_proxy: 'warning',
} satisfies Record<PreviewAccess['mode'], string>
const validPort = computed(() => /^\d{1,5}$/.test(port.value) && Number(port.value) > 0 && Number(port.value) <= 65535)
const invalidPort = computed(() => Boolean(port.value) && !validPort.value)
const frame = computed(() => access.value && previewFrame(access.value.mode, access.value.url, activePath.value, origin))
const portsMessage = computed(() => {
  if (unsupported.value) return t('portPreview.unsupported')
  if (loadError.value) return loadError.value
  if (!loading.value && ports.value?.length === 0) return t('portPreview.noPorts')
  return ''
})
const newTabHref = computed(() => {
  if (!frame.value) return
  if (access.value?.mode !== 'sandboxed_proxy') return frame.value.url
  return router.resolve({ name: 'sandbox-preview' }).href + previewTabFragment(frame.value.url)
})

function handlePreviewError(error: unknown) {
  if (signal.aborted) return true
  if (error instanceof HttpError && error.status === 401) {
    emit('unauthorized')
    return true
  }
  if (error instanceof HttpError && error.code === 'PREVIEW_UNSUPPORTED') {
    unsupported.value = true
    ports.value = undefined
    access.value = undefined
    return true
  }
  return false
}

async function refreshPorts() {
  if (loading.value || connecting.value) return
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

async function connect(selectedPort: number) {
  if (connecting.value || loading.value) return
  port.value = String(selectedPort)
  if (!validPort.value) return
  connecting.value = true
  try {
    const result = await requestPreviewAccess(props.sessionId, selectedPort, signal)
    if (signal.aborted) return
    if (!previewFrame(result.access.mode, result.access.url, '/', origin)) {
      notify.error(t('portPreview.connectFailed'))
      return
    }
    path.value = '/'
    activePath.value = '/'
    invalidPath.value = false
    unsupported.value = false
    access.value = result.access
    reload()
  } catch (error) {
    if (!handlePreviewError(error)) notify.error(messageFor(error, 'portPreview.connectFailed'))
  } finally {
    connecting.value = false
  }
}

function openPath() {
  if (!access.value) return
  const target = path.value.trim() || '/'
  invalidPath.value = !previewFrame(access.value.mode, access.value.url, target, origin)
  if (invalidPath.value) return
  path.value = target
  activePath.value = target
}

function reload() {
  generation.value++
}

onMounted(refreshPorts)
onScopeDispose(() => controller.abort())
</script>

<template>
  <UiSection class="workspace-card port-preview" :aria-label="t('portPreview.heading')">
    <UiHeader class="workspace-card-header">
      <UiSubheading class="workspace-card-title">{{ t('portPreview.heading') }}</UiSubheading>
      <UiInline v-if="access && frame" class="ui-badge preview-mode" :data-tone="modeTones[access.mode]">
        {{ t(`portPreview.mode.${access.mode}`) }}
      </UiInline>
      <UiBox class="workspace-card-end">
        <UiButton class="outline-button compact-button" :disabled="loading || connecting" @click="refreshPorts">
          <UiIcon name="refresh-line" />
          {{ t(loading ? 'portPreview.refreshing' : 'portPreview.refreshPorts') }}
        </UiButton>
      </UiBox>
    </UiHeader>
    <UiBox class="preview-controls">
      <UiBox v-if="frame && portsMessage" class="preview-note">{{ portsMessage }}</UiBox>
      <UiBox v-if="ports?.length" class="port-list">
        <UiButton
          v-for="(entry, index) in ports"
          :key="index"
          class="outline-button compact-button port-chip"
          :title="entry.protocol + ' · ' + entry.address"
          :aria-pressed="access?.port === entry.port"
          :disabled="loading || connecting"
          @click="connect(entry.port)"
        >
          <UiInline class="port-chip-label">:{{ entry.port }} {{ entry.process }}</UiInline>
        </UiButton>
      </UiBox>
      <UiBox class="preview-address">
        <UiBox class="field-group preview-port">
          <UiForm class="ui-form--custom preview-form" @submit.prevent="validPort && connect(Number(port))">
            <UiInput
              :id="portId"
              v-model="port"
              class="compact-input"
              :label="t('portPreview.port')"
              inputmode="numeric"
              :disabled="connecting"
              :aria-invalid="invalidPort"
              :aria-describedby="invalidPort ? portId + '-error' : undefined"
            />
            <UiButton type="submit" class="compact-button" :disabled="!validPort || loading || connecting">
              {{ t(connecting ? 'portPreview.connecting' : 'portPreview.connect') }}
            </UiButton>
          </UiForm>
          <UiBox v-if="invalidPort" :id="portId + '-error'" class="field-error">
            {{ t('portPreview.invalidPort') }}
          </UiBox>
        </UiBox>
        <UiBox v-if="access && frame" class="field-group preview-path">
          <UiForm class="ui-form--custom preview-form" @submit.prevent="openPath">
            <UiInput
              :id="pathId"
              v-model="path"
              class="compact-input"
              :label="t('portPreview.path')"
              :aria-invalid="invalidPath"
              :aria-describedby="invalidPath ? pathId + '-error' : undefined"
              @update:model-value="invalidPath = false"
            />
            <UiButton type="submit" class="outline-button compact-button">{{ t('portPreview.go') }}</UiButton>
            <UiIconButton icon="refresh-line" :label="t('portPreview.reload')" @click="reload" />
            <UiAnchor
              class="icon-button"
              :href="newTabHref"
              :aria-label="t('portPreview.newTab')"
              :title="t('portPreview.newTab')"
              target="_blank"
              rel="noopener noreferrer"
            >
              <UiIcon name="external-link-line" />
            </UiAnchor>
          </UiForm>
          <UiBox v-if="invalidPath" :id="pathId + '-error'" class="field-error">{{ t('portPreview.invalidPath') }}</UiBox>
        </UiBox>
      </UiBox>
    </UiBox>
    <UiIframe
      v-if="frame"
      :key="generation"
      class="preview-frame"
      :src="frame.url"
      :sandbox="frame.sandbox"
      :title="t('portPreview.frame', { port: access?.port ?? '' })"
      referrerpolicy="no-referrer"
    />
    <UiBox v-else class="workspace-empty-state">
      <UiIcon name="global-line" />
      <UiInline>{{ portsMessage || t(loading ? 'portPreview.refreshing' : 'portPreview.connect') }}</UiInline>
    </UiBox>
  </UiSection>
</template>

<style lang="less" scoped>
.port-preview { overflow-y: auto; }
.preview-mode { white-space: normal; }
.preview-controls { display: grid; flex: none; gap: 8px; padding: 8px; }
.preview-note { color: var(--muted); font-size: 0.75rem; }
.port-list {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  max-height: 5rem;
  overflow: auto;
  padding: 2px;
}

.port-chip {
  max-width: 100%;
  border-radius: var(--radius-full);
  font-variant-numeric: tabular-nums;
}

.port-chip::before {
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: var(--radius-full);
  background: var(--success);
  content: '';
}

.port-chip-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.preview-address,
.preview-form { display: flex; gap: 6px; }
.preview-address { flex-wrap: wrap; align-items: start; }
.preview-form { align-items: end; }
.preview-port { flex: 0 1 8.5rem; }
.preview-path { flex: 1 1 11rem; }

.preview-form :deep(.field) {
  flex: 1 1 0;
  min-width: 0;
}

.preview-form :deep(.field label) {
  margin-bottom: 3px;
  color: var(--foreground-soft);
  font-size: 0.75rem;
}

.preview-form > :is(.compact-button, .icon-button) {
  flex: none;
  height: 30px;
  min-height: 30px;
}

.preview-form > .icon-button {
  width: 30px;
  min-width: 30px;
  padding: 0;
  border-color: var(--border-hover);
}

.preview-frame {
  flex: 1;
  width: 100%;
  min-height: 12rem;
  border: 0;
  border-top: 1px solid var(--border);
  background: var(--surface);
}
</style>
