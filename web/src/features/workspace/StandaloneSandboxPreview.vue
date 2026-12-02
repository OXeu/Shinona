<script setup lang="ts">
import { computed } from 'vue'

import { t } from '../../shared/i18n'
import { UiBox, UiIframe } from '../../shared/ui/elements'
import { previewFrameFromFragment } from './previewFrame'

const props = defineProps<{ fragment: string }>()
const frame = computed(() => previewFrameFromFragment(props.fragment, window.location.origin))
</script>

<template>
  <UiIframe
    v-if="frame"
    class="standalone-preview"
    :src="frame.url"
    :sandbox="frame.sandbox"
    :title="t('portPreview.heading')"
    referrerpolicy="no-referrer"
  />
  <UiBox v-else class="page">{{ t('portPreview.connectFailed') }}</UiBox>
</template>

<style lang="less" scoped>
.standalone-preview {
  display: block;
  width: 100%;
  height: 100%;
  border: 0;
  background: white;
}
</style>
