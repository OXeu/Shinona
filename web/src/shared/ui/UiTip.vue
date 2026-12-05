<script setup lang="ts">
import UiIcon from './UiIcon.vue'
import type { IconName } from './icons'

defineProps<{
  tone?: 'info' | 'warning' | 'accent'
  icon?: IconName
}>()
</script>

<template>
  <div class="ui-tip" :data-tone="tone">
    <UiIcon v-if="icon" :name="icon" class="ui-tip-icon" />
    <div class="ui-tip-body"><slot /></div>
  </div>
</template>

<style lang="less" scoped>
.ui-tip {
  --tip-tone: var(--link);
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid color-mix(in srgb, var(--tip-tone) 34%, var(--border));
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--tip-tone) 7%, var(--surface));
}
.ui-tip[data-tone='warning'] { --tip-tone: var(--warning); }
.ui-tip[data-tone='accent'] { --tip-tone: var(--accent); }
.ui-tip-icon {
  flex: none;
  margin-top: 2px;
  color: var(--tip-tone);
}
.ui-tip-body {
  display: grid;
  flex: 1;
  gap: 8px;
  min-width: 0;
}
</style>
