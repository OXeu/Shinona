<script setup lang="ts">
import SideDrawer from '@oxeu/center-common/ui/SideDrawer.vue'
import { t } from '../i18n'

defineProps<{ title: string; busy?: boolean; size?: 'normal' | 'wide' }>()
const open = defineModel<boolean>({ required: true })
</script>

<template>
  <SideDrawer
    :open="open"
    :title="title"
    :busy="busy"
    :size="size"
    :close-label="t('common.close')"
    :expand-label="t('common.fullWidth')"
    @close="open = false"
  >
    <template v-if="$slots.header" #header><slot name="header" /></template>
    <slot />
    <template v-if="$slots.footer" #footer><slot name="footer" /></template>
  </SideDrawer>
</template>
