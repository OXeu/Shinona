import { createPinia, setActivePinia } from 'pinia'
import { expect, it } from 'vite-plus/test'

import type { PinAgent } from '../src/features/pin-agents/pinAgentApi'
import { createProjectOption, pinAgentCreateInput, pinAgentDraft } from '../src/features/pin-agents/pinAgentForm'
import { useSessionStore } from '../src/features/sessions/sessionStore'
import en from '../src/shared/i18n/locales/en_US.json'
import zhCN from '../src/shared/i18n/locales/zh_CN.json'
import zhHK from '../src/shared/i18n/locales/zh_HK.json'

it('defaults new agents to dedicated projects and omits a blank project name', () => {
  const draft = { ...pinAgentDraft(), name: ' Report agent ', projectName: '  ' }
  expect(draft.projectId).toBe(createProjectOption)
  const input = pinAgentCreateInput(draft)
  expect(input).toMatchObject({ name: 'Report agent', createProject: true })
  expect(input).not.toHaveProperty('projectId')
  expect(input).not.toHaveProperty('projectName')
  expect(pinAgentCreateInput({ ...draft, projectName: ' Custom project ' })).toHaveProperty('projectName', 'Custom project')
})

it('preserves explicit default and existing projects without sending dedicated project fields', () => {
  for (const projectId of ['', 'existing']) {
    const input = pinAgentCreateInput({ ...pinAgentDraft(), name: 'Agent', projectName: 'Unused', projectId })
    expect(input).toHaveProperty('projectId', projectId)
    expect(input).not.toHaveProperty('createProject')
    expect(input).not.toHaveProperty('projectName')
  }
  const agent = {
    id: 'agent', sessionId: 'session', projectId: null, name: 'Agent', description: '',
    systemPrompt: '', model: '', thinking: '', enabledTools: [], enabledPlugins: [], mcpServers: [],
    cardUrl: '', a2aEndpointUrl: '', active: false, unread: false, turnCount: 0, createdAt: '', updatedAt: '',
  } satisfies PinAgent
  expect(pinAgentDraft(agent).projectId).toBe('')
  expect(pinAgentDraft({ ...agent, projectId: 'existing' }).projectId).toBe('existing')
})

it('upserts projects in case-insensitive name and ID order without changing the current selections', () => {
  setActivePinia(createPinia())
  const sessions = useSessionStore()
  sessions.useAccount('owner')
  sessions.selectProject({ kind: 'project', id: 'b' })
  sessions.selectDraftProject({ kind: 'default' })
  sessions.upsertProject({ id: 'b', name: 'alpha' })
  sessions.upsertProject({ id: 'a', name: 'Zeta' })
  sessions.upsertProject({ id: 'c', name: 'Beta' })
  sessions.upsertProject({ id: 'a', name: 'ALPHA' })
  expect(sessions.projects).toEqual([
    { id: 'a', name: 'ALPHA' }, { id: 'b', name: 'alpha' }, { id: 'c', name: 'Beta' },
  ])
  expect(sessions.selectedProject).toEqual({ kind: 'project', id: 'b' })
  expect(sessions.draftProject).toEqual({ kind: 'default' })
})

it('localizes the dedicated project fields in all three catalogs', () => {
  const keys = [
    'pinAgents.createDedicatedProject', 'pinAgents.projectName', 'pinAgents.projectNamePlaceholder', 'pinAgents.projectNameHelp',
  ] satisfies Array<keyof typeof en>
  const placeholders = (message: string) => message.match(/\{\w+\}/gu)?.sort() ?? []
  for (const key of keys) {
    for (const catalog of [en, zhCN, zhHK]) {
      expect(catalog[key].trim(), key).not.toBe('')
      expect(placeholders(catalog[key]), key).toEqual(placeholders(en[key]))
    }
  }
})
