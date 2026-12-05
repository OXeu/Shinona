<script setup lang="ts">
import { ref, useId, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import { UiBox, UiButton, UiForm, UiInline } from '../../shared/ui/elements'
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
  <UiSideDrawer
    v-model="open"
    :title="t('pinAgents.a2a.addPeer')"
    :busy="busy"
  >
    <UiForm :id="field + '-form'" class="ui-form--custom pin-dialog-form" @submit.prevent="addPeer">
      <UiBox class="pin-dialog-body">
        <UiBox class="field-group">
          <UiInput
            :id="field + '-url'"
            v-model="cardUrl"
            type="url"
            :label="t('pinAgents.a2a.peerCardUrl')"
            :aria-describedby="field + '-url-help'"
            :disabled="busy"
            autofocus
            required
          />
          <UiInline :id="field + '-url-help'" class="field-help">{{ t('pinAgents.a2a.addPeerHelp') }}</UiInline>
        </UiBox>
        <UiInput
          :id="field + '-token'"
          v-model="authToken"
          type="password"
          autocomplete="off"
          :label="t('pinAgents.a2a.peerBearerToken')"
          :disabled="busy"
        />
      </UiBox>
    </UiForm>
    <template #footer>
      <UiBox class="pin-drawer-footer">
        <UiButton class="outline-button" :disabled="busy" @click="open = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :form="field + '-form'" :disabled="busy || !cardUrl.trim()">
          {{ t('pinAgents.a2a.addPeer') }}
        </UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
</template>
