<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiMarkdown from '../../shared/ui/UiMarkdown'
import { UiAnchor, UiBox, UiButton, UiImage, UiInline, UiObject, UiPre } from '../../shared/ui/elements'
import WorkspaceCsvPreview from './WorkspaceCsvPreview.vue'
import type { FilePreviewKind, PreviewText } from './filePreview'

const props = defineProps<{
  kind: FilePreviewKind
  name: string
  url?: string
  source?: PreviewText | null
  wrap?: boolean
}>()
const showingSource = ref(false)
const zoomed = ref(false)
const expanded = ref(false)
const failedImage = ref(false)
const showTools = computed(() => (props.url && !failedImage.value) ||
  ((props.kind === 'csv' || props.kind === 'markdown') && props.source?.text))

watch(() => props.url, () => {
  failedImage.value = false
  zoomed.value = false
})
</script>

<template>
  <UiBox class="file-media">
    <UiBox v-if="showTools || $slots.actions" class="file-media-tools">
      <template v-if="showTools && kind === 'image'">
        <UiButton class="outline-button compact-button" :aria-pressed="zoomed" @click="zoomed = !zoomed">
          {{ t(zoomed ? 'filePreview.fitImage' : 'filePreview.zoomImage') }}
        </UiButton>
        <UiButton class="outline-button compact-button" @click="expanded = true">{{ t('filePreview.open') }}</UiButton>
      </template>
      <UiAnchor
        v-else-if="showTools && kind === 'pdf'"
        class="outline-button compact-button"
        :href="url"
        target="_blank"
        rel="noopener noreferrer"
      >
        <UiIcon name="external-link-line" />
        {{ t('filePreview.open') }}
      </UiAnchor>
      <UiBox v-else-if="showTools" class="segmented-control">
        <UiButton class="segmented-option" :aria-pressed="!showingSource" @click="showingSource = false">
          {{ t(kind === 'csv' ? 'filePreview.table' : 'filePreview.rendered') }}
        </UiButton>
        <UiButton class="segmented-option" :aria-pressed="showingSource" @click="showingSource = true">
          {{ t('filePreview.source') }}
        </UiButton>
      </UiBox>
      <UiBox v-if="$slots.actions" class="file-media-actions">
        <slot name="actions" />
      </UiBox>
    </UiBox>

    <UiInline v-if="source?.truncated" class="workspace-note">{{ t('repository.truncated') }}</UiInline>
    <UiBox v-if="kind === 'image' && url && !failedImage" class="file-media-scroll">
      <UiImage
        class="file-media-image"
        :class="{ 'file-media-image--zoomed': zoomed }"
        :src="url"
        :alt="name"
        @error="failedImage = true"
      />
      <UiDialog v-model="expanded" class="file-media-dialog" :label="name">
        <UiImage class="file-media-image" :src="url" :alt="name" />
        <UiBox class="form-actions">
          <UiButton class="secondary-button" @click="expanded = false">{{ t('common.close') }}</UiButton>
        </UiBox>
      </UiDialog>
    </UiBox>
    <UiObject
      v-else-if="kind === 'pdf' && url"
      class="file-media-pdf"
      :data="url"
      type="application/pdf"
      :aria-label="name"
    >
      <UiInline class="workspace-note">{{ t('filePreview.unavailable') }}</UiInline>
    </UiObject>
    <UiBox v-else-if="source" class="file-media-scroll" tabindex="0">
      <UiInline v-if="!source.text" class="workspace-note">{{ t('repository.emptyPreview') }}</UiInline>
      <WorkspaceCsvPreview
        v-else-if="kind === 'csv' && !showingSource"
        :source="source"
        :name="name"
        :wrap="wrap"
      />
      <UiMarkdown
        v-else-if="kind === 'markdown' && !showingSource"
        class="file-media-markdown"
        :text="source.text"
      />
      <slot v-else name="source" :text="source.text">
        <UiPre class="file-preview-source" :class="{ 'file-preview-source--wrap': wrap }">{{ source.text }}</UiPre>
      </slot>
    </UiBox>
    <UiInline v-else class="workspace-note">{{ t('filePreview.unavailable') }}</UiInline>
  </UiBox>
</template>

<style lang="less">
.file-media {
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.file-media-tools {
  display: flex;
  flex: none;
  align-items: center;
  gap: 6px;
  height: 36px;
  padding-inline: 8px;
  border-bottom: 1px solid var(--border);
  font-size: 0.8rem;
}

.file-media-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-inline-start: auto;
}

.file-media-scroll { overflow: auto; }
.file-media-markdown { padding: 8px 12px; }

.file-media-image {
  display: block;
  max-width: 100%;
  max-height: 65vh;
  margin: 8px auto;
  object-fit: contain;
}

.file-media-image--zoomed {
  max-width: none;
  max-height: none;
}

.file-media-dialog.ui-dialog { width: min(64rem, calc(100% - 2rem)); }

.file-media-pdf {
  width: 100%;
  height: 55vh;
  min-height: 12rem;
  border: 0;
}

.file-preview-source {
  margin: 0;
  padding: 8px;
  font: 0.78rem/1.5 ui-monospace, monospace;
}

.file-preview-source--wrap {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
