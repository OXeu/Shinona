<script setup lang="ts">
import Icon from '@oxeu/center-common/ui/Icon.vue'
import type { IconName } from './icons'

defineProps<{ name: IconName }>()
</script>

<template>
  <Icon :name="name" />
</template>
