import { onMounted, onUnmounted, shallowRef, watch } from 'vue'
import type { Ref } from 'vue'

import { useMediaQuery } from '../../shared/ui/useMediaQuery'
import type { AgentSession } from './sessionApi'
import { TranscriptPacer } from './transcriptPacer'
import type { TurnRevealState } from './transcriptPacer'

const FRAME_INTERVAL_MS = 12

function monotonicNow(): number {
  return typeof performance !== 'undefined' && typeof performance.now === 'function' ? performance.now() : Date.now()
}

function tabHidden(): boolean {
  return typeof document !== 'undefined' && document.hidden
}

export function usePacedTranscript(source: Readonly<Ref<AgentSession | null>>) {
  const reducedMotion = useMediaQuery('(prefers-reduced-motion: reduce)')
  const pacer = new TranscriptPacer()
  const displayedSession = shallowRef<AgentSession | null>(source.value)
  const turnReveals = shallowRef<ReadonlyMap<string, TurnRevealState>>(new Map())
  let frameId: number | undefined
  let lastDraw = 0

  function stopFrame(): void {
    if (frameId !== undefined && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(frameId)
    }
    frameId = undefined
  }

  function publish(): void {
    const projected = pacer.project(source.value)
    displayedSession.value = projected.session
    turnReveals.value = projected.reveals
  }

  function tick(frameNow: number): void {
    frameId = undefined
    if (tabHidden()) {
      pacer.snapAll()
      publish()
      return
    }
    if (frameNow - lastDraw >= FRAME_INTERVAL_MS) {
      lastDraw = frameNow
      const pending = pacer.advance(frameNow)
      publish()
      if (!pending) return
    }
    scheduleFrame()
  }

  function scheduleFrame(): void {
    if (frameId !== undefined || typeof requestAnimationFrame !== 'function') return
    frameId = requestAnimationFrame(tick)
  }

  function handleVisibilityChange(): void {
    if (!tabHidden()) return
    stopFrame()
    pacer.snapAll()
    publish()
  }

  watch([source, reducedMotion], ([entry, reduce]) => {
    const now = monotonicNow()
    const instant = reduce || tabHidden() || typeof requestAnimationFrame !== 'function'
    const pending = pacer.sync(entry, now, instant)
    lastDraw = now
    publish()
    if (pending) scheduleFrame()
    else stopFrame()
  }, { immediate: true })

  onMounted(() => {
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', handleVisibilityChange)
    }
  })

  onUnmounted(() => {
    stopFrame()
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', handleVisibilityChange)
    }
  })

  return { displayedSession, turnReveals }
}
