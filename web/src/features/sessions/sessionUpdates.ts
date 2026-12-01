import { HttpError } from '../../shared/http'
import { RetryBackoff } from '../../shared/retryBackoff'
import { sessionApi } from './sessionApi'
import type { AgentSession, Policy } from './sessionModels'

const pollInterval = 2_500
const nonRetryableStatuses = new Set([400, 403, 413, 415])

interface SessionUpdateCallbacks {
  sync(entry: AgentSession, policy: Policy | null): void
  missing(): Promise<void>
  unauthorized(): void
  failed(retrying: boolean): void
}

export class SessionUpdates {
  private readonly controller = new AbortController()
  private revision = 0
  private timer?: ReturnType<typeof setTimeout>
  private fetching?: AbortController
  private snapshot?: AgentSession
  private runningRevision = ''
  private syncTag = ''
  private stopped = false
  private paused = false
  private retrying = false
  private readonly retry = new RetryBackoff()

  constructor(readonly id: string, private readonly callbacks: SessionUpdateCallbacks) {}

  get signal() {
    return this.controller.signal
  }

  invalidate() {
    this.revision++
    this.runningRevision = ''
    this.syncTag = ''
    this.stopped = false
  }

  close() {
    this.cancelRefresh()
    this.controller.abort()
  }

  private cancelRefresh() {
    clearTimeout(this.timer)
    this.timer = undefined
    this.fetching?.abort()
    this.fetching = undefined
  }

  private signInRequired() {
    this.close()
    this.callbacks.unauthorized()
  }

  wake() {
    if (this.signal.aborted) return
    if (document.hidden) {
      this.cancelRefresh()
      return
    }
    if (this.stopped) return
    if (this.timer !== undefined && !this.retrying && !this.paused) return
    this.paused = false
    this.retrying = false
    this.retry.reset()
    void this.refresh()
  }

  retryNow() {
    if (this.signal.aborted) return
    this.invalidate()
    this.paused = false
    this.retrying = false
    this.retry.reset()
    void this.refresh()
  }

  schedule() {
    if (this.signal.aborted) return
    this.stopped = false
    this.paused = false
    this.retrying = false
    this.scheduleAfter(pollInterval)
  }

  private scheduleAfter(delay: number) {
    clearTimeout(this.timer)
    this.timer = undefined
    if (this.stopped || this.paused || document.hidden || this.signal.aborted) return
    this.timer = setTimeout(() => {
      this.timer = undefined
      void this.refresh()
    }, delay)
  }

  private follow(stopCode: 'none' | 'idle') {
    this.stopped = stopCode === 'idle'
    if (!this.stopped) this.scheduleAfter(pollInterval)
  }

  async refresh() {
    if (this.fetching || document.hidden || this.signal.aborted) return
    this.stopped = false
    this.paused = false
    clearTimeout(this.timer)
    this.timer = undefined
    const request = this.fetching = new AbortController()
    const { signal } = request
    const revision = this.revision
    try {
      const result = this.snapshot
        ? await sessionApi.sync(this.id, this.snapshot, this.runningRevision, signal, this.syncTag)
        : await sessionApi.detail(this.id, signal)
      if (signal.aborted || document.hidden) return
      this.retrying = false
      this.retry.reset()
      if (revision !== this.revision) {
        this.scheduleAfter(0)
        return
      }
      if (result.unchanged) {
        this.follow(result.stopCode)
        return
      }
      if (result.stopCode === 'not-found' || !result.session) {
        this.stopped = true
        this.snapshot = undefined
        this.runningRevision = ''
        this.syncTag = ''
        await this.callbacks.missing()
        return
      }
      this.snapshot = result.session
      this.runningRevision = result.runningRevision
      this.syncTag = result.syncTag
      this.callbacks.sync({ ...result.session, turns: [...result.session.turns] }, result.sandboxSettings.selected)
      this.follow(result.stopCode)
    } catch (error) {
      if (signal.aborted || document.hidden) return
      if (error instanceof HttpError && error.status === 401) {
        this.signInRequired()
        return
      }
      if (error instanceof HttpError && nonRetryableStatuses.has(error.status)) {
        this.paused = true
        this.stopped = true
        this.retrying = false
        this.callbacks.failed(false)
        return
      }
      const delay = this.retry.next()
      this.retrying = delay !== undefined
      this.paused = delay === undefined
      this.callbacks.failed(delay !== undefined)
      if (delay !== undefined) this.scheduleAfter(delay)
    } finally {
      if (this.fetching === request) this.fetching = undefined
    }
  }
}
