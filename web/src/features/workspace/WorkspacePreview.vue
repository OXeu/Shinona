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
const validPort = computed(() => /^\d{1,5}$/.test(port.value) && Number(port.value) > 0 && Number(port.value) <= 65535)
const frame = computed(() => access.value && previewFrame(access.value.mode, access.value.url, activePath.value, origin))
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
      <UiBox class="workspace-card-end">
        <UiButton class="secondary-button" :disabled="loading || connecting" @click="refreshPorts">
          {{ t(loading ? 'portPreview.refreshing' : 'portPreview.refreshPorts') }}
        </UiButton>
      </UiBox>
    </UiHeader>
    <UiBox class="preview-controls">
      <UiBox v-if="unsupported" class="preview-note">{{ t('portPreview.unsupported') }}</UiBox>
      <UiBox v-else-if="loadError" class="preview-note">{{ loadError }}</UiBox>
      <UiBox v-else-if="!loading && ports?.length === 0" class="preview-note">{{ t('portPreview.noPorts') }}</UiBox>
      <UiBox v-if="ports?.length" class="port-list">
        <UiButton
          v-for="(entry, index) in ports"
          :key="index"
          class="secondary-button port-chip"
          :title="entry.protocol + ' · ' + entry.address"
          :aria-pressed="access?.port === entry.port"
          :disabled="loading || connecting"
          @click="connect(entry.port)"
        >
          :{{ entry.port }} {{ entry.process }}
        </UiButton>
      </UiBox>
      <UiForm class="ui-form--custom preview-form" @submit.prevent="validPort && connect(Number(port))">
        <UiInput
          :id="portId"
          v-model="port"
          :label="t('portPreview.port')"
          inputmode="numeric"
          :disabled="connecting"
          :aria-invalid="!!port && !validPort"
          :aria-describedby="port && !validPort ? portId + '-error' : undefined"
        />
        <UiButton type="submit" :disabled="!validPort || loading || connecting">
          {{ t(connecting ? 'portPreview.connecting' : 'portPreview.connect') }}
        </UiButton>
      </UiForm>
      <UiBox v-if="port && !validPort" :id="portId + '-error'" class="preview-note">
        {{ t('portPreview.invalidPort') }}
      </UiBox>
      <template v-if="access && frame">
        <UiInline class="workspace-branch-pill">{{ t(`portPreview.mode.${access.mode}`) }}</UiInline>
        <UiForm class="ui-form--custom preview-form preview-path" @submit.prevent="openPath">
          <UiInput
            :id="pathId"
            v-model="path"
            :label="t('portPreview.path')"
            :aria-invalid="invalidPath"
            :aria-describedby="invalidPath ? pathId + '-error' : undefined"
            @update:model-value="invalidPath = false"
          />
          <UiButton type="submit" class="secondary-button">{{ t('portPreview.go') }}</UiButton>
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
        <UiBox v-if="invalidPath" :id="pathId + '-error'" class="preview-note">{{ t('portPreview.invalidPath') }}</UiBox>
      </template>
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
  </UiSection>
</template>

<style lang="less" scoped>
.port-preview { overflow-y: auto; }
.preview-controls { display: grid; flex: none; gap: 8px; padding: 8px; }
.preview-note { color: var(--muted); font-size: 0.75rem; }
.port-list { display: flex; flex-wrap: wrap; gap: 4px; max-height: 5rem; overflow: auto; }
.port-chip { border: 1px solid var(--border); border-radius: var(--radius-full); overflow-wrap: anywhere; }
.port-chip[aria-pressed='true'] { background: var(--selection-bg); }
.preview-form { display: flex; flex-wrap: wrap; align-items: end; gap: 4px; }
.preview-form :deep(.field) { flex: 0 1 8rem; min-width: 5rem; }
.preview-path :deep(.field) { flex: 1 1 8rem; }
.workspace-branch-pill { justify-self: start; }
.preview-frame { flex: 1; width: 100%; min-height: 12rem; border: 0; background: white; }
</style>
