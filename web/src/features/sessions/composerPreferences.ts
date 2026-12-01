import { readonly, ref } from 'vue'
import { storage } from '../../shared/storage'

import type { ComposerDefaults, ComposerOptions } from './sessionModels'

export function resolveComposerDefaults(catalog: ComposerOptions): ComposerDefaults {
  const saved = catalog.defaults
  return {
    model: saved?.model && (catalog.modelsLoading || catalog.models.some(({ id }) => id === saved.model))
      ? saved.model : catalog.defaultModel,
    permission: saved?.permission ?? 'WORKSPACE',
    thinking: saved?.thinking ?? 'off',
  }
}

export interface ComposerSelection {
  model?: string | null
  permission?: string | null
  thinking?: string | null
  mcpServers?: string[]
  arrowJs?: boolean
}

function sessionKey(owner: string, session: string) {
  return `shinona.composer.${owner}.${session}`
}

export function readComposerSelection(owner: string, session: string): ComposerSelection {
  try {
    const saved: unknown = JSON.parse(storage.get(sessionKey(owner, session)) ?? 'null')
    if (!saved || typeof saved !== 'object') return {}
    const result: ComposerSelection = {}
    for (const key of ['model', 'permission', 'thinking'] as const) {
      if (!(key in saved)) continue
      const value = (saved as Record<string, unknown>)[key]
      if (typeof value === 'string' || value === null) result[key] = value
    }
    if ('mcpServers' in saved && Array.isArray(saved.mcpServers)) {
      result.mcpServers = saved.mcpServers.filter((name): name is string => typeof name === 'string')
    }
    if ('arrowJs' in saved && typeof saved.arrowJs === 'boolean') result.arrowJs = saved.arrowJs
    return result
  } catch {
    return {}
  }
}

export function writeComposerSelection(owner: string, session: string, selection?: ComposerSelection) {
  const key = sessionKey(owner, session)
  if (selection) storage.set(key, JSON.stringify(selection))
  else storage.remove(key)
}

export type RunningAction = 'queue' | 'steer'
const key = 'shinona.runningAction'

function readPreference(): RunningAction {
  return storage.get(key) === 'steer' ? 'steer' : 'queue'
}

const selected = ref<RunningAction>(readPreference())
export const runningAction = readonly(selected)

export function setRunningAction(value: string) {
  if (value !== 'queue' && value !== 'steer') return
  selected.value = value
  storage.set(key, value)
}
