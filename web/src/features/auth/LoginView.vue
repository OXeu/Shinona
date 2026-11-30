<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import UiLanguagePicker from '../../shared/ui/UiLanguagePicker.vue'
import { UiAnchor, UiBox, UiHeader, UiHeading, UiImage, UiInline } from '../../shared/ui/elements'
import { useAuthStore } from './authStore'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const checked = ref(false)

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
  <UiBox class="page login-page">
    <UiHeader class="login-header">
      <UiImage
        class="login-logo"
        src="/shinona-logo.webp"
        alt=""
        width="48"
        height="48"
      />
      <UiBox class="login-heading-row">
        <UiHeading>{{ t('auth.signInHeading') }}</UiHeading>
        <UiLanguagePicker class="login-language" boundary=".login-heading-row" text-trigger />
      </UiBox>
    </UiHeader>
    <UiAnchor v-if="auth.oauthEnabled" class="ghost-button login-action" href="/auth/oauth/start">
      {{ t('auth.oauthSignIn') }}
    </UiAnchor>
    <UiInline v-else-if="checked" class="login-unavailable">{{ t('auth.oidcUnavailable') }}</UiInline>
  </UiBox>
</template>

<style lang="less" scoped>
.login-header {
  display: grid;
  gap: 0.75rem;
  margin-block-end: 1.25rem;
}

.login-action {
  display: inline-flex;
  border-radius: var(--radius-full);
  background: var(--primary);
  color: var(--on-primary);
}

.login-action:hover { background: var(--primary-hover); color: var(--on-primary); }
.login-unavailable { color: var(--muted); }

.login-logo {
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  object-fit: cover;
  transition: transform 180ms cubic-bezier(0.34, 1.56, 0.64, 1);
}

.login-logo:hover {
  transform: translateY(-2px) rotate(-4deg);
}

@media (prefers-reduced-motion: reduce) {
  .login-logo { transition: none; }
  .login-logo:hover { transform: none; }
}

.login-heading-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem 1rem;
}

.login-heading-row h1 { font-size: 1.5rem; }
.login-language { margin-inline-start: auto; }
</style>
