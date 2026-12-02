<script setup lang="ts">
import { t } from '../../shared/i18n'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import { UiBox, UiHeader, UiSubheading } from '../../shared/ui/elements'

defineProps<{ title: string; busy?: boolean }>()
const emit = defineEmits<{ close: [] }>()
</script>

<template>
  <UiHeader class="dialog-header">
    <UiSubheading>{{ title }}</UiSubheading>
    <UiBox class="dialog-header-actions">
      <slot />
      <UiIconButton
        icon="close-line"
        :label="t('common.close')"
        :disabled="busy"
        @click="emit('close')"
      />
    </UiBox>
  </UiHeader>
</template>
