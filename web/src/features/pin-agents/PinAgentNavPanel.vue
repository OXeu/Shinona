<script setup lang="ts">
import { computed, ref } from 'vue'
import { RouterLink } from 'vue-router'

import { languageTag, t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSearchField from '../../shared/ui/UiSearchField.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiBox, UiButton, UiInline, UiList, UiListItem, UiNav } from '../../shared/ui/elements'
import type { SessionSummary } from '../sessions/sessionApi'
import type { PinAgent } from './pinAgentApi'

const props = defineProps<{ selectedId?: string; agents: PinAgent[]; busy: boolean; session?: SessionSummary | null }>()
const emit = defineEmits<{ select: []; create: []; remove: [agent: PinAgent] }>()
const query = ref('')
const matching = computed(() => {
  const language = languageTag()
  const term = query.value.trim().toLocaleLowerCase(language)
  return props.agents.filter(agent => [agent.name, agent.description].some(text => text.toLocaleLowerCase(language).includes(term)))
})

function active(agent: PinAgent) {
  return agent.active || (props.session?.id === agent.sessionId && props.session.active)
}

function unread(agent: PinAgent) {
  const session = props.session
  return session?.id === agent.sessionId && session.turnCount >= agent.turnCount ? session.unread : agent.unread
}
</script>

<template>
  <UiNav class="pin-navigation" :aria-label="t('pinAgents.title')">
    <UiBox class="pin-navigation-controls">
      <UiButton class="pin-new" :disabled="busy" @click="emit('create')">
        <UiIcon name="add-line" /> {{ t('pinAgents.new') }}
      </UiButton>
      <UiSearchField v-model="query" :label="t('pinAgents.search')" compact />
    </UiBox>
    <UiList v-if="matching.length" class="pin-navigation-list">
      <UiListItem
        v-for="agent in matching"
        :key="agent.id"
        class="pin-navigation-item"
        :data-selected="agent.id === selectedId"
      >
        <RouterLink
          class="pin-navigation-link"
          :to="{ name: 'pin-agent', params: { id: agent.id } }"
          @click="emit('select')"
        >
          <UiInline
            v-if="active(agent)"
            class="pin-activity"
            :title="t('sessions.active')"
            :aria-label="t('sessions.active')"
          ><UiSpinner /></UiInline>
          <UiInline
            v-else-if="unread(agent)"
            class="pin-unread"
            :title="t('sessions.unread')"
            :aria-label="t('sessions.unread')"
          />
          <UiInline class="pin-navigation-name">{{ agent.name }}</UiInline>
          <UiInline
            v-if="agent.enabledPlugins?.length"
            class="pin-plugin-count"
            :title="t('pinAgents.pluginCount', { count: agent.enabledPlugins.length })"
            :aria-label="t('pinAgents.pluginCount', { count: agent.enabledPlugins.length })"
          ><UiIcon name="plug-line" /> {{ agent.enabledPlugins.length }}</UiInline>
        </RouterLink>
        <UiIconButton
          class="pin-navigation-delete"
          icon="delete-bin-line"
          :label="t('pinAgents.deleteNamed', { name: agent.name })"
          :disabled="busy || active(agent)"
          @click="emit('remove', agent)"
        />
      </UiListItem>
    </UiList>
    <UiInline v-else-if="!busy" class="pin-help pin-navigation-empty">
      {{ t(query.trim() ? 'pinAgents.noMatches' : 'pinAgents.empty') }}
    </UiInline>
  </UiNav>
</template>
