<script setup lang="ts">
import { ref, useId, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiDialog from '../../shared/ui/UiDialog.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import { UiBox, UiButton, UiForm, UiInline, UiSubheading } from '../../shared/ui/elements'
import { pinAgentApi } from './pinAgentApi'
import type { A2APeer } from './pinAgentApi'
import { useAsyncAction } from '../../shared/useAsyncAction'

const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ added: [peer: A2APeer] }>()
const field = useId()
const { busy, perform } = useAsyncAction('pinAgents.a2a.actionFailed')
const cardUrl = ref('')
const authToken = ref('')

watch(open, () => {
  cardUrl.value = ''
  authToken.value = ''
})

function addPeer() {
  const url = cardUrl.value.trim()
  if (!url) return
  void perform(async (signal) => {
    const { peer } = await pinAgentApi.addPeer({ cardUrl: url, authToken: authToken.value || undefined }, signal)
    if (!signal.aborted) emit('added', peer)
  })
}
</script>

<template>
  <UiDialog
    v-model="open"
    class="pin-dialog"
    :label="t('pinAgents.a2a.addPeer')"
    :busy="busy"
  >
    <UiSubheading>{{ t('pinAgents.a2a.addPeer') }}</UiSubheading>
    <UiForm @submit.prevent="addPeer">
      <UiInput
        :id="field + '-url'"
        v-model="cardUrl"
        type="url"
        :label="t('pinAgents.a2a.peerCardUrl')"
        :aria-describedby="field + '-url-help'"
        :disabled="busy"
        required
      />
      <UiInline :id="field + '-url-help'" class="pin-help">{{ t('pinAgents.a2a.addPeerHelp') }}</UiInline>
      <UiInput
        :id="field + '-token'"
        v-model="authToken"
        type="password"
        autocomplete="off"
        :label="t('pinAgents.a2a.peerBearerToken')"
        :disabled="busy"
      />
      <UiBox class="form-actions">
        <UiButton class="secondary-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :disabled="busy || !cardUrl.trim()">{{ t('pinAgents.a2a.addPeer') }}</UiButton>
      </UiBox>
    </UiForm>
  </UiDialog>
</template>
