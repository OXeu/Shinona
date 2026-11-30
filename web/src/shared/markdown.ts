import MarkdownIt from 'markdown-it'

const MAX_CACHE_ENTRIES = 64
const MAX_SEGMENT_UNITS = 16
const TRAILING_ATTACH_RE = /^[\s.,!?;:)\]}'"，。！？；：、）】》」』]+$/u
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

export interface RevealWave {
  from: number
  to: number
  edge: number
  fadeSpan: number
}

export interface TextRevealState {
  settled: number
  waves: readonly RevealWave[]
}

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
const wordSegmenter = typeof Intl !== 'undefined' ? new Intl.Segmenter(undefined, { granularity: 'word' }) : null
const graphemeSegmenter = typeof Intl !== 'undefined' ? new Intl.Segmenter(undefined, { granularity: 'grapheme' }) : null

function charVisualWeight(cp: number): number {
  return cp >= 0x10000 || cp >= 0x2e80 || (cp >= 0x1100 && cp <= 0x11ff) ? 2 : 1
}

/** Return the visual width in reveal units without splitting UTF-16 surrogate pairs. */
export function visualLength(text: string): number {
  let units = 0
  for (let i = 0; i < text.length; ) {
    const cp = text.codePointAt(i) ?? 0
    units += charVisualWeight(cp)
    i += cp > 0xffff ? 2 : 1
  }
  return units
}

/** Return the shared leading plain-text prefix length in reveal units. */
export function commonPrefixUnits(a: MarkdownDocument, b: MarkdownDocument): number {
  const sa = a.plainText
  const sb = b.plainText
  let units = 0
  let i = 0
  while (i < sa.length && i < sb.length) {
    const cpa = sa.codePointAt(i) ?? 0
    const cpb = sb.codePointAt(i) ?? 0
    if (cpa !== cpb) break
    units += charVisualWeight(cpa)
    i += cpa > 0xffff ? 2 : 1
  }
  return units
}

/** Split text cleanly on a code-point boundary at target visual units. */
export function splitAtVisualOffset(text: string, targetUnits: number): [string, string] {
  if (targetUnits <= 0) return ['', text]
  let units = 0
  let i = 0
  while (i < text.length) {
    const cp = text.codePointAt(i) ?? 0
    const nextUnits = units + charVisualWeight(cp)
    if (nextUnits > targetUnits) break
    units = nextUnits
    i += cp > 0xffff ? 2 : 1
  }
  return [text.slice(0, i), text.slice(i)]
}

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

function splitLongSegment(segment: string): string[] {
  const units = graphemeSegmenter
    ? Array.from(graphemeSegmenter.segment(segment), ({ segment: g }) => g)
    : Array.from(segment)
  const out: string[] = []
  let current = ''
  let currentWeight = 0
  for (const item of units) {
    const itemWeight = visualLength(item)
    if (current && currentWeight + itemWeight > MAX_SEGMENT_UNITS) {
      out.push(current)
      current = item
      currentWeight = itemWeight
    } else {
      current += item
      currentWeight += itemWeight
    }
  }
  if (current) out.push(current)
  return out
}

/** Segment text into whole words/CJK runs with trailing punctuation/whitespace attached. */
export function segmentRevealText(text: string): string[] {
  if (!text) return []
  const raw = wordSegmenter
    ? Array.from(wordSegmenter.segment(text), ({ segment }) => segment)
    : text.split(/(?<=\s)/u).filter(Boolean)
  const merged: string[] = []
  for (const token of raw) {
    if (merged.length > 0 && TRAILING_ATTACH_RE.test(token)) {
      merged[merged.length - 1] += token
    } else {
      merged.push(token)
    }
  }
  const result: string[] = []
  for (const part of merged) {
    if (visualLength(part) > MAX_SEGMENT_UNITS) {
      result.push(...splitLongSegment(part))
    } else {
      result.push(part)
    }
  }
  return result
}

function clamp(value: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, value))
}

function smoothstep(t: number): number {
  const x = clamp(t, 0, 1)
  return x * x * (3 - 2 * x)
}

function waveAlpha(wave: RevealWave, pos: number): number {
  return smoothstep((wave.edge - pos) / Math.max(1, wave.fadeSpan))
}

function alphaFromRight(reveal: TextRevealState, pos: number): number {
  if (pos < reveal.settled) return 1
  for (const wave of reveal.waves) {
    if (pos >= wave.from && pos < wave.to) return waveAlpha(wave, pos)
  }
  return 0
}

function alphaFromLeft(reveal: TextRevealState, pos: number): number {
  if (pos <= reveal.settled) return 1
  for (const wave of reveal.waves) {
    if (pos > wave.from && pos <= wave.to) return waveAlpha(wave, pos)
  }
  return 0
}

/** Return the furthest reveal frontier in visual units. */
export function revealMaxEdge(reveal: TextRevealState): number {
  let max = reveal.settled
  for (const wave of reveal.waves) {
    const frontier = Math.min(wave.to, wave.edge)
    if (frontier > max) max = frontier
  }
  return max
}

/** Evaluate continuous [0, 1] reveal opacity at plain-text visual position pos. */
export function revealAlpha(reveal: TextRevealState, pos: number): number {
  if (pos < reveal.settled) return 1
  for (const wave of reveal.waves) {
    if (pos >= wave.from && pos < wave.to) return waveAlpha(wave, pos)
  }
  for (const wave of reveal.waves) {
    if (pos === wave.to) return waveAlpha(wave, pos)
  }
  return 0
}

/** Report whether every unit inside [start, end) has reached full opacity. */
export function isRangeSettled(reveal: TextRevealState, start: number, end: number): boolean {
  if (end <= reveal.settled || end <= start) return true
  let cursor = Math.max(start, reveal.settled)
  for (const wave of reveal.waves) {
    if (wave.to <= cursor) continue
    if (wave.from > cursor) return false
    const coverEnd = Math.min(end, wave.to)
    if (wave.edge - wave.fadeSpan < coverEnd) return false
    cursor = coverEnd
    if (cursor >= end) return true
  }
  return cursor >= end
}

function formatAlpha(value: number): string {
  return clamp(value, 0, 1).toFixed(3).replace(/\.?0+$/u, '')
}

function formatPct(fraction: number): string {
  return `${(clamp(fraction, 0, 1) * 100).toFixed(1).replace(/\.0$/u, '')}%`
}

function collectCriticalPoints(reveal: TextRevealState, start: number, end: number): number[] {
  const inner = new Set<number>()
  for (const wave of reveal.waves) {
    const candidates = [wave.from, wave.to, wave.edge - wave.fadeSpan, wave.edge]
    for (const point of candidates) {
      if (point > start && point < end) inner.add(point)
    }
  }
  return [start, ...[...inner].sort((a, b) => a - b), end]
}

/** Build inline opacity or linear-gradient sweep mask styles for [start, end). */
export function sweepMaskStyle(reveal: TextRevealState, start: number, end: number): Record<string, string> | null {
  if (end <= start || isRangeSettled(reveal, start, end)) return null
  const points = collectCriticalPoints(reveal, start, end)
  const span = end - start
  const stops: { pct: string; alpha: number }[] = []
  let minAlpha = 1
  for (const [i, point] of points.entries()) {
    const pct = formatPct((point - start) / span)
    if (i === 0) {
      const alpha = alphaFromRight(reveal, point)
      minAlpha = Math.min(minAlpha, alpha)
      stops.push({ pct, alpha })
    } else if (i === points.length - 1) {
      const alpha = alphaFromLeft(reveal, point)
      minAlpha = Math.min(minAlpha, alpha)
      stops.push({ pct, alpha })
    } else {
      const left = alphaFromLeft(reveal, point)
      const right = alphaFromRight(reveal, point)
      minAlpha = Math.min(minAlpha, left, right)
      stops.push({ pct, alpha: left })
      if (Math.abs(left - right) > 0.005) stops.push({ pct, alpha: right })
    }
  }
  if (minAlpha >= 0.995) return null
  const firstStop = stops[0]
  const secondStop = stops[1]
  if (stops.length === 2 && firstStop && secondStop && Math.abs(firstStop.alpha - secondStop.alpha) <= 0.02) {
    return { opacity: formatAlpha(firstStop.alpha) }
  }
  const gradientStops = stops.map(({ pct, alpha }) => `rgb(0 0 0 / ${formatAlpha(alpha)}) ${pct}`)
  return { '--md-sweep': `linear-gradient(var(--md-sweep-dir, 90deg), ${gradientStops.join(', ')})` }
}
