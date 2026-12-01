<script setup lang="ts">
import UiIcon from './UiIcon.vue'

defineProps<{ label: string; indeterminate?: boolean; disabled?: boolean }>()
const value = defineModel<boolean>({ required: true })
</script>

<template>
  <label class="ui-checkbox">
    <input
      v-model="value"
      type="checkbox"
      :aria-label="label"
      :indeterminate.prop="!!indeterminate"
      :disabled="disabled"
    >
    <span class="ui-checkbox-indicator" aria-hidden="true">
      <UiIcon v-if="value || indeterminate" :name="indeterminate ? 'subtract-line' : 'check-line'" />
    </span>
    <slot />
  </label>
</template>

<style lang="less" scoped>
.ui-checkbox {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  cursor: pointer;
}

.ui-checkbox input {
  position: absolute;
  width: 1px;
  height: 1px;
  margin: 0;
  padding: 0;
  overflow: hidden;
  clip-path: inset(50%);
}

.ui-checkbox-indicator {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  border: 1px solid var(--border-hover);
  border-radius: 4px;
  background: var(--background);
  font-size: 11px;
}

.ui-checkbox:has(input:is(:checked, :indeterminate)) .ui-checkbox-indicator {
  border-color: var(--primary);
  color: var(--on-primary);
  background: var(--primary);
}

.ui-checkbox:has(input:focus-visible) .ui-checkbox-indicator {
  outline: 2px solid var(--accent);
}

.ui-checkbox:has(input:disabled) {
  opacity: 0.55;
  cursor: default;
}
</style>
