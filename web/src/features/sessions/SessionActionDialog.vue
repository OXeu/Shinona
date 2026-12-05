<script setup lang="ts">
import { computed, onUnmounted, ref, useId } from 'vue'

import { messageFor } from '../../shared/errors'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import { UiBox, UiButton, UiForm } from '../../shared/ui/elements'
import { sessionTitle } from './presentation'
import type { SessionAction } from './presentation'
import { sessionApi } from './sessionApi'
import type { SessionSummary } from './sessionModels'
import { useSessionStore } from './sessionStore'

const emit = defineEmits<{ updated: [session: SessionSummary]; archived: [id: string] }>()
const store = useSessionStore()
const request = new AbortController()
const inputId = useId()
const dialogOpen = ref(false)
const dialogAction = ref<'rename' | 'remove'>('rename')
const target = ref<SessionSummary>()
const title = ref('')
const saving = ref(false)
const dialogTitle = computed(() => t(dialogAction.value === 'rename' ? 'sessions.renameTitle' : 'sessions.removeTitle'))

function handleUpdate(session: SessionSummary) {
  store.upsert(session)
  emit('updated', session)
}

async function perform(action: SessionAction, item: SessionSummary) {
  if (saving.value) return
  if (action !== 'pin') {
    target.value = item
    title.value = sessionTitle(item)
    dialogAction.value = action
    dialogOpen.value = true
    return
  }

  saving.value = true
  try {
    const updateSession = await sessionApi.update(item.id, { pinned: !item.pinned }, request.signal)
    if (request.signal.aborted) return
    handleUpdate(updateSession)
    notify.success(t(updateSession.pinned ? 'sessions.pinnedToast' : 'sessions.unpinnedToast'))
  } catch (error) {
    if (!request.signal.aborted) notify.error(messageFor(error, 'sessions.pinFailed'))
  } finally {
    saving.value = false
  }
}

async function save() {
  const item = target.value
  if (!item || saving.value) return
  if (dialogAction.value === 'rename' && !title.value.trim()) {
    notify.error(t('sessions.enterTitle'))
    return
  }
  saving.value = true
  try {
    if (dialogAction.value === 'remove') {
      await sessionApi.archive(item.id, request.signal)
      if (request.signal.aborted) return
      store.remove(item.id)
      emit('archived', item.id)
      notify.success(t('sessions.removed'))
    } else {
      const updateSession = await sessionApi.update(item.id, { title: title.value }, request.signal)
      if (request.signal.aborted) return
      handleUpdate(updateSession)
      notify.success(t('sessions.renamed'))
    }
    dialogOpen.value = false
  } catch (error) {
    if (!request.signal.aborted) notify.error(messageFor(error, 'sessions.updateFailed'))
  } finally {
    saving.value = false
  }
}

defineExpose({ perform })
onUnmounted(() => request.abort())
</script>

<template>
  <UiSideDrawer
    v-if="dialogAction === 'rename'"
    v-model="dialogOpen"
    :title="dialogTitle"
    :busy="saving"
  >
    <UiForm :id="inputId + '-form'" @submit.prevent="save">
      <UiInput
        :id="inputId"
        v-model="title"
        :label="t('sessions.title')"
        :disabled="saving"
        maxlength="80"
        autofocus
      />
    </UiForm>
    <template #footer>
      <UiBox class="drawer-footer-actions">
        <UiButton class="outline-button" :disabled="saving" @click="dialogOpen = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :form="inputId + '-form'" :disabled="saving">{{ t('sessions.saveTitle') }}</UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
  <UiConfirmDialog
    v-else
    v-model="dialogOpen"
    :title="dialogTitle"
    :message="t('sessions.archiveConfirm', { title: target ? sessionTitle(target) : '' })"
    :busy="saving"
    @confirm="save"
  />
</template>
