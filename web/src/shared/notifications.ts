import { useToastNotifications } from '@oxeu/center-common/ui/toast-state.ts'

const durations = { success: 4_000, error: 6_000 } as const

function createNotifications() {
  const state = useToastNotifications()
  const lifetimes = new Map<string, { remaining: number; deadline: number; timer?: ReturnType<typeof setTimeout> }>()
  let paused = false

  function schedule(id: string, lifetime: NonNullable<ReturnType<typeof lifetimes.get>>) {
    clearTimeout(lifetime.timer)
    lifetime.timer = undefined
    if (paused) return
    lifetime.deadline = Date.now() + lifetime.remaining
    lifetime.timer = setTimeout(() => state.dismiss(id), lifetime.remaining)
  }

  function resumeAll() {
    if (!paused) return
    paused = false
    for (const [id, lifetime] of lifetimes) schedule(id, lifetime)
    state.setPaused(false)
  }

  state.$onAction(({ name, args }) => {
    if (name === 'dismiss') {
      const lifetime = lifetimes.get(args[0])
      clearTimeout(lifetime?.timer)
      lifetimes.delete(args[0])
      if (lifetimes.size === 0 && paused) {
        paused = false
        state.setPaused(false)
      }
      return
    }
    if (name !== 'setPaused' || paused === args[0]) return
    paused = args[0]
    for (const [id, lifetime] of lifetimes) {
      if (paused) lifetime.remaining = Math.max(0, lifetime.deadline - Date.now())
      schedule(id, lifetime)
    }
  }, true)

  if (typeof window !== 'undefined') {
    window.addEventListener('blur', resumeAll)
  }

  function show(type: keyof typeof durations, message: string) {
    if (lifetimes.size === 0 && paused) {
      paused = false
      state.setPaused(false)
    }
    const id = state.show(type, message)
    clearTimeout(lifetimes.get(id)?.timer)
    const lifetime = { remaining: durations[type], deadline: 0 }
    lifetimes.set(id, lifetime)
    schedule(id, lifetime)
  }

  return { state, show }
}

// Keep Shinona's transient lifetimes while the shared viewport owns rendering,
// announcements, grouping, focus, and which dialog receives the toast.
let channel: ReturnType<typeof createNotifications> | undefined
function notifications() {
  return channel ??= createNotifications()
}

export function setNotificationLabels(region: string, dismiss: string) {
  notifications().state.labels = { region, dismiss }
}

export const notify = {
  success(message: string) { notifications().show('success', message) },
  error(message: string) { notifications().show('error', message) },
} as const
