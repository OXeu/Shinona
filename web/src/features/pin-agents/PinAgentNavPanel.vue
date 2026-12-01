<script setup lang="ts">
import { computed, ref } from 'vue'

import { languageTag, t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiSearchField from '../../shared/ui/UiSearchField.vue'
import { UiBox, UiButton, UiInline, UiNav } from '../../shared/ui/elements'
import type { SessionSummary } from '../sessions/sessionModels'
import PinAgentList from './PinAgentList.vue'
import type { PinAgent } from './pinAgentApi'
import type { PinAgentAction } from './presentation'

const props = defineProps<{ selectedId?: string; agents: PinAgent[]; busy: boolean; session?: SessionSummary | null }>()
const emit = defineEmits<{ select: []; create: []; action: [action: PinAgentAction, agent: PinAgent] }>()
const query = ref('')
const matching = computed(() => {
  const language = languageTag()
  const term = query.value.trim().toLocaleLowerCase(language)
  return props.agents.filter(agent => [agent.name, agent.description].some(text => text.toLocaleLowerCase(language).includes(term)))
})
</script>

<template>
  <UiNav class="pin-navigation session-nav" :aria-label="t('pinAgents.title')">
    <UiBox class="session-nav-tools">
      <UiSearchField v-model="query" :label="t('pinAgents.search')" compact />
    </UiBox>
    <UiBox class="session-nav-header">
      <UiButton class="session-nav-new" :disabled="busy" @click="emit('create')">
        <UiIcon name="add-line" />
        <UiInline>{{ t('pinAgents.new') }}</UiInline>
      </UiButton>
    </UiBox>
    <PinAgentList
      v-if="matching.length"
      :agents="matching"
      :selected-id="selectedId"
      :session="session"
      :busy="busy"
      boundary=".pin-navigation"
      @select="emit('select')"
      @action="(action, agent) => emit('action', action, agent)"
    />
    <UiInline v-else-if="!busy" class="pin-help pin-navigation-empty">
      {{ t(query.trim() ? 'pinAgents.noMatches' : 'pinAgents.empty') }}
    </UiInline>
  </UiNav>
</template>
