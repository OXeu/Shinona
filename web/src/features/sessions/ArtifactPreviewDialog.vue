<script setup lang="ts">
import { onUnmounted, ref, shallowRef, watch } from 'vue'

import { messageFor } from '../../shared/errors'
import { request } from '../../shared/http'
import { t } from '../../shared/i18n'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import { UiBox, UiButton, UiHeader, UiInline, UiSubheading } from '../../shared/ui/elements'
import WorkspaceMediaPreview from '../workspace/WorkspaceMediaPreview.vue'
import { fileIcon } from '../workspace/fileIcons'
import { readPreviewPdf, readPreviewText } from '../workspace/filePreview'
import type { FilePreviewKind, PreviewText } from '../workspace/filePreview'
import { artifactDownloadUrl, isArtifactExpired } from './artifactPart'
import type { TranscriptArtifact } from './artifactPart'

const props = defineProps<{ artifact: TranscriptArtifact; kind: FilePreviewKind; downloading?: boolean; expired?: boolean }>()
const emit = defineEmits<{ expired: []; download: [] }>()
const open = defineModel<boolean>({ required: true })
const source = shallowRef<PreviewText | null>()
const url = ref<string>()
const failure = ref('')
const loading = ref(false)

function clearUrl() {
  if (url.value) URL.revokeObjectURL(url.value)
  url.value = undefined
}

async function load(signal: AbortSignal) {
  const { kind, artifact } = props
  loading.value = true
  failure.value = ''
  source.value = undefined
  try {
    const response = await request(artifactDownloadUrl(artifact.id, true), undefined, signal, 'GET', 'no-store')
    if (kind === 'image' || kind === 'pdf') {
      const blob = kind === 'pdf' ? await readPreviewPdf(response) : await response.blob()
      if (blob && !signal.aborted) url.value = URL.createObjectURL(blob)
    } else {
      const text = await readPreviewText(response)
      if (!signal.aborted) source.value = text
    }
  } catch (error) {
    if (signal.aborted) return
    if (isArtifactExpired(error)) {
      failure.value = t('artifact.expired')
      emit('expired')
    } else failure.value = messageFor(error, 'repository.previewFailed')
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

watch([open, () => props.artifact.id], ([visible], _, onCleanup) => {
  clearUrl()
  if (!visible) return
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  void load(controller.signal)
}, { immediate: true })

onUnmounted(clearUrl)
</script>

<template>
  <UiDialog v-model="open" class="artifact-preview-dialog" :label="t('artifact.previewNamed', { name: artifact.name })">
    <UiHeader class="dialog-header">
      <UiBox class="artifact-preview-heading">
        <UiIcon :name="fileIcon(artifact.name)" />
        <UiSubheading class="artifact-preview-title">{{ artifact.name }}</UiSubheading>
        <UiInline class="ui-badge ui-badge--mono artifact-preview-type" data-tone="muted">{{ artifact.mediaType }}</UiInline>
      </UiBox>
      <UiBox class="dialog-header-actions">
        <UiButton
          v-if="!expired"
          class="outline-button compact-button"
          :aria-label="t('repository.downloadNamed', { name: artifact.name })"
          :disabled="downloading"
          @click="emit('download')"
        >
          <UiIcon name="download-2-line" />
          {{ t(downloading ? 'artifact.downloading' : 'repository.download') }}
        </UiButton>
        <UiButton class="outline-button compact-button" autofocus @click="open = false">{{ t('common.close') }}</UiButton>
      </UiBox>
    </UiHeader>
    <UiBox class="artifact-preview-body">
      <UiInline v-if="expired || failure" class="workspace-note">{{ expired ? t('artifact.expired') : failure }}</UiInline>
      <UiInline v-else-if="loading" class="workspace-note">{{ t('filePreview.loading') }}</UiInline>
      <WorkspaceMediaPreview
        v-else-if="open"
        :kind="kind"
        :name="artifact.name"
        :url="url"
        :source="source"
      />
    </UiBox>
  </UiDialog>
</template>

<style lang="less" scoped>
.artifact-preview-dialog.ui-dialog {
  width: min(58rem, calc(100% - 2rem));
  max-height: 85vh;
}

.dialog-header { flex-wrap: wrap; }
.dialog-header-actions { margin-inline-start: auto; }

.artifact-preview-heading {
  display: flex;
  flex: 1 1 14rem;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.artifact-preview-heading > .ui-icon { color: var(--accent); }

.artifact-preview-heading .artifact-preview-title {
  min-width: 0;
  margin: 0;
  font-size: 1.05rem;
  line-height: 1.3;
  overflow-wrap: anywhere;
}

.artifact-preview-type {
  min-width: 0;
  overflow-wrap: anywhere;
  white-space: normal;
}

.artifact-preview-body {
  overflow: hidden;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
}

.artifact-preview-dialog :deep(.file-media-scroll) { max-height: 57vh; }
</style>
