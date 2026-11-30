import { requestEventStream, requestJSON } from '../../shared/http'

export interface TerminalTab {
  id: string
  number: number
}

const path = '/api/terminal/v1'

export const terminalApi = {
  list: (session: string, signal: AbortSignal) =>
    requestJSON<TerminalTab[]>(path + '?' + new URLSearchParams({ session }), undefined, signal),
  create: (session: string, signal: AbortSignal) =>
    requestJSON<TerminalTab>(path + '/create', { session }, signal),
  close: (session: string, terminal: string, signal: AbortSignal) =>
    requestJSON<void>(path + '/close', { session, terminal }, signal),
  stream: (session: string, terminal: string, signal: AbortSignal) =>
    requestEventStream(path + '/stream?' + new URLSearchParams({ session, terminal }), signal),
  input: (session: string, terminal: string, data: string, signal: AbortSignal) =>
    requestJSON<void>(path + '/input', { session, terminal, data }, signal),
  resize: (session: string, terminal: string, cols: number, rows: number, signal: AbortSignal) =>
    requestJSON<void>(path + '/resize', { session, terminal, cols, rows }, signal),
}
