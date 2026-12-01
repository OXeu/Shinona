<script setup lang="ts">
import { icons } from './icons'
import type { IconName } from './icons'

defineProps<{ name: IconName }>()
</script>

<template>
  <component :is="icons[name]" class="ui-icon" aria-hidden="true" />
</template>

<style lang="less" scoped>
.ui-icon {
  display: inline-block;
  width: 1em;
  height: 1em;
  flex-shrink: 0;
  vertical-align: -0.125em;
}
</style>
