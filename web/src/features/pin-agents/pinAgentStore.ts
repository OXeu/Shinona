import { defineStore } from 'pinia'
import { ref } from 'vue'

import { pinAgentApi } from './pinAgentApi'
import type { PinAgent, PinAgentDraft, PinAgentPatch } from './pinAgentApi'

export const usePinAgentStore = defineStore('pinAgents', () => {
  const pinAgents = ref<PinAgent[]>([])
  const loading = ref(false)
  let ownerId: string | undefined
  let account = new AbortController()
  let listing: Promise<void> | undefined
  let revision = 0

  function useAccount(owner: string | undefined) {
    if (ownerId === owner) return
    ownerId = owner
    account.abort()
    account = new AbortController()
    listing = undefined
    pinAgents.value = []
    loading.value = false
  }

  function load() {
    if (!ownerId) return Promise.resolve()
    if (listing) return listing

    const signal = account.signal
    const version = revision
    loading.value = true
    listing = pinAgentApi.list(signal).then(({ pinAgents: entries }) => {
      if (!signal.aborted && version === revision) pinAgents.value = entries ?? []
    }).finally(() => {
      if (signal.aborted) return
      loading.value = false
      listing = undefined
    })
    return listing
  }

  function upsert(pinAgent: PinAgent, signal: AbortSignal) {
    if (signal.aborted) return
    revision++
    const index = pinAgents.value.findIndex(({ id }) => id === pinAgent.id)
    if (index < 0) pinAgents.value.unshift(pinAgent)
    else pinAgents.value[index] = pinAgent
  }

  async function loadAgent(id: string, signal: AbortSignal) {
    const scope = AbortSignal.any([account.signal, signal])
    const version = revision
    const { pinAgent } = await pinAgentApi.get(id, scope)
    if (version === revision) upsert(pinAgent, scope)
  }

  async function create(draft: PinAgentDraft) {
    const { signal } = account
    const result = await pinAgentApi.create(draft, signal)
    signal.throwIfAborted()
    upsert(result.pinAgent, signal)
    return result
  }

  async function update(id: string, patch: PinAgentPatch) {
    const { signal } = account
    const { pinAgent } = await pinAgentApi.update(id, patch, signal)
    signal.throwIfAborted()
    upsert(pinAgent, signal)
  }

  async function remove(id: string) {
    const { signal } = account
    await pinAgentApi.remove(id, signal)
    signal.throwIfAborted()
    revision++
    pinAgents.value = pinAgents.value.filter((entry) => entry.id !== id)
  }

  async function rotateA2AToken(id: string) {
    const { signal } = account
    const result = await pinAgentApi.rotateA2AToken(id, signal)
    signal.throwIfAborted()
    const entry = pinAgents.value.find((item) => item.id === id)
    if (entry) upsert({ ...entry, cardUrl: result.cardUrl, a2aEndpointUrl: result.endpointUrl }, signal)
    return result
  }

  return { pinAgents, loading, useAccount, load, loadAgent, create, update, remove, rotateA2AToken }
})
