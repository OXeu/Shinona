interface EmailTarget {
  from: string
  to: string
  username: string
}

export function decodeEmailTarget(value: string): EmailTarget {
  const raw = value.trim()
  if (!raw.startsWith('{')) {
    const separator = raw.indexOf('|')
    return {
      from: separator < 0 ? '' : raw.slice(0, separator).trim(),
      to: raw.slice(separator + 1).trim(),
      username: '',
    }
  }

  try {
    const parsed: Record<string, unknown> = JSON.parse(raw)
    const field = (key: string) => typeof parsed[key] === 'string' ? parsed[key].trim() : ''
    return { from: field('from'), to: field('to'), username: field('username') }
  } catch {
    return { from: '', to: '', username: '' }
  }
}

export function encodeEmailTarget({ from, to, username }: EmailTarget): string {
  const login = username.trim()
  return JSON.stringify({ from: from.trim(), to: to.trim(), ...(login ? { username: login } : {}) })
}

export function isEmailAddress(value: string): boolean {
  const address = value.trim()
  return address.length <= 254 && /^(?:"(?:[^"\\\r\n]|\\[^\r\n])*"|[^\s@"<>]+)@[^\s@"<>]+$/u.test(address)
}

export function normalizeSmtpEndpoint(value: string): string | undefined {
  const raw = value.trim()
  if (!raw || /[?#@\\\s]/u.test(raw)) return
  const address = raw.includes('://') ? raw : 'smtp://' + raw
  try {
    const url = new URL(address)
    if (!['smtp:', 'smtps:'].includes(url.protocol) || !url.hostname || (url.pathname !== '' && url.pathname !== '/')) return
    if (address.replace(/\/$/u, '').endsWith(':') || url.port === '0') return
    const port = url.port || (url.protocol === 'smtps:' ? '465' : '587')
    return `${url.protocol}//${url.hostname.toLowerCase()}:${port}`
  } catch {
    return undefined
  }
}
