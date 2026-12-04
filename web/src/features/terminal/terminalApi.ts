import { requestJSON } from '../../shared/http'

export interface TerminalTab {
  id: string
  number: number
}

export type TerminalState = 'starting' | 'running' | 'exited' | 'failed'

export interface TerminalPollResponse {
  state: TerminalState
  offset: number
  data?: string
  more?: boolean
  truncated?: boolean
}

const path = '/api/terminal/v1'

export const terminalApi = {
  list: (session: string, signal: AbortSignal) =>
    requestJSON<TerminalTab[]>(path + '?' + new URLSearchParams({ session }), undefined, signal),
  create: (session: string, signal: AbortSignal, size?: { cols: number; rows: number }) =>
    requestJSON<TerminalTab>(path + '/create', { session, ...size }, signal),
  close: (session: string, terminal: string, signal: AbortSignal) =>
    requestJSON<void>(path + '/close', { session, terminal }, signal),
  poll: (session: string, terminal: string, offset: number, signal: AbortSignal) => {
    const query = new URLSearchParams({ session, terminal, offset: String(offset) })
    return requestJSON<TerminalPollResponse>(path + '/poll?' + query, undefined, signal, 'GET', 'no-store')
  },
  input: (session: string, terminal: string, data: string, offset: number, signal: AbortSignal) =>
    requestJSON<TerminalPollResponse>(path + '/input', { session, terminal, data, offset }, signal),
  resize: (session: string, terminal: string, cols: number, rows: number, signal: AbortSignal) =>
    requestJSON<void>(path + '/resize', { session, terminal, cols, rows }, signal),
} as const
