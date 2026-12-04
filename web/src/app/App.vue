<script setup lang="ts">
import Button from '@oxeu/center-common/ui/Button.vue'
import DropdownMenu from '@oxeu/center-common/ui/DropdownMenu.vue'
import ToastViewport from '@oxeu/center-common/ui/ToastViewport.vue'
import WorkspaceShell from '@oxeu/center-common/ui/WorkspaceShell.vue'
import { iconComponents } from '@oxeu/center-common/ui/icons.ts'
import { computed, provide, ref, watchEffect } from 'vue'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'

import { useAuthStore } from '../features/auth/authStore'
import NotificationCenterTrigger from '../features/notifications/NotificationCenterTrigger.vue'
import { usePinAgentStore } from '../features/pin-agents/pinAgentStore'
import { provideWorkbench } from '../features/workbench/workbench'
import { userInitials } from '../shared/formatters'
import { t } from '../shared/i18n'
import { setNotificationLabels, notify } from '../shared/notifications'
import UiAvatar from '../shared/ui/UiAvatar.vue'
import { UiImage, UiInline } from '../shared/ui/elements'
import { icons } from '../shared/ui/icons'

const auth = useAuthStore()
const pins = usePinAgentStore()
const route = useRoute()
const router = useRouter()
const signingOut = ref(false)
const showWorkspace = computed(() => !!route.name && route.name !== 'login')
const name = computed(() => auth.user?.name || auth.user?.email.split('@')[0] || t('common.account'))
const initials = computed(() => userInitials(name.value))
const links = computed(() => [
  {
    href: '/', label: t('nav.sessions'), icon: 'chat-1-line',
    current: route.name === 'sessions' || route.name === 'session',
  },
  {
    href: '/pin-agents', label: t('nav.pinAgents'), icon: 'pushpin-line',
    current: route.name === 'pin-agents' || route.name === 'pin-agent',
  },
])

provide(iconComponents, icons)
watchEffect(() => setNotificationLabels(t('notifications.title'), t('common.close')))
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
  <WorkspaceShell
    v-if="showWorkspace"
    class="app-shell"
    :class="{ 'app-shell--workbench': workbenchPage }"
    sidebar-storage-key="shinona.sidebar-collapsed"
    :links="links"
    :nav-label="t('nav.primary')"
    :collapse-label="t('nav.collapseSidebar')"
    :expand-label="t('nav.expandSidebar')"
  >
    <template #brand>
      <RouterLink
        class="workspace-brand-link app-brand"
        :to="{ name: 'sessions' }"
        :aria-label="t('nav.home')"
        :title="t('nav.home')"
      >
        <UiImage
          src="/shinona-logo.webp"
          alt=""
          width="30"
          height="30"
        />
        <UiInline class="app-brand-name">{{ t('nav.brand') }}</UiInline>
      </RouterLink>
    </template>
    <template v-if="auth.user" #utilities>
      <NotificationCenterTrigger :account-id="auth.user.id" />
      <Button
        class="app-settings-link"
        href="/settings"
        variant="ghost"
        content="icon"
        icon="settings-3-line"
        :aria-label="t('nav.settings')"
        :title="t('nav.settings')"
        :aria-current="route.name === 'settings' ? 'page' : undefined"
      />
    </template>
    <template v-if="auth.user" #account>
      <DropdownMenu
        class="app-account"
        :label="t('common.account')"
        :trigger-label="name"
        block
      >
        <template #trigger>
          <UiAvatar :src="auth.user.avatarUrl" :initials="initials" />
        </template>
        <UiInline class="account-description">{{ auth.user.email || name }}</UiInline>
        <Button
          href="/account"
          variant="ghost"
          content="icon-text"
          icon="user-settings-line"
          align="start"
          block
        >
          {{ t('account.title') }}
        </Button>
        <Button
          href="/settings"
          variant="ghost"
          content="icon-text"
          icon="settings-3-line"
          align="start"
          block
        >
          {{ t('nav.settings') }}
        </Button>
        <Button
          v-if="auth.user.admin"
          href="/admin/users"
          variant="ghost"
          content="icon-text"
          icon="group-line"
          align="start"
          block
        >
          {{ t('adminUsers.title') }}
        </Button>
        <Button
          variant="ghost"
          content="icon-text"
          icon="logout-box-r-line"
          :disabled="signingOut"
          align="start"
          block
          @click="signOut"
        >
          {{ t('auth.signOut') }}
        </Button>
      </DropdownMenu>
    </template>
    <RouterView />
  </WorkspaceShell>
  <RouterView v-else />
  <ToastViewport />
</template>
