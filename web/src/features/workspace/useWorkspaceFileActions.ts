import { computed, onUnmounted, ref } from 'vue'

import { messageFor } from '../../shared/errors'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import type { MessageKey } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { createWorkspaceDirectory, deleteWorkspacePath, uploadWorkspaceFile } from './workspaceApi'

export function useWorkspaceFileActions(
  props: { sessionId: string; folder: string; busy: boolean },
  events: { changed: () => void; unauthorized: () => void },
) {
  const operation = ref<'folder' | 'archive' | 'delete'>()
  const pendingFile = ref<File>()
  const pendingPath = ref('')
  const busy = ref(false)
  const disabled = computed(() => props.busy || busy.value)
  let writing: AbortController | undefined

  async function mutate(
    action: (signal: AbortSignal) => Promise<unknown>,
    success: MessageKey,
    failure: MessageKey,
  ) {
    if (busy.value) return
    writing = new AbortController()
    const { signal } = writing
    busy.value = true
    try {
      await action(signal)
      if (signal.aborted) return
      operation.value = undefined
      pendingFile.value = undefined
      notify.success(t(success))
      events.changed()
    } catch (error) {
      if (signal.aborted) return
      if (error instanceof HttpError && error.status === 401) events.unauthorized()
      else notify.error(messageFor(error, failure))
    } finally {
      if (!signal.aborted) busy.value = false
    }
  }

  function upload(file: File, extract: boolean) {
    return mutate(
      (signal) => uploadWorkspaceFile(props.sessionId, props.folder, file, extract, signal),
      extract ? 'repository.archiveExtracted' : 'repository.fileUploaded',
      'repository.uploadFailed',
    )
  }

  function chooseFile(file: File) {
    if (disabled.value || operation.value) return
    if (/\.(?:zip|tar\.gz|tgz)$/iu.test(file.name)) {
      pendingFile.value = file
      operation.value = 'archive'
    } else void upload(file, false)
  }

  function chooseDroppedFile(files?: FileList) {
    if (disabled.value || operation.value || !files?.length) return
    if (files.length > 1) notify.error(t('repository.oneFileAtATime'))
    else {
      const file = files.item(0)
      if (file) chooseFile(file)
    }
  }

  function askDelete(path: string) {
    pendingPath.value = path
    operation.value = 'delete'
  }

  function createFolder(name: string) {
    const path = props.folder === '.' ? name : props.folder + '/' + name
    return mutate(
      (signal) => createWorkspaceDirectory(props.sessionId, path, signal),
      'repository.folderCreated',
      'repository.folderFailed',
    )
  }

  function confirmUpload(extract: boolean) {
    if (pendingFile.value) void upload(pendingFile.value, extract)
  }

  function deleteFile() {
    return mutate(
      (signal) => deleteWorkspacePath(props.sessionId, pendingPath.value, signal),
      'repository.fileDeleted',
      'repository.deleteFailed',
    )
  }

  function dismiss() {
    if (busy.value) return
    operation.value = undefined
    pendingFile.value = undefined
  }

  onUnmounted(() => writing?.abort())
  return {
    operation, busy, disabled, pendingFile, pendingPath, chooseFile, chooseDroppedFile,
    askDelete, createFolder, confirmUpload, deleteFile, dismiss,
  }
}
