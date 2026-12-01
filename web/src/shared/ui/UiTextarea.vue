<script setup lang="ts">
defineOptions({ inheritAttrs: false })
defineProps<{ id: string; label: string; bare?: boolean }>()
const value = defineModel<string>({ required: true })
</script>

<template>
  <textarea
    v-if="bare"
    :id="id"
    v-model="value"
    class="ui-textarea-bare"
    :aria-label="label"
    v-bind="$attrs"
  />
  <div v-else class="field">
    <div :class="{ 'field-heading': $slots.help }">
      <label :for="id">{{ label }}</label>
      <slot name="help" />
    </div>
    <textarea :id="id" v-model="value" v-bind="$attrs" />
  </div>
</template>

<style lang="less" scoped>
.ui-textarea-bare {
  flex: 1 1 0;
  height: 100%;
  min-height: 0;
  padding: 0;
  border: 0;
  border-radius: 0;
  background: transparent;
  resize: none;
}
</style>
