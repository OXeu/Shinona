<script setup lang="ts">
import { RouterLink } from 'vue-router'

import { t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiMoreMenu from '../../shared/ui/UiMoreMenu.vue'
import UiSpinner from '../../shared/ui/UiSpinner.vue'
import { UiButton, UiInline, UiList, UiListItem } from '../../shared/ui/elements'
import type { SessionSummary } from '../sessions/sessionModels'
import type { PinAgent } from './pinAgentApi'
import type { PinAgentAction } from './presentation'

const props = defineProps<{
  agents: PinAgent[]
  boundary: string
  busy: boolean
  selectedId?: string
  session?: SessionSummary | null
}>()
const emit = defineEmits<{ select: []; action: [action: PinAgentAction, agent: PinAgent] }>()

function active(agent: PinAgent) {
  return agent.active || (props.session?.id === agent.sessionId && props.session.active)
}

function unread(agent: PinAgent) {
  const session = props.session
  return session?.id === agent.sessionId && session.turnCount >= agent.turnCount ? session.unread : agent.unread
}

function choose(close: (restoreFocus: boolean) => void, action: PinAgentAction, agent: PinAgent) {
  close(true)
  emit('action', action, agent)
}
</script>

<template>
  <UiList class="pin-agent-list">
    <UiListItem
      v-for="agent in agents"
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
        <UiIcon v-else name="pushpin-line" />
        <UiInline class="pin-navigation-name">{{ agent.name }}</UiInline>
        <UiInline
          v-if="agent.enabledPlugins?.length"
          class="pin-plugin-count"
          :title="t('pinAgents.pluginCount', { count: agent.enabledPlugins.length })"
          :aria-label="t('pinAgents.pluginCount', { count: agent.enabledPlugins.length })"
        ><UiIcon name="plug-line" /> {{ agent.enabledPlugins.length }}</UiInline>
        <UiInline
          v-if="!active(agent) && unread(agent)"
          class="pin-unread"
          :title="t('sessions.unread')"
          :aria-label="t('sessions.unread')"
        />
      </RouterLink>
      <UiMoreMenu
        :label="t('pinAgents.actionsFor', { name: agent.name })"
        :boundary="boundary"
        :disabled="busy"
      >
        <template #default="{ close }">
          <UiButton class="menu-item" @click="choose(close, 'config', agent)">
            <UiIcon name="settings-3-line" /> {{ t('pinAgents.config') }}
          </UiButton>
          <UiButton class="menu-item" @click="choose(close, 'a2a', agent)">
            <UiIcon name="links-line" /> {{ t('pinAgents.a2a.title') }}
          </UiButton>
          <UiButton class="menu-item" @click="choose(close, 'webhooks', agent)">
            <UiIcon name="webhook-line" /> {{ t('pinAgents.webhooks.title') }}
          </UiButton>
          <UiButton class="menu-item" @click="choose(close, 'chatops', agent)">
            <UiIcon name="chat-1-line" /> {{ t('pinAgents.chatops.title') }}
          </UiButton>
          <UiButton class="menu-item" @click="choose(close, 'schedules', agent)">
            <UiIcon name="time-line" /> {{ t('schedules.title') }}
          </UiButton>
          <UiButton class="menu-item danger" :disabled="busy || active(agent)" @click="choose(close, 'delete', agent)">
            <UiIcon name="delete-bin-line" /> {{ t('pinAgents.delete') }}
          </UiButton>
        </template>
      </UiMoreMenu>
    </UiListItem>
  </UiList>
</template>
