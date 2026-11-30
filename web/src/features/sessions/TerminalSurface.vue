<script setup lang="ts">
import { FitAddon } from '@xterm/addon-fit'
import { Terminal } from '@xterm/xterm'
import { onMounted, onUnmounted, ref, shallowRef } from 'vue'
import '@xterm/xterm/css/xterm.css'

import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { UiBox } from '../../shared/ui/elements'
import { terminalApi } from './terminalApi'
import {
  createTerminalInputQueue,
  decodeBase64,
  encodeBase64,
  readTerminalEvents,
  type TerminalEvent,
  type TerminalInputQueue,
} from './terminalStream'

const props = defineProps<{ sessionId: string; terminalId: string }>()
const emit = defineEmits<{ settled: []; disconnected: []; unauthorized: [] }>()
const surface = shallowRef<HTMLElement | null>(null)
const reconnectable = ref(false)
const fit = new FitAddon()
const encoder = new TextEncoder()
let terminal: Terminal | undefined
let streamController: AbortController | undefined
let resizeController: AbortController | undefined
let observer: ResizeObserver | undefined
let frame = 0
let ready = false

const inputQueue: TerminalInputQueue = createTerminalInputQueue({
  send: (bytes, signal) =>
    terminalApi.input(props.sessionId, props.terminalId, encodeBase64(bytes), signal),
  onOverflow: () => notify.error(t('terminal.inputTooLarge')),
  onError: error => handleActionError(error),
})

function setSurface(element: HTMLElement | null) {
  surface.value = element
}

function handleActionError(error: unknown) {
  if (error instanceof HttpError) {
    if (error.status === 401) {
      finalizeStream(streamController, 'unauthorized')
      return
    }
    if (error.status === 404) {
      finalizeStream(streamController, 'settled')
      return
    }
  }
  notify.error(t('terminal.unavailable'))
}

function parseTerminalState(data: string): string | undefined {
  try {
    const parsed = JSON.parse(data) as { state?: unknown } | null
    return typeof parsed?.state === 'string' ? parsed.state : undefined
  } catch {
    return undefined
  }
}

function streamErrorOutcome(error: unknown): 'unauthorized' | 'settled' | 'disconnected' {
  if (error instanceof HttpError) {
    if (error.status === 401) return 'unauthorized'
    if (error.status === 404) return 'settled'
  }
  return 'disconnected'
}

function finalizeStream(
  controller: AbortController | undefined,
  outcome: 'settled' | 'disconnected' | 'unauthorized',
) {
  if (!controller || streamController !== controller) return
  streamController = undefined
  ready = false
  resizeController?.abort()
  resizeController = undefined
  inputQueue.reset()
  controller.abort()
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
  if (!ready || !streamController || !terminal) return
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
  if (!ready || !streamController) return
  inputQueue.push(bytes)
}

function writeTerminalOutput(
  bytes: Uint8Array<ArrayBuffer>,
  running: boolean,
  onStartReplay: () => void,
  onFinishReplay: () => void,
) {
  if (!terminal) return
  if (running) {
    terminal.write(bytes)
    return
  }
  onStartReplay()
  terminal.write(bytes, onFinishReplay)
}

async function runStream(controller: AbortController) {
  let replayWrites = 0
  let running = false
  let outcome: 'settled' | 'unauthorized' | 'error' | undefined
  const finishReplay = () => {
    if (streamController !== controller || ready || !running || replayWrites > 0) return
    ready = true
    sendSize()
  }
  const handleEvent = (event: TerminalEvent) => {
    if (streamController !== controller || !terminal || outcome) return
    if (event.event === 'output') {
      writeTerminalOutput(decodeBase64(event.data), running, () => replayWrites++, () => {
        replayWrites--
        finishReplay()
      })
      return
    }
    if (event.event === 'state') {
      const state = parseTerminalState(event.data)
      if (state === 'running') {
        // Previous screen output can contain control queries. Enable replies
        // only after xterm has replayed that output.
        running = true
        finishReplay()
      } else if (state === 'failed' || state === 'exited') {
        outcome = 'settled'
        running = false
        ready = false
        if (state === 'failed') notify.error(t('terminal.unavailable'))
        controller.abort()
      }
      return
    }
    if (event.event === 'unauthorized') {
      outcome = 'unauthorized'
      controller.abort()
    } else if (event.event === 'error') {
      outcome = 'error'
      controller.abort()
    }
  }
  try {
    const response = await terminalApi.stream(props.sessionId, props.terminalId, controller.signal)
    if (streamController !== controller) return
    if (!response.body) throw new Error('Terminal stream unavailable.')
    terminal?.reset()
    await readTerminalEvents(response.body, handleEvent)
    if (streamController !== controller) return
    finalizeStream(controller, outcome === 'error' ? 'disconnected' : (outcome ?? 'disconnected'))
  } catch (error) {
    if (streamController !== controller) return
    if (outcome === 'settled' || outcome === 'unauthorized') {
      finalizeStream(controller, outcome)
    } else if (outcome === 'error') {
      finalizeStream(controller, 'disconnected')
    } else if (!controller.signal.aborted) {
      finalizeStream(controller, streamErrorOutcome(error))
    }
  }
}

function connect() {
  if (!terminal || streamController) return
  fitTerminal()
  reconnectable.value = false
  ready = false
  inputQueue.reset()
  const controller = new AbortController()
  streamController = controller
  void runStream(controller)
}

defineExpose({ terminalId: props.terminalId, connect, reconnectable })

onMounted(() => {
  const element = surface.value
  if (!element) return
  const styles = getComputedStyle(element)
  const background = styles.getPropertyValue('--terminal-background').trim()
  const foreground = styles.getPropertyValue('--terminal-foreground').trim()
  terminal = new Terminal({
    cursorBlink: true,
    fontSize: 13,
    fontFamily: 'ui-monospace, SFMono-Regular, Consolas, monospace',
    theme: { background, foreground, cursor: foreground },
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
  const controller = streamController
  streamController = undefined
  controller?.abort()
  resizeController?.abort()
  resizeController = undefined
  inputQueue.dispose()
  terminal?.dispose()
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
  padding: 6px 10px;
  background: var(--terminal-background);
}
.terminal-surface :deep(.xterm) { height: 100%; }
</style>
