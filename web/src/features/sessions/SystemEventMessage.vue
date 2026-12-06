<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'

import { useCopyFeedback } from '../../shared/useCopyFeedback'
import { t } from '../../shared/i18n'
import type { MessageKey } from '../../shared/i18n'
import { formatRelativeTime, formatTime } from '../../shared/time'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiMarkdown from '../../shared/ui/UiMarkdown'
import { UiBox, UiButton, UiInline, UiPre, UiTime } from '../../shared/ui/elements'
import {
  collapsedSystemSummary,
  shouldCollapseSystemText,
  systemMessageIcon,
  systemMessageMetaItems,
  systemMessageTone,
} from './systemMessage'
import type { SystemMessageData } from './systemMessage'

const props = defineProps<{
  system: SystemMessageData
  text: string
  createdAt?: string
  now?: number
}>()
const emit = defineEmits<{ copy: []; error: [string] }>()

const badges = {
  webhook: 'systemMessage.badgeWebhook',
  warning: 'systemMessage.badgeWebhookDestroyed',
  a2a: 'systemMessage.badgeA2A',
  chatops: 'systemMessage.badgeChatOps',
  schedule: 'systemMessage.badgeSchedule',
  notice: 'systemMessage.badgeNotice',
} satisfies Record<ReturnType<typeof systemMessageTone>, MessageKey>

const tone = computed(() => systemMessageTone(props.system))
const icon = computed(() => systemMessageIcon(props.system))
const title = computed(() => {
  const { kind, title, scheduleName, webhookName, caller } = props.system
  if (kind === 'schedule' && scheduleName) return scheduleName
  if (kind === 'chatops') return title
  return title || webhookName || caller
})
const reason = computed(() => {
  switch (props.system.reason) {
    case 'expired': return t('systemMessage.reasonExpired')
    case 'call_limit_reached': return t('systemMessage.reasonCallLimitReached')
    case 'deleted': return t('systemMessage.reasonDeleted')
    default: return props.system.reason
  }
})
const metaItems = computed(() => systemMessageMetaItems(props.system, t))
const timestamp = computed(() => props.createdAt && Number.isFinite(Date.parse(props.createdAt)) ? props.createdAt : '')
const markdown = computed(() => {
  if (tone.value === 'schedule') return true
  const contentType = props.system.contentType?.split(';', 1)[0]?.trim().toLowerCase()
  return tone.value === 'a2a' && contentType === 'text/markdown'
})
const hasText = computed(() => !!props.text.trim())
const collapsible = computed(() => shouldCollapseSystemText(props.text))
const summary = computed(() => collapsedSystemSummary(props.text))
const expanded = ref(false)
const collapsed = computed(() => collapsible.value && !expanded.value)
const bodyId = useId()

watch(() => props.text, () => {
  expanded.value = false
})

const { copy } = useCopyFeedback({
  failure: 'chat.copyMessageFailed',
  onSuccess: () => emit('copy'),
  onError: (message) => emit('error', message),
})
</script>

<template>
  <UiBox class="system-event-card" :data-tone="tone">
    <UiBox class="system-event-header">
      <UiInline class="system-event-icon"><UiIcon :name="icon" /></UiInline>
      <UiBox class="system-event-heading">
        <UiInline class="system-event-badge">{{ t(badges[tone]) }}</UiInline>
        <UiInline v-if="title" class="system-event-title">{{ title }}</UiInline>
        <UiInline v-if="reason" class="system-event-reason">{{ reason }}</UiInline>
      </UiBox>
      <UiTime
        v-if="timestamp"
        class="system-event-time"
        :datetime="timestamp"
        :title="formatTime(timestamp)"
      >
        {{ formatRelativeTime(timestamp, now ?? Date.now(), { maxDays: 3 }) }}
      </UiTime>
    </UiBox>

    <UiBox v-if="metaItems.length" class="system-event-meta">
      <UiInline
        v-for="(item, index) in metaItems"
        :key="index"
        class="system-event-chip"
      >
        {{ item }}
      </UiInline>
    </UiBox>

    <UiBox v-if="hasText" class="system-event-content">
      <UiInline v-if="collapsed" class="system-event-summary">{{ summary }}</UiInline>
      <UiBox v-show="!collapsed" :id="bodyId">
        <UiMarkdown v-if="!collapsed && markdown" class="system-event-body" :text="text" />
        <UiPre v-else-if="!collapsed" class="system-event-body">{{ text }}</UiPre>
      </UiBox>
      <UiBox class="system-event-footer">
        <UiButton
          v-if="collapsible"
          class="ghost-button system-event-toggle"
          :aria-controls="bodyId"
          :aria-expanded="expanded"
          @click="expanded = !expanded"
        >
          <UiIcon :name="expanded ? 'arrow-up-s-line' : 'arrow-down-s-line'" />
          {{ expanded ? t('systemMessage.collapse') : t('systemMessage.expand') }}
        </UiButton>
        <UiIconButton
          class="system-event-copy"
          icon="file-copy-line"
          :label="t('systemMessage.copy')"
          @click="copy(text)"
        />
      </UiBox>
    </UiBox>
  </UiBox>
</template>

<style lang="less" scoped>
.system-event-card {
  --event-accent: var(--muted);
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  align-self: start;
  gap: 8px;
  width: min(100%, 38rem);
  min-width: 0;
  margin-inline-end: auto;
  padding: 12px 14px;
  border-radius: var(--radius-lg);
  background: color-mix(in srgb, var(--event-accent) 7%, var(--surface));
  overflow-wrap: anywhere;
}

.system-event-card[data-tone='webhook'] { --event-accent: var(--success); }
.system-event-card[data-tone='warning'] { --event-accent: var(--warning); }
.system-event-card:is([data-tone='a2a'], [data-tone='chatops']) { --event-accent: var(--link); }
.system-event-card[data-tone='schedule'] { --event-accent: var(--accent); }

.system-event-header,
.system-event-heading,
.system-event-meta,
.system-event-footer {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.system-event-header { gap: 8px; }
.system-event-heading { flex: 1; min-width: min(100%, 10rem); }

.system-event-icon {
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border-radius: var(--radius-md);
  color: var(--event-accent);
  background: color-mix(in srgb, var(--event-accent) 12%, var(--background));
  font-size: 1rem;
}

.system-event-badge {
  padding: 2px 8px;
  border-radius: var(--radius-full);
  color: var(--event-accent);
  background: color-mix(in srgb, var(--event-accent) 12%, var(--surface));
  font-size: 0.72rem;
  font-weight: 600;
  line-height: 1.3;
}

.system-event-title {
  color: var(--foreground);
  font-size: 0.875rem;
  font-weight: 650;
}

.system-event-time {
  margin-inline-start: auto;
  color: var(--muted);
  font-size: 0.75rem;
}

.system-event-reason,
.system-event-chip {
  padding: 1px 7px;
  border-radius: var(--radius-full);
  color: var(--muted);
  background: var(--surface);
  font-size: 0.75rem;
}

.system-event-reason {
  color: var(--foreground-soft);
}

.system-event-content {
  min-width: 0;
  padding: 2px 0 0;
}

.system-event-summary {
  color: var(--foreground-soft);
  font-size: 0.84rem;
  line-height: 1.5;
}
.system-event-body {
  margin: 0;
  color: var(--foreground);
  font-size: 0.84rem;
  line-height: 1.6;
}
pre.system-event-body {
  font-family: var(--font-sans);
  font-size: 0.84rem;
  line-height: 1.6;
  white-space: pre-wrap;
}
.system-event-footer { margin-top: 4px; }

.system-event-toggle {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-height: 32px;
  padding: 3px 6px;
  font-size: 0.8125rem;
}

.system-event-copy { margin-inline-start: auto; }
</style>
