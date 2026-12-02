<script lang="ts">
import { defineAsyncComponent } from 'vue'

const AgentRichContent = defineAsyncComponent(() => import('./AgentRichContent.vue'))
const ArtifactCard = defineAsyncComponent(() => import('./ArtifactCard.vue'))
</script>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'

import { useCopyFeedback } from '../../shared/useCopyFeedback'
import { formatCompactTokens, formatList, formatNumber } from '../../shared/formatters'
import { t } from '../../shared/i18n'
import { formatRelativeTime, formatTime } from '../../shared/time'
import UiDisclosure from '../../shared/ui/UiDisclosure.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiMarkdown from '../../shared/ui/UiMarkdown'
import { UiBox, UiButton, UiInline, UiTime } from '../../shared/ui/elements'
import type { IconName } from '../../shared/ui/icons'
import AgentActivityLabel from './AgentActivityLabel.vue'
import AgentToolCall from './AgentToolCall.vue'
import { activityCategories, activityIcons, hasSettled, messageChunks } from './agentMessageParts'
import { parseArtifactPart } from './artifactPart'
import type { Turn, TurnPart } from './sessionModels'
import type { TurnRevealState } from './transcriptPacer'

const props = defineProps<{ turn: Turn; now: number; reveal?: TurnRevealState }>()
const emit = defineEmits<{ error: [message: string] }>()
const processId = useId()
const openGroups = ref(new Set<number>())
const { copy: copyAnswer, copied } = useCopyFeedback({
  success: 'chat.answerCopied',
  failure: 'chat.copyFailed',
  resetAfter: 1400,
  onSuccess: () => emit('error', ''),
  onError: (message) => emit('error', message),
})
const revealing = computed(() => !!props.reveal?.revealing)
const settled = computed(() => hasSettled(props.turn) && !revealing.value)
watch(settled, (isSettled) => {
  if (isSettled) openGroups.value.clear()
})
const completed = computed(() => props.turn.status === 'SUCCEEDED' && !revealing.value)
const tokenUsage = computed(() => {
  const usage = props.turn.tokenUsage
  return usage ? t('chat.tokenUsage', {
    input: formatCompactTokens(usage.input),
    cached: formatCompactTokens(usage.cached),
    output: formatCompactTokens(usage.output),
  }) : ''
})
const chunks = computed(() => messageChunks(props.turn))
const lastProcess = computed(() => chunks.value.findLast((chunk) => chunk.kind === 'process'))
const waiting = computed(() => props.turn.status === 'RUNNING' && !revealing.value && chunks.value.at(-1)?.kind !== 'process')
const elapsed = computed(() => {
  if (!props.turn.startedAt) return t('chat.processCompleted')
  const duration = Date.parse(props.turn.updatedAt) - Date.parse(props.turn.startedAt)
  if (!Number.isFinite(duration) || duration < 0) return t('chat.processCompleted')
  const seconds = Math.max(1, Math.round(duration / 1000))
  return t('chat.processDuration', { minutes: formatNumber(Math.floor(seconds / 60)), seconds: formatNumber(seconds % 60) })
})
const displayedChunks = computed(() => chunks.value.map((chunk) => {
  if (chunk.kind === 'artifact') return { ...chunk, artifact: parseArtifactPart(chunk.part) }
  if (chunk.kind !== 'process') return chunk
  const active = !hasSettled(props.turn) && chunk === chunks.value.at(-1)
  const summary: { text: string; icon: IconName } = completed.value && chunk === lastProcess.value
    ? { text: elapsed.value, icon: 'time-line' }
    : activity(chunk.parts, active)
  return { ...chunk, summary, animate: active && props.turn.status === 'RUNNING' }
}))

function partReveal(index: number) {
  return props.reveal?.parts?.get(index)
}

function isEntering(index: number) {
  return !!props.reveal?.enteringParts?.has(index)
}

function activity(parts: TurnPart[], active: boolean) {
  const categories = activityCategories(parts, active)
  const category = categories[0] ?? 'thinking'
  const labels = categories.slice(0, 3).map((category) => t(`chat.activity.${category}`))
  const latest = parts.at(-1)
  const estimatedTokens = latest?.kind === 'thinking' ? latest.estimatedTokens : undefined
  if (active && category === 'thinking' && estimatedTokens) {
    return {
      icon: activityIcons.thinking,
      text: t('chat.activeThinkingTokens', { count: formatNumber(estimatedTokens) }),
    }
  }
  return {
    icon: activityIcons[category],
    text: active ? t('chat.activeActivity', { activity: labels[0] ?? '' }) : formatList(labels),
  }
}

function toggleGroup(index: number) {
  if (openGroups.value.has(index)) openGroups.value.delete(index)
  else openGroups.value.add(index)
}

function copy() {
  return copyAnswer(props.turn.output, 'answer')
}
</script>

<template>
  <UiBox class="agent-message">
    <UiInline v-show="completed && !lastProcess" class="agent-completion-label">{{ elapsed }}</UiInline>

    <UiBox
      v-show="displayedChunks.length"
      class="agent-process"
    >
      <template v-for="chunk in displayedChunks" :key="chunk.kind === 'process' ? chunk.index : chunk.part.index">
        <UiMarkdown
          v-if="chunk.kind === 'text'"
          class="agent-answer"
          :text="chunk.part.text ?? ''"
          :reveal="partReveal(chunk.part.index)"
        />
        <AgentRichContent
          v-else-if="chunk.kind === 'ui'"
          :class="{ 'agent-chunk-enter': isEntering(chunk.part.index) }"
          :format="chunk.part.tool ?? ''"
          :payload="chunk.part.output ?? ''"
          :summary="chunk.part.text ?? ''"
        />
        <template v-else-if="chunk.kind === 'artifact'">
          <ArtifactCard
            v-if="chunk.artifact"
            :key="chunk.artifact.id"
            :artifact="chunk.artifact"
            :class="{ 'agent-chunk-enter': isEntering(chunk.part.index) }"
          />
          <UiInline v-else>{{ t('artifact.invalid') }}</UiInline>
        </template>
        <UiBox v-else-if="chunk.kind === 'process'" :class="{ 'agent-chunk-enter': isEntering(chunk.index) }">
          <UiButton
            class="agent-process-toggle"
            :aria-label="chunk.summary.text"
            :aria-expanded="openGroups.has(chunk.index)"
            :aria-controls="processId + '-' + chunk.index"
            @click="toggleGroup(chunk.index)"
          >
            <UiIcon :name="chunk.summary.icon" />
            <AgentActivityLabel
              v-if="chunk.animate"
              :text="chunk.summary.text"
            />
            <UiInline v-else>{{ chunk.summary.text }}</UiInline>
            <UiIcon :name="openGroups.has(chunk.index) ? 'arrow-down-s-line' : 'arrow-right-s-line'" />
          </UiButton>
          <UiBox v-show="openGroups.has(chunk.index)" :id="processId + '-' + chunk.index" class="agent-process-member">
            <template v-for="part in openGroups.has(chunk.index) ? chunk.parts : []" :key="part.index">
              <UiMarkdown
                v-if="part.kind === 'text'"
                class="agent-answer"
                :text="part.text ?? ''"
              />
              <UiDisclosure v-else-if="part.kind === 'thinking'">
                <template #summary>
                  <UiBox class="agent-part-heading">
                    <UiIcon class="agent-disclosure-chevron" name="arrow-right-s-line" />
                    <UiIcon name="brain-line" /> {{ t('chat.activity.thinking') }}
                  </UiBox>
                </template>
                <UiMarkdown
                  class="agent-part-detail"
                  :text="part.text ?? ''"
                  :reveal="partReveal(part.index)"
                />
              </UiDisclosure>
              <AgentToolCall
                v-else-if="part.kind === 'tool'"
                :part="part"
              />
            </template>
          </UiBox>
        </UiBox>
      </template>
    </UiBox>

    <UiBox
      v-show="waiting"
      class="agent-current-activity"
      role="group"
      :aria-label="t('chat.activeActivity', { activity: t('chat.activity.thinking') })"
    >
      <UiIcon :name="activityIcons.thinking" />
      <AgentActivityLabel :text="t('chat.activeActivity', { activity: t('chat.activity.thinking') })" />
    </UiBox>
    <UiMarkdown
      v-show="turn.output"
      class="agent-answer"
      :text="turn.output"
      :reveal="reveal?.output"
    />
    <UiBox v-show="settled" class="agent-message-meta">
      <UiInline v-show="tokenUsage" class="agent-token-usage">{{ tokenUsage }}</UiInline>
      <UiTime :datetime="turn.updatedAt" :title="formatTime(turn.updatedAt)">
        {{ formatRelativeTime(turn.updatedAt, now, { maxDays: 3 }) }}
      </UiTime>
      <UiIconButton
        v-show="turn.output"
        class="message-action agent-copy"
        :icon="copied ? 'check-line' : 'file-copy-line'"
        :label="t('chat.copyAnswer')"
        :data-copied="!!copied || undefined"
        @click="copy"
      />
    </UiBox>
  </UiBox>
</template>

<style src="./styles/agent-message.less" lang="less"></style>
