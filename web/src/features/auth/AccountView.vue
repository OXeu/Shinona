<script setup lang="ts">
import { computed, ref } from 'vue'

import { messageFor } from '../../shared/errors'
import { t } from '../../shared/i18n'
import { isSupportedImageType } from '../../shared/imageFiles'
import { notify } from '../../shared/notifications'
import UiAvatar from '../../shared/ui/UiAvatar.vue'
import UiImagePicker from '../../shared/ui/UiImagePicker.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import { UiBox, UiButton, UiForm, UiHeading, UiInline, UiSection, UiSubheading } from '../../shared/ui/elements'
import { accountApi } from './accountApi'
import { useAuthStore } from './authStore'

const auth = useAuthStore()
const nickname = ref(auth.user?.name ?? '')
const profileBusy = ref(false)
const avatar = ref('')
const avatarType = ref('')
const removeAvatar = ref(false)
const avatarSource = computed(() => {
  if (avatar.value) return 'data:' + avatarType.value + ';base64,' + avatar.value
  return removeAvatar.value ? undefined : auth.user?.avatarUrl
})
const initials = computed(() => (nickname.value.trim() || auth.user?.email || '?').slice(0, 2).toUpperCase())
const profileDirty = computed(() => nickname.value !== (auth.user?.name ?? '') || !!avatar.value || removeAvatar.value)

async function selectAvatar(files: File[]) {
  const file = files.at(0)
  if (!file) return
  if (file.size > 512 * 1024 || !isSupportedImageType(file.type)) {
    notify.error(t('account.invalidAvatar'))
    return
  }
  try {
    const bytes = new Uint8Array(await file.arrayBuffer())
    const parts: string[] = []
    for (let offset = 0; offset < bytes.length; offset += 8192) {
      parts.push(String.fromCharCode(...bytes.subarray(offset, offset + 8192)))
    }
    avatar.value = btoa(parts.join(''))
    avatarType.value = file.type
    removeAvatar.value = false
  } catch {
    notify.error(t('account.invalidAvatar'))
  }
}

function resetAvatar() {
  avatar.value = ''
  removeAvatar.value = !!auth.user?.hasAvatar
}

async function saveProfile() {
  if (profileBusy.value || !profileDirty.value) return
  profileBusy.value = true
  try {
    const response = await accountApi.updateProfile({
      name: nickname.value,
      avatar: avatar.value || undefined,
      removeAvatar: removeAvatar.value,
    })
    auth.apply(response)
    nickname.value = response.user?.name ?? ''
    avatar.value = ''
    removeAvatar.value = false
    notify.success(t('account.profileSaved'))
  } catch (error) {
    notify.error(messageFor(error, 'account.saveFailed'))
  } finally {
    profileBusy.value = false
  }
}
</script>

<template>
  <UiBox class="page account-page">
    <UiHeading>{{ t('account.title') }}</UiHeading>
    <UiSection class="account-section" :aria-label="t('account.profile')">
      <UiSubheading>{{ t('account.profile') }}</UiSubheading>
      <UiForm @submit.prevent="saveProfile">
        <UiBox class="account-avatar-controls">
          <UiAvatar :src="avatarSource" :initials="initials" />
          <UiImagePicker
            :label="t('account.chooseAvatar')"
            :disabled="profileBusy"
            :multiple="false"
            @files="selectAvatar"
          />
          <UiButton
            class="secondary-button"
            :hidden="!avatar && (!auth.user?.hasAvatar || removeAvatar)"
            :disabled="profileBusy"
            @click="resetAvatar"
          >
            {{ t('account.resetAvatar') }}
          </UiButton>
        </UiBox>
        <UiInput
          id="profile-nickname"
          v-model="nickname"
          :label="t('account.nickname')"
          autocomplete="nickname"
          :disabled="profileBusy"
        />
        <UiBox v-if="auth.user?.email">
          <UiInline>{{ t('auth.email') }}</UiInline>
          <UiInline class="account-hint">{{ auth.user.email }}</UiInline>
        </UiBox>
        <UiBox class="form-actions">
          <UiButton type="submit" :disabled="profileBusy || !profileDirty">{{ t('settings.save') }}</UiButton>
        </UiBox>
      </UiForm>
    </UiSection>
  </UiBox>
</template>

<style scoped lang="less">
.account-page { display: grid; gap: 20px; }
.account-section { display: grid; gap: 12px; }
.account-avatar-controls { display: flex; align-items: center; gap: 8px; }
.account-avatar-controls :deep(.ui-avatar) { width: 56px; height: 56px; font-size: 1rem; }
.account-hint { display: block; color: var(--muted); font-size: 0.875rem; margin-top: 4px; overflow-wrap: anywhere; }
</style>
