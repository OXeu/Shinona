import MarkdownIt from 'markdown-it'

import { visualLength } from './markdownReveal'

const MAX_CACHE_ENTRIES = 64
const CODE_LINE_RE = /[^\n]*\n|[^\n]+/gu

// Keep model-provided HTML inert and prevent automatic requests to image URLs.
const markdown = new MarkdownIt({ html: false }).disable('image')
markdown.validateLink = (raw) => {
  try {
    const url = new URL(raw)
    return (url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password
  } catch {
    return false
  }
}

type Token = ReturnType<typeof markdown.parse>[number]

interface CodeBlockLine {
  text: string
  start: number
  end: number
}

export type MarkdownNode =
  | { kind: 'element'; tag: string; attrs: Record<string, string>; children: MarkdownNode[]; start: number; end: number }
  | { kind: 'text'; text: string; start: number; end: number }
  | { kind: 'code_inline'; text: string; start: number; end: number }
  | { kind: 'code_block'; language: string; lines: CodeBlockLine[]; start: number; end: number }
  | { kind: 'break'; tag: 'br' | 'hr'; start: number; end: number }

export interface MarkdownDocument {
  nodes: MarkdownNode[]
  plainText: string
  totalUnits: number
}

interface ParseState {
  offset: number
  plainParts: string[]
}

const documentCache = new Map<string, MarkdownDocument>()

function advanceOffset(state: ParseState, plain: string): [number, number] {
  const start = state.offset
  if (plain) {
    state.plainParts.push(plain)
    state.offset += visualLength(plain)
  }
  return [start, state.offset]
}

function buildCodeBlockNode(token: Token, state: ParseState): MarkdownNode {
  const language = token.info.trim().split(/\s+/, 1)[0] ?? ''
  const rawLines = token.content.match(CODE_LINE_RE) ?? []
  const blockStart = state.offset
  const lines: CodeBlockLine[] = []
  for (const text of rawLines) {
    const [start, end] = advanceOffset(state, text)
    lines.push({ text, start, end })
  }
  return { kind: 'code_block', language, lines, start: blockStart, end: state.offset }
}

function buildLeafNode(token: Token, state: ParseState): MarkdownNode | null {
  if (token.type === 'fence' || token.type === 'code_block') {
    return buildCodeBlockNode(token, state)
  }
  if (token.type === 'code_inline') {
    const [start, end] = advanceOffset(state, token.content)
    return { kind: 'code_inline', text: token.content, start, end }
  }
  if (token.type === 'hr') {
    const [start, end] = advanceOffset(state, '----')
    return { kind: 'break', tag: 'hr', start, end }
  }
  if (token.type === 'hardbreak') {
    const [start, end] = advanceOffset(state, '\n')
    return { kind: 'break', tag: 'br', start, end }
  }
  if (token.type === 'softbreak') {
    const [start, end] = advanceOffset(state, '\n')
    return { kind: 'text', text: '\n', start, end }
  }
  if (token.tag) {
    const [start, end] = advanceOffset(state, token.content)
    const children: MarkdownNode[] = token.content ? [{ kind: 'text', text: token.content, start, end }] : []
    return { kind: 'element', tag: token.tag, attrs: {}, children, start, end }
  }
  if (!token.content) return null
  const [start, end] = advanceOffset(state, token.content)
  return { kind: 'text', text: token.content, start, end }
}

function walkTokens(tokens: Token[], state: ParseState): MarkdownNode[] {
  const root: MarkdownNode[] = []
  const stack: { token: Token; children: MarkdownNode[]; start: number }[] = []
  const target = () => stack.at(-1)?.children ?? root
  for (const token of tokens) {
    if (token.hidden) continue
    if (token.nesting === 1) {
      stack.push({ token, children: [], start: state.offset })
    } else if (token.nesting === -1) {
      const frame = stack.pop()
      if (!frame) continue
      const attrs: Record<string, string> = {}
      for (const [key, value] of frame.token.attrs ?? []) attrs[key] = String(value)
      if (frame.token.type === 'link_open') {
        Object.assign(attrs, { target: '_blank', rel: 'noopener noreferrer' })
      }
      const first = frame.children[0]
      const last = frame.children.at(-1)
      const start = first ? first.start : frame.start
      const end = last ? last.end : state.offset
      target().push({ kind: 'element', tag: frame.token.tag, attrs, children: frame.children, start, end })
    } else if (token.children) {
      for (const child of walkTokens(token.children, state)) target().push(child)
    } else {
      const node = buildLeafNode(token, state)
      if (node) target().push(node)
    }
  }
  return root
}

/** Parse Markdown into a cached AST annotated with plain-text reveal ranges. */
export function parseMarkdownDocument(text: string): MarkdownDocument {
  const cached = documentCache.get(text)
  if (cached) return cached
  const state: ParseState = { offset: 0, plainParts: [] }
  const nodes = walkTokens(markdown.parse(text, {}), state)
  const doc: MarkdownDocument = {
    nodes,
    plainText: state.plainParts.join(''),
    totalUnits: state.offset,
  }
  if (documentCache.size >= MAX_CACHE_ENTRIES) {
    const oldest = documentCache.keys().next().value
    if (oldest !== undefined) documentCache.delete(oldest)
  }
  documentCache.set(text, doc)
  return doc
}
