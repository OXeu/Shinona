<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, useTemplateRef } from 'vue'

import { messageFor } from '../../shared/errors'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import UiCodePreview from '../../shared/ui/UiCodePreview.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import { UiAnchor, UiBox, UiHeader, UiInline, UiSection, UiSubheading } from '../../shared/ui/elements'
import WorkspaceFilePreview from './WorkspaceFilePreview.vue'
import { workspaceApi, workspaceRawUrl } from './workspaceApi'
import type { WorkspacePreview } from './workspaceApi'
import { workspacePatchFiles } from './workspaceInspection'
import type { WorkspaceInspection } from './workspaceInspection'

const props = defineProps<{ sessionId: string; inspection: WorkspaceInspection }>()
const emit = defineEmits<{ back: []; unauthorized: []; changed: [] }>()
const panel = shallowRef<HTMLElement | null>(null)
const preview = ref<WorkspacePreview | null>(null)
const loading = ref(false)
const error = ref('')
const wrap = ref(false)
const filePreview = useTemplateRef('filePreview')
const busy = computed(() => loading.value || filePreview.value?.busy)
const patchFiles = computed(() => props.inspection.diff && preview.value ? workspacePatchFiles(preview.value.text) : [])
let reading: AbortController | undefined

function setPanel(element: HTMLElement | null) {
  panel.value = element
}

async function loadDiff() {
  if (loading.value) return
  reading = new AbortController()
  const { signal } = reading
  const { path, diff, revision } = props.inspection
  loading.value = true
  error.value = ''
  try {
    const result = await workspaceApi.preview(props.sessionId, path, diff, revision, signal)
    if (!signal.aborted) preview.value = result
  } catch (failure) {
    if (signal.aborted) return
    if (failure instanceof HttpError && failure.status === 401) emit('unauthorized')
    else error.value = messageFor(failure, 'repository.previewFailed')
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

function refresh() {
  if (busy.value) return
  if (props.inspection.diff) void loadDiff()
  else filePreview.value?.refresh()
}

function confirmLeave(action: () => void) {
  if (filePreview.value) filePreview.value.confirmLeave(action)
  else action()
}

function escape(event: KeyboardEvent) {
  if (event.target instanceof Element && event.target.closest('dialog[open]')) return
  emit('back')
}

defineExpose({ confirmLeave })

onMounted(() => {
  panel.value?.focus({ preventScroll: true })
  if (props.inspection.diff) void loadDiff()
})
onUnmounted(() => reading?.abort())
</script>

<template>
  <UiSection
    :element-ref="setPanel"
    class="workspace-card"
    :aria-label="inspection.title"
    :aria-busy="busy"
    tabindex="-1"
    @keydown.esc.stop="escape"
  >
    <UiHeader class="workspace-card-header">
      <UiIconButton
        class="workspace-card-icon-btn"
        icon="arrow-left-line"
        :label="t('repository.closePreview')"
        @click="emit('back')"
      />
      <UiSubheading class="workspace-card-title workspace-ellipsis" :title="inspection.title">
        {{ inspection.title }}
      </UiSubheading>
      <UiInline
        v-if="inspection.status"
        class="workspace-status"
        :data-status="inspection.status"
        :title="t('repository.fileStatus', { status: inspection.status })"
      >
        {{ inspection.status }}
      </UiInline>
      <UiBox class="workspace-card-end">
        <UiAnchor
          v-if="!inspection.diff"
          class="icon-button workspace-card-icon-btn"
          :href="workspaceRawUrl(sessionId, inspection.path, true)"
          :aria-label="t('repository.downloadFile')"
          :title="t('repository.downloadFile')"
          download
        >
          <UiIcon name="download-2-line" />
        </UiAnchor>
        <UiIconButton
          class="workspace-card-icon-btn"
          icon="text-wrap"
          :label="t('repository.wrapLines')"
          :aria-pressed="wrap"
          @click="wrap = !wrap"
        />
        <UiIconButton
          class="workspace-card-icon-btn"
          icon="refresh-line"
          :label="t('repository.refreshPreview')"
          :aria-disabled="busy"
          @click="refresh"
        />
      </UiBox>
    </UiHeader>
    <template v-if="inspection.diff">
      <UiInline v-if="error && preview?.text" class="workspace-note">{{ error }}</UiInline>
      <UiInline v-if="preview?.truncated" class="workspace-note">{{ t('repository.truncated') }}</UiInline>
      <UiBox v-if="preview?.text" class="workspace-code-scroll" tabindex="0">
        <UiCodePreview
          :name="inspection.path || inspection.title"
          :text="preview.text"
          :diffs="patchFiles"
          :plain="!patchFiles.length"
          :wrap="wrap"
        />
      </UiBox>
      <UiBox v-else-if="error || loading || preview" class="workspace-empty-state">
        {{ error || t(loading ? 'repository.loading' : 'repository.emptyPreview') }}
      </UiBox>
    </template>
    <WorkspaceFilePreview
      v-else
      :key="sessionId"
      ref="filePreview"
      :session-id="sessionId"
      :path="inspection.path"
      :wrap="wrap"
      @changed="emit('changed')"
      @unauthorized="emit('unauthorized')"
    />
  </UiSection>
</template>
