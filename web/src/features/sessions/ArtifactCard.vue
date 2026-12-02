<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef } from 'vue'

import { messageFor } from '../../shared/errors'
import { request } from '../../shared/http'
import { languageTag, t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiIcon from '../../shared/ui/UiIcon.vue'
import { UiAnchor, UiBox, UiButton, UiInline, UiSection } from '../../shared/ui/elements'
import { fileIcon } from '../workspace/fileIcons'
import { filePreviewKind } from '../workspace/filePreview'
import ArtifactPreviewDialog from './ArtifactPreviewDialog.vue'
import { artifactDownloadUrl, isArtifactExpired } from './artifactPart'
import type { TranscriptArtifact } from './artifactPart'

const props = defineProps<{ artifact: TranscriptArtifact }>()
const previewOpen = ref(false)
const previewMounted = ref(false)
const expired = ref(false)
const downloading = ref(false)
const downloadLink = shallowRef<HTMLAnchorElement>()
const kind = computed(() => filePreviewKind(props.artifact.name, props.artifact.mediaType))
const size = computed(() => {
  const bytes = props.artifact.sizeBytes
  const units = ['byte', 'kilobyte', 'megabyte', 'gigabyte', 'terabyte', 'petabyte'] as const
  const magnitude = units.findIndex((_, index) => bytes < 1000 ** (index + 1))
  return new Intl.NumberFormat(languageTag(), {
    style: 'unit', unit: units[magnitude], unitDisplay: 'short', maximumFractionDigits: 1,
  }).format(bytes / 1000 ** magnitude)
})
let downloadingRequest: AbortController | undefined

function openPreview() {
  previewMounted.value = true
  previewOpen.value = true
}

function setDownloadLink(element: HTMLElement | null) {
  downloadLink.value = element instanceof HTMLAnchorElement ? element : undefined
}

async function download() {
  if (downloading.value || expired.value) return
  downloadingRequest = new AbortController()
  const { signal } = downloadingRequest
  downloading.value = true
  try {
    const response = await request(artifactDownloadUrl(props.artifact.id), undefined, signal, 'GET', 'no-store')
    const blob = await response.blob()
    if (signal.aborted || !downloadLink.value) return
    const url = URL.createObjectURL(blob)
    downloadLink.value.href = url
    downloadLink.value.click()
    // Give the browser time to consume the blob after the synthetic click.
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch (error) {
    if (signal.aborted) return
    if (isArtifactExpired(error)) expired.value = true
    else notify.error(messageFor(error, 'artifact.downloadFailed'))
  } finally {
    if (!signal.aborted) downloading.value = false
  }
}

onUnmounted(() => downloadingRequest?.abort())
</script>

<template>
  <UiSection class="artifact-card" :aria-label="artifact.name">
    <UiBox class="artifact-card-main">
      <UiBox class="artifact-card-icon"><UiIcon :name="fileIcon(artifact.name)" /></UiBox>
      <UiBox class="artifact-card-details">
        <UiInline class="artifact-card-name">{{ artifact.name }}</UiInline>
        <UiBox class="artifact-card-meta">
          <UiInline>{{ size }}</UiInline>
          <UiInline class="ui-badge ui-badge--mono artifact-card-type" data-tone="muted">{{ artifact.mediaType }}</UiInline>
          <UiInline class="ui-badge" :data-tone="expired ? 'danger' : artifact.persisted ? 'success' : 'info'">
            {{ expired ? t('artifact.expiredBadge') : t(artifact.persisted ? 'artifact.persisted' : 'artifact.live') }}
          </UiInline>
        </UiBox>
      </UiBox>
    </UiBox>
    <UiBox v-if="artifact.summary" class="artifact-card-summary">{{ artifact.summary }}</UiBox>
    <UiInline v-if="expired" class="artifact-card-expired">{{ t('artifact.expired') }}</UiInline>
    <UiBox v-else class="artifact-card-actions">
      <UiButton
        v-if="kind"
        class="outline-button compact-button"
        :aria-label="t('artifact.previewNamed', { name: artifact.name })"
        @click="openPreview"
      >
        {{ t('artifact.preview') }}
      </UiButton>
      <UiButton
        class="compact-button artifact-card-download"
        :aria-label="t('repository.downloadNamed', { name: artifact.name })"
        :disabled="downloading"
        @click="download"
      >
        <UiIcon name="download-2-line" />
        {{ t(downloading ? 'artifact.downloading' : 'repository.download') }}
      </UiButton>
      <UiAnchor hidden :element-ref="setDownloadLink" :download="artifact.name" />
    </UiBox>
    <ArtifactPreviewDialog
      v-if="kind && previewMounted"
      v-model="previewOpen"
      :kind="kind"
      :artifact="artifact"
      :downloading="downloading"
      :expired="expired"
      @download="download"
      @expired="expired = true"
    />
  </UiSection>
</template>

<style lang="less" scoped>
.artifact-card {
  display: grid;
  gap: 8px;
  max-width: 32rem;
  padding: 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
  color: var(--foreground);
}

.artifact-card:hover { border-color: var(--border-hover); }

.artifact-card-main,
.artifact-card-meta,
.artifact-card-actions {
  display: flex;
  align-items: center;
  gap: 6px;
}

.artifact-card-main { gap: 10px; }
.artifact-card-details { min-width: 0; }

.artifact-card-icon {
  display: grid;
  flex: none;
  width: 38px;
  height: 38px;
  place-items: center;
  border-radius: var(--radius-sm);
  color: var(--accent);
  background: var(--selection-bg);
  font-size: 1.15rem;
}

.artifact-card-name {
  display: block;
  font-size: 0.9rem;
  font-weight: 600;
  overflow-wrap: anywhere;
}

.artifact-card-meta,
.artifact-card-actions { flex-wrap: wrap; }

.artifact-card-meta {
  margin-top: 3px;
  color: var(--muted);
  font-size: 0.72rem;
}

.artifact-card-type {
  min-width: 0;
  overflow-wrap: anywhere;
  white-space: normal;
}

.artifact-card-summary,
.artifact-card-expired {
  overflow-wrap: anywhere;
  white-space: pre-wrap;
  font-size: 0.82rem;
}

.artifact-card-expired {
  padding: 6px 8px;
  border: 1px solid color-mix(in srgb, var(--danger) 32%, var(--border));
  border-radius: var(--radius-sm);
  color: var(--danger);
  background: color-mix(in srgb, var(--danger) 8%, var(--surface));
  font-weight: 500;
}

.artifact-card-download { gap: 6px; }
</style>
