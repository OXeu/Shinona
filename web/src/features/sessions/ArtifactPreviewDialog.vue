<script setup lang="ts">
import { onUnmounted, ref, shallowRef, watch } from 'vue'

import { messageFor } from '../../shared/errors'
import { request } from '../../shared/http'
import { t } from '../../shared/i18n'
import UiDialog from '../../shared/ui/UiDialog.vue'
import { UiBox, UiButton, UiInline, UiSubheading } from '../../shared/ui/elements'
import WorkspaceMediaPreview from '../workspace/WorkspaceMediaPreview.vue'
import { readPreviewPdf, readPreviewText } from '../workspace/filePreview'
import type { FilePreviewKind, PreviewText } from '../workspace/filePreview'
import { artifactDownloadUrl, isArtifactExpired } from './artifactPart'
import type { TranscriptArtifact } from './artifactPart'

const props = defineProps<{ artifact: TranscriptArtifact; kind: FilePreviewKind }>()
const emit = defineEmits<{ expired: [] }>()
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
    <UiSubheading class="artifact-preview-title">{{ artifact.name }}</UiSubheading>
    <UiInline v-if="loading" class="workspace-note">{{ t('filePreview.loading') }}</UiInline>
    <UiInline v-else-if="failure" class="workspace-note">{{ failure }}</UiInline>
    <WorkspaceMediaPreview
      v-else-if="open"
      :kind="kind"
      :name="artifact.name"
      :url="url"
      :source="source"
    />
    <UiBox class="form-actions">
      <UiButton class="secondary-button" @click="open = false">{{ t('common.close') }}</UiButton>
    </UiBox>
  </UiDialog>
</template>

<style lang="less" scoped>
.artifact-preview-dialog.ui-dialog {
  width: min(58rem, calc(100% - 2rem));
  max-height: 85vh;
}

.artifact-preview-title { overflow-wrap: anywhere; }
.artifact-preview-dialog :deep(.file-media-scroll) { max-height: 57vh; }
</style>
