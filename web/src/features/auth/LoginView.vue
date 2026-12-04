<script setup lang="ts">
import AuthCard from '@oxeu/center-common/ui/AuthCard.vue'
import WorkspaceShell from '@oxeu/center-common/ui/WorkspaceShell.vue'
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiLanguagePicker from '../../shared/ui/UiLanguagePicker.vue'
import { UiInline } from '../../shared/ui/elements'
import { useAuthStore } from './authStore'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const checked = ref(false)
const oauthHref = new URL('/auth/oauth/start', location.origin).href

onMounted(async () => {
  if (route.query.oauth === 'failed') {
    notify.error(t('auth.oauthFailed'))
    await router.replace({ name: 'login' })
  }
  try {
    await auth.refresh()
    checked.value = true
    if (auth.user) await router.replace({ name: 'sessions' })
  } catch {
    notify.error(t('auth.connectionFailed'))
  }
})
</script>

<template>
  <WorkspaceShell mode="auth">
    <template #utilities>
      <UiLanguagePicker boundary=".workspace-shell" text-trigger />
    </template>
    <AuthCard
      :title="t('auth.signInHeading')"
      logo-src="/shinona-logo.webp"
      :oauth-href="auth.oauthEnabled ? oauthHref : undefined"
      :oauth-label="t('auth.oauthSignIn')"
    >
      <template v-if="checked && !auth.oauthEnabled" #body>
        <UiInline class="login-unavailable">{{ t('auth.oidcUnavailable') }}</UiInline>
      </template>
    </AuthCard>
  </WorkspaceShell>
</template>

<style lang="less" scoped>
.login-unavailable { color: var(--muted); }
</style>
