<script setup lang="ts">
import Button from '@oxeu/center-common/ui/Button.vue'
import type { IconName } from './icons'

defineProps<{ icon: IconName; label: string }>()
</script>

<template>
  <Button
    class="icon-button"
    size="sm"
    variant="ghost"
    content="icon"
    :icon="icon"
    :aria-label="label"
    :title="label"
  />
</template>
