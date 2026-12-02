<script setup lang="ts">
import { computed } from 'vue'

import { t } from '../../shared/i18n'
import {
  UiBox, UiInline, UiPre, UiTable, UiTableBody, UiTableCell, UiTableHead, UiTableHeader, UiTableRow,
} from '../../shared/ui/elements'
import { parseCsvPreview } from './csvPreview'
import type { PreviewText } from './filePreview'

const props = defineProps<{ source: PreviewText; name: string; wrap?: boolean }>()
const preview = computed(() => parseCsvPreview(props.source.text, props.source.truncated))
</script>

<template>
  <UiBox v-if="preview?.rows.length" class="csv-preview">
    <UiInline v-if="preview.limited" class="workspace-note">{{ t('filePreview.csvLimited') }}</UiInline>
    <UiTable :aria-label="name">
      <UiTableHead>
        <UiTableRow>
          <UiTableHeader v-for="(cell, index) in preview.rows[0]" :key="index">{{ cell }}</UiTableHeader>
        </UiTableRow>
      </UiTableHead>
      <UiTableBody>
        <UiTableRow v-for="(row, index) in preview.rows.slice(1)" :key="index">
          <UiTableCell v-for="(cell, column) in row" :key="column">{{ cell }}</UiTableCell>
        </UiTableRow>
      </UiTableBody>
    </UiTable>
  </UiBox>
  <UiBox v-else>
    <UiInline v-if="!preview" class="workspace-note">{{ t('filePreview.csvInvalid') }}</UiInline>
    <UiPre class="file-preview-source" :class="{ 'file-preview-source--wrap': wrap }">{{ source.text }}</UiPre>
  </UiBox>
</template>

<style lang="less" scoped>
.csv-preview table {
  width: 100%;
  border-collapse: separate;
  border-spacing: 0;
  font-size: 0.8rem;
  font-variant-numeric: tabular-nums;
}

.csv-preview th,
.csv-preview td {
  padding: 6px 10px;
  max-width: 24rem;
  border-bottom: 1px solid var(--border);
  overflow-wrap: anywhere;
  text-align: start;
  white-space: pre-wrap;
  vertical-align: top;
}

.csv-preview th {
  position: sticky;
  top: 0;
  z-index: 1;
  border-bottom-color: var(--border-hover);
  color: var(--foreground);
  background: var(--sidebar-bg);
  font-weight: 600;
}

.csv-preview tbody tr:nth-child(even) {
  background: color-mix(in srgb, var(--sidebar-bg) 55%, transparent);
}

.csv-preview tbody tr:hover { background: var(--selection-bg); }
</style>
