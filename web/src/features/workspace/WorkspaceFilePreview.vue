<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, shallowRef, useId, useTemplateRef } from 'vue'

import { messageFor } from '../../shared/errors'
import { HttpError, request } from '../../shared/http'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiCodeFile from '../../shared/ui/UiCodeFile.vue'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiTextarea from '../../shared/ui/UiTextarea.vue'
import { UiBox, UiButton, UiInline } from '../../shared/ui/elements'
import WorkspaceMediaPreview from './WorkspaceMediaPreview.vue'
import { filePreviewKind, readPreviewPdf } from './filePreview'
import type { PreviewText } from './filePreview'
import { fetchWorkspaceRawText, saveWorkspaceFile, workspaceRawUrl } from './workspaceApi'

const props = defineProps<{ sessionId: string; path: string; wrap: boolean }>()
const emit = defineEmits<{ unauthorized: []; changed: [] }>()
const kind = computed(() => filePreviewKind(props.path) ?? 'source')
const inlineUrl = computed(() => workspaceRawUrl(props.sessionId, props.path))
const documentUrl = ref<string>()
const source = shallowRef<PreviewText | null>()
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const draft = ref<string>()
const originalDraft = computed(() => source.value?.text.replace(/\r\n?/gu, '\n') ?? '')
const dirty = computed(() => draft.value !== undefined && draft.value !== originalDraft.value)
const discard = ref(false)
const version = ref(0)
const editor = useTemplateRef('editor')
const editButton = useTemplateRef('editButton')
const editorId = useId()
let afterDiscard: (() => void) | undefined
let reading: AbortController | undefined
let writing: AbortController | undefined

function clearDocumentUrl() {
  if (documentUrl.value) URL.revokeObjectURL(documentUrl.value)
  documentUrl.value = undefined
}

async function load() {
  if (loading.value) return
  const nextKind = kind.value
  if (nextKind === 'image') {
    version.value++
    return
  }
  reading = new AbortController()
  const { signal } = reading
  loading.value = true
  error.value = ''
  try {
    if (nextKind === 'pdf') {
      const response = await request(inlineUrl.value, undefined, signal, 'GET', 'no-store')
      const pdf = await readPreviewPdf(response)
      if (signal.aborted) return
      clearDocumentUrl()
      if (pdf) documentUrl.value = URL.createObjectURL(pdf)
    } else {
      const text = await fetchWorkspaceRawText(props.sessionId, props.path, signal)
      if (!signal.aborted) source.value = text
    }
  } catch (failure) {
    if (signal.aborted) return
    if (failure instanceof HttpError && failure.status === 401) emit('unauthorized')
    else error.value = messageFor(failure, 'repository.previewFailed')
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

function confirmLeave(action: () => void) {
  if (saving.value || discard.value) return
  if (!dirty.value) {
    action()
    return
  }
  afterDiscard = action
  discard.value = true
}

function stopEditing() {
  draft.value = undefined
}

function focusEditButton() {
  editButton.value?.$el.focus({ preventScroll: true })
}

function cancelEditing() {
  confirmLeave(() => {
    stopEditing()
    void nextTick(focusEditButton)
  })
}

async function startEditing() {
  draft.value = originalDraft.value
  await nextTick()
  const element: unknown = editor.value?.$el
  if (element instanceof HTMLTextAreaElement) element.focus({ preventScroll: true })
}

function confirmDiscard() {
  const action = afterDiscard
  afterDiscard = undefined
  discard.value = false
  stopEditing()
  action?.()
}

function refresh() {
  confirmLeave(() => {
    stopEditing()
    void load()
  })
}

async function save() {
  if (draft.value === undefined || !dirty.value || saving.value) return
  const original = source.value?.text ?? ''
  const usesCrlf = original.includes('\r\n') && !original.replaceAll('\r\n', '').includes('\n')
  const content = usesCrlf ? draft.value.replaceAll('\n', '\r\n') : draft.value
  writing = new AbortController()
  const { signal } = writing
  saving.value = true
  try {
    await saveWorkspaceFile(props.sessionId, props.path, content, signal)
    if (signal.aborted) return
    stopEditing()
    notify.success(t('repository.fileSaved'))
    emit('changed')
    await load()
    await nextTick(focusEditButton)
  } catch (failure) {
    if (signal.aborted) return
    if (failure instanceof HttpError && failure.status === 401) emit('unauthorized')
    else notify.error(messageFor(failure, 'repository.saveFailed'))
  } finally {
    if (!signal.aborted) saving.value = false
  }
}

function handleEditorKeydown(event: KeyboardEvent) {
  if (event.isComposing) return
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    cancelEditing()
  } else if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
    event.preventDefault()
    void save()
  }
}

onMounted(load)
onUnmounted(() => {
  reading?.abort()
  writing?.abort()
  clearDocumentUrl()
})

defineExpose({ refresh, confirmLeave, busy: computed(() => loading.value || saving.value) })
</script>

<template>
  <UiBox class="workspace-file-preview" :aria-busy="loading || saving">
    <UiBox v-if="draft !== undefined" class="workspace-file-editor">
      <UiBox class="file-media-tools">
        <UiButton class="compact-button" :disabled="saving || !dirty" @click="save">{{ t('settings.save') }}</UiButton>
        <UiButton class="outline-button compact-button" :disabled="saving" @click="cancelEditing">
          {{ t('common.cancel') }}
        </UiButton>
        <UiInline v-if="dirty" class="ui-badge" data-tone="warning">{{ t('repository.unsavedFile') }}</UiInline>
      </UiBox>
      <UiTextarea
        :id="editorId"
        ref="editor"
        v-model="draft"
        class="workspace-file-textarea"
        :label="t('repository.editNamed', { name: path })"
        bare
        :readonly="saving"
        spellcheck="false"
        @keydown="handleEditorKeydown"
      />
    </UiBox>
    <UiInline v-else-if="error" class="workspace-note">{{ error }}</UiInline>
    <UiInline v-else-if="loading" class="workspace-note">{{ t('filePreview.loading') }}</UiInline>
    <WorkspaceMediaPreview
      v-else
      :key="'media-' + version"
      :kind="kind"
      :name="path"
      :source="source"
      :url="kind === 'image' ? inlineUrl : documentUrl"
      :wrap="wrap"
    >
      <template v-if="source && !source.truncated" #actions>
        <UiButton ref="editButton" class="outline-button compact-button" @click="startEditing">{{ t('common.edit') }}</UiButton>
      </template>
      <template #source="{ text }">
        <UiCodeFile :name="path" :contents="text" :wrap="wrap" />
      </template>
    </WorkspaceMediaPreview>
    <UiConfirmDialog
      v-model="discard"
      :title="t('repository.discardFile')"
      :message="t('repository.discardFileConfirm')"
      @confirm="confirmDiscard"
    />
  </UiBox>
</template>

<style lang="less" scoped>
.workspace-file-preview,
.workspace-file-editor {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  min-height: 0;
  overflow: auto;
}

.workspace-file-editor .workspace-file-textarea {
  flex: 1 1 10rem;
  min-height: 8rem;
  width: auto;
  margin: 8px;
  padding: 10px 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  resize: vertical;
  font: 0.8rem/1.55 ui-monospace, monospace;
}
</style>
