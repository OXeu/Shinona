<script setup lang="ts">
import { useTemplateRef } from 'vue'

import UiIcon from './UiIcon.vue'

defineProps<{ label: string; compact?: boolean }>()
const model = defineModel<string>({ required: true })
const input = useTemplateRef('input')

defineExpose({ focus: () => input.value?.focus({ preventScroll: true }) })
</script>

<template>
  <label
    class="input search-field"
    :class="{ 'search-field--compact': compact }"
    :title="label"
  >
    <UiIcon name="search-line" />
    <input
      ref="input"
      v-model="model"
      type="search"
      :aria-label="label"
      :placeholder="label"
    >
  </label>
</template>

<style lang="less" scoped>
.input.search-field--compact {
  height: 30px;
  min-height: 0;
  padding: 0 8px;
  border-radius: var(--radius-sm);
  background: var(--sidebar-bg);
  font-size: 0.75rem;
  box-shadow: none;
}

.search-field--compact input { font-size: inherit; }
</style>
