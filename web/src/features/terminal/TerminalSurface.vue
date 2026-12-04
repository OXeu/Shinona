<script setup lang="ts">
import { FitAddon } from '@xterm/addon-fit'
import { Terminal } from '@xterm/xterm'
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import '@xterm/xterm/css/xterm.css'

import { usePageWake } from '../../shared/usePageWake'
import { decodeBase64, encodeBase64 } from '../../shared/base64'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { UiBox } from '../../shared/ui/elements'
import { useColorScheme } from '../../shared/ui/useColorScheme'
import { terminalApi } from './terminalApi'
import { terminalThemes } from './terminalTheme'
import { createTerminalInputQueue, createTerminalPoller } from './terminalStream'

const props = defineProps<{ sessionId: string; terminalId: string; active: boolean }>()
const emit = defineEmits<{ settled: []; disconnected: []; unauthorized: [] }>()
const surface = shallowRef<HTMLElement | null>(null)
const reconnectable = ref(false)
const pageVisible = ref(document.visibilityState !== 'hidden')
const active = computed(() => props.active && pageVisible.value)
const scheme = useColorScheme()
const fit = new FitAddon()
const encoder = new TextEncoder()
const terminalHistoryBytes = 256 * 1024
let terminal: Terminal | undefined
let poller: ReturnType<typeof createTerminalPoller> | undefined
let previouslyConnected = false
let resettingScreen = false
let resizeController: AbortController | undefined
let observer: ResizeObserver | undefined
let frame = 0
let ready = false

const inputQueue = createTerminalInputQueue({
  send: async (bytes, signal) => {
    const connection = poller
    if (!connection) return
    const offset = connection.beforeInput()
    try {
      const response = await terminalApi.input(props.sessionId, props.terminalId, encodeBase64(bytes), offset, signal)
      if (!signal.aborted) connection.applyInputResponse(response)
    } finally {
      connection.resumeAfterInput()
    }
  },
  onOverflow: () => notify.error(t('terminal.inputTooLarge')),
  onError: handleActionError,
})

function updateVisibility() {
  pageVisible.value = document.visibilityState !== 'hidden'
}

watch(scheme, value => {
  if (terminal) terminal.options.theme = terminalThemes[value]
})

watch(active, value => {
  if (!resettingScreen) poller?.setActive(value)
})

function setSurface(element: HTMLElement | null) {
  surface.value = element
}

function handleActionError(error: unknown) {
  if (error instanceof HttpError) {
    if (error.status === 401) {
      finalizeConnection('unauthorized')
      return
    }
    if (error.status === 404) {
      finalizeConnection('settled')
      return
    }
  }
  notify.error(t('terminal.unavailable'))
}

function stopConnection() {
  poller?.stop()
  poller = undefined
  resettingScreen = false
  ready = false
  resizeController?.abort()
  resizeController = undefined
}

function finalizeConnection(outcome: 'settled' | 'disconnected' | 'unauthorized') {
  if (!poller) return
  stopConnection()
  inputQueue.reset()
  if (outcome === 'unauthorized') {
    emit('unauthorized')
  } else if (outcome === 'settled') {
    emit('settled')
  } else {
    reconnectable.value = true
    emit('disconnected')
  }
}

function sendSize() {
  if (!ready || !poller || !terminal) return
  resizeController?.abort()
  const controller = new AbortController()
  resizeController = controller
  const { cols, rows } = terminal
  void terminalApi.resize(props.sessionId, props.terminalId, cols, rows, controller.signal).catch(error => {
    if (controller.signal.aborted) return
    handleActionError(error)
  })
}

function fitTerminal() {
  const dimensions = fit.proposeDimensions()
  if (!terminal || !dimensions || !surface.value?.clientWidth || !surface.value.clientHeight) return
  const cols = Math.min(500, Math.max(2, dimensions.cols))
  const rows = Math.min(300, Math.max(2, dimensions.rows))
  if (terminal.cols === cols && terminal.rows === rows) return
  terminal.resize(cols, rows)
  sendSize()
}

function sendInput(bytes: Uint8Array<ArrayBuffer>) {
  if (!ready || !poller) return
  inputQueue.push(bytes)
}

function connect() {
  const screen = terminal
  if (!screen || poller) return
  fitTerminal()
  reconnectable.value = false
  let replayWrites = 0
  let caughtUp = false

  const finishReplay = () => {
    if (poller !== connection || ready || !caughtUp || replayWrites > 0) return
    ready = true
    sendSize()
  }

  const finishReplayWrite = () => {
    replayWrites--
    finishReplay()
  }

  const connection = createTerminalPoller({
    poll: (offset, signal) => terminalApi.poll(props.sessionId, props.terminalId, offset, signal),
    onResponse: ({ state, offset, more, truncated, data }) => {
      if (state === 'exited' || state === 'failed') ready = false
      if (data) {
        const bytes = decodeBase64(data)
        if (caughtUp) {
          screen.write(bytes)
        } else {
          // Replayed control queries can generate input while xterm parses the output.
          replayWrites++
          screen.write(bytes, finishReplayWrite)
        }
      }
      // Bound the replay so a user can interrupt a shell that is still flooding output.
      caughtUp = state === 'running' && (caughtUp || !more || truncated || offset >= terminalHistoryBytes)
      finishReplay()
    },
    onUnauthorized: () => finalizeConnection('unauthorized'),
    onSettled: state => {
      if (state === 'failed') notify.error(t('terminal.unavailable'))
      finalizeConnection('settled')
    },
    onDisconnected: () => finalizeConnection('disconnected'),
  })

  poller = connection
  if (!previouslyConnected) {
    previouslyConnected = true
    connection.setActive(active.value)
    return
  }
  // Let xterm finish queued writes before resetting the screen for replay from offset zero.
  resettingScreen = true
  screen.write('', () => {
    if (poller !== connection || terminal !== screen) return
    screen.reset()
    resettingScreen = false
    connection.setActive(active.value)
  })
}

defineExpose({ terminalId: props.terminalId, connect, reconnectable })

usePageWake({ visibility: updateVisibility })
onMounted(() => {
  updateVisibility()
  const element = surface.value
  if (!element) return
  terminal = new Terminal({
    cursorBlink: true,
    fontSize: 13,
    fontFamily: 'ui-monospace, SFMono-Regular, Consolas, monospace',
    theme: terminalThemes[scheme.value],
  })
  terminal.loadAddon(fit)
  terminal.open(element)
  terminal.onData(data => sendInput(encoder.encode(data)))
  terminal.onBinary(data => sendInput(Uint8Array.from(data, char => char.charCodeAt(0))))
  observer = new ResizeObserver(() => {
    cancelAnimationFrame(frame)
    frame = requestAnimationFrame(fitTerminal)
  })
  observer.observe(element)
  connect()
})

onUnmounted(() => {
  observer?.disconnect()
  cancelAnimationFrame(frame)
  stopConnection()
  inputQueue.dispose()
  terminal?.dispose()
  terminal = undefined
})
</script>

<template>
  <UiBox :element-ref="setSurface" class="terminal-surface" />
</template>

<style lang="less" scoped>
.terminal-surface {
  flex: 1 1 0;
  min-height: 0;
  overflow: hidden;
  background: var(--terminal-background);
}

.terminal-surface :deep(.xterm) {
  height: 100%;
  padding: 8px 10px;
}

.terminal-surface :deep(.xterm-scrollable-element),
.terminal-surface :deep(.xterm-viewport),
.terminal-surface :deep(.xterm-screen) {
  background-color: var(--terminal-background);
}
</style>
