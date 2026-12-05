<script setup lang="ts">
import { useId } from 'vue'

import UiIcon from './UiIcon.vue'

defineProps<{
  label: string
  description?: string
  disabled?: boolean
  compact?: boolean
  bare?: boolean
}>()

const modelValue = defineModel<boolean>({ required: true })
const descriptionId = useId()
</script>

<template>
  <button
    type="button"
    role="switch"
    class="ui-switch"
    :class="{ 'ui-switch--compact': compact, 'ui-switch--bare': bare }"
    :aria-label="label"
    :title="bare ? label : undefined"
    :aria-describedby="description ? descriptionId : undefined"
    :aria-checked="modelValue"
    :disabled="disabled"
    @click="modelValue = !modelValue"
  >
    <span v-if="!bare" class="ui-switch-text">
      <span>{{ label }}</span>
      <span v-if="description" :id="descriptionId" class="ui-switch-description">{{ description }}</span>
    </span>
    <span v-else-if="description" :id="descriptionId" hidden>{{ description }}</span>
    <span class="ui-switch-track" aria-hidden="true">
      <span class="ui-switch-thumb">
        <UiIcon :name="modelValue ? 'check-line' : 'subtract-line'" />
      </span>
    </span>
  </button>
</template>

<style lang="less" scoped>
.ui-switch {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  width: 100%;
  min-height: 44px;
  padding: 8px 10px;
  color: var(--foreground);
  background: transparent;
  text-align: start;
  white-space: normal;
}

.ui-switch--compact {
  min-height: 32px;
  padding: 4px 8px;
  font-size: 0.875rem;
}

.ui-switch--bare {
  display: inline-flex;
  flex: none;
  width: calc(2.75rem + 4px);
  min-width: calc(2.75rem + 4px);
  min-height: calc(1.5rem + 4px);
  padding: 2px;
  gap: 0;
  border-radius: var(--radius-full);
}

.ui-switch:hover:not(:disabled) { background: var(--sidebar-bg); }
.ui-switch:focus-visible { box-shadow: inset 0 0 0 2px var(--focus-ring); }

.ui-switch-text {
  display: grid;
  gap: 2px;
  min-width: 0;
  overflow-wrap: anywhere;
}

.ui-switch-description {
  color: var(--muted);
  font-size: 0.8125rem;
  font-weight: 400;
}

.ui-switch-track {
  display: flex;
  align-items: center;
  flex: none;
  width: 2.75rem;
  min-width: 2.75rem;
  height: 1.5rem;
  padding-inline: 2px;
  box-sizing: border-box;
  border-radius: var(--radius-full);
  background: var(--selection-bg);
  transition: background-color 180ms ease;
}

.ui-switch-thumb {
  display: grid;
  flex: none;
  place-items: center;
  width: 1.125rem;
  height: 1.125rem;
  border-radius: var(--radius-full);
  color: var(--muted);
  background: var(--surface);
  font-size: 0.75rem;
  box-shadow: 0 1px 2px var(--border);
  transform: translateX(var(--thumb-offset, 0)) scale(var(--thumb-scale, 1));
  transition: transform 200ms cubic-bezier(0.34, 1.56, 0.64, 1), color 160ms ease;
}

.ui-switch:active:not(:disabled) .ui-switch-thumb { --thumb-scale: 0.92; }

.ui-switch[aria-checked='true'] .ui-switch-track {
  background: var(--primary);
}

.ui-switch[aria-checked='true'] .ui-switch-thumb {
  --thumb-offset: calc(2.75rem - 1.125rem - 4px);
  color: var(--accent);
}

@media (prefers-reduced-motion: reduce) {
  .ui-switch,
  .ui-switch-track,
  .ui-switch-thumb { transition: none; }
}
</style>
