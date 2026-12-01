<script setup lang="ts">
import { computed, ref } from 'vue'
import { RouterView, useRoute, useRouter } from 'vue-router'

import { useAuthStore } from '../features/auth/authStore'
import { usePinAgentStore } from '../features/pin-agents/pinAgentStore'
import { useSessionStore } from '../features/sessions/sessionStore'
import { provideWorkbench } from '../features/workbench/workbench'
import { t } from '../shared/i18n'
import { notify } from '../shared/notifications'
import UiToaster from '../shared/ui/UiToaster.vue'
import { UiBox, UiMain } from '../shared/ui/elements'
import AppHeader from './AppHeader.vue'

const auth = useAuthStore()
const sessions = useSessionStore()
const pins = usePinAgentStore()
const route = useRoute()
const router = useRouter()
const signingOut = ref(false)
const showHeader = computed(() => route.name !== 'login' && !!auth.user)
const workbenchPage = computed(() => ['sessions', 'session', 'pin-agents', 'pin-agent'].some(name => route.name === name))
const sessionId = computed(() => {
  if (route.name === 'session') return String(route.params.id)
  return route.name === 'pin-agent'
    ? pins.pinAgents.find(({ id }) => id === route.params.id)?.sessionId
    : undefined
})
provideWorkbench(() => workbenchPage.value, () => sessionId.value)

async function signOut() {
  if (signingOut.value) return
  signingOut.value = true
  try {
    await auth.signOut()
    sessions.useAccount(undefined)
    pins.useAccount(undefined)
    notify.success(t('auth.signedOut'))
    await router.replace({ name: 'login' })
  } catch {
    notify.error(t('auth.signOutFailed'))
  } finally {
    signingOut.value = false
  }
}
</script>

<template>
  <UiBox class="app-shell">
    <AppHeader
      v-if="showHeader"
      :workbench-page="workbenchPage"
      :session-selected="!!sessionId"
      :signing-out="signingOut"
      @sign-out="signOut"
    />
    <UiMain class="app-main">
      <RouterView />
    </UiMain>
  </UiBox>
  <UiToaster :below-header="showHeader" />
</template>
