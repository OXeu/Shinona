import type { MarkdownDocument } from './markdown'

const MAX_SEGMENT_UNITS = 16
const TRAILING_ATTACH_RE = /^[\s.,!?;:)\]}'"，。！？；：、）】》」』]+$/u
const wordSegmenter = typeof Intl !== 'undefined' ? new Intl.Segmenter(undefined, { granularity: 'word' }) : null
const graphemeSegmenter = typeof Intl !== 'undefined' ? new Intl.Segmenter(undefined, { granularity: 'grapheme' }) : null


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
