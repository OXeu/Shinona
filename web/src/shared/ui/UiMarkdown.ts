import { computed, defineComponent, h } from 'vue'
import type { PropType, VNode } from 'vue'

import { parseMarkdownDocument } from '../markdown'
import type { MarkdownNode } from '../markdown'
import {
  isRangeSettled,
  revealAlpha,
  revealMaxEdge,
  segmentRevealText,
  splitAtVisualOffset,
  sweepMaskStyle,
  visualLength,
} from '../markdownReveal'
import type { TextRevealState } from '../markdownReveal'

type Child = VNode | string

const DECORATED_TAGS = new Set(['li', 'blockquote', 'th', 'td'])

function formatRevealPct(alpha: number): string {
  return `${Math.max(0, Math.min(100, alpha * 100)).toFixed(1).replace(/\.0$/u, '')}%`
}

function settledPrefixCutoff(reveal: TextRevealState, start: number, end: number): number {
  let cutoff = Math.min(end, Math.max(start, reveal.settled))
  for (const wave of reveal.waves) {
    if (wave.from > cutoff) break
    const coverEnd = Math.min(end, wave.to)
    const settledEnd = Math.min(coverEnd, Math.max(cutoff, Math.floor(wave.edge - wave.fadeSpan)))
    if (settledEnd > cutoff) cutoff = settledEnd
    if (settledEnd < coverEnd) break
  }
  return cutoff - start
}

function renderPlainNode(node: MarkdownNode): Child {
  switch (node.kind) {
    case 'text':
      return node.text
    case 'code_inline':
      return h('code', node.text)
    case 'code_block': {
      const attrs = node.language ? { class: 'language-' + node.language } : {}
      const content = node.lines.map((line) => line.text).join('')
      return h('pre', [h('code', attrs, content)])
    }
    case 'break':
      return h(node.tag)
    case 'element':
      return h(node.tag, node.attrs, node.children.map(renderPlainNode))
  }
}

function renderRevealedText(text: string, start: number, reveal: TextRevealState, maxEdge: number): Child[] {
  const end = start + visualLength(text)
  const prefixUnits = settledPrefixCutoff(reveal, start, end)
  const [settledText, activeText] = splitAtVisualOffset(text, prefixUnits)
  const out: Child[] = []
  if (settledText) out.push(settledText)
  let pos = start + visualLength(settledText)
  for (const segment of segmentRevealText(activeText)) {
    if (pos >= maxEdge) break
    const nextPos = pos + visualLength(segment)
    const style = sweepMaskStyle(reveal, pos, nextPos)
    if (!style) out.push(segment)
    else if ('--md-sweep' in style) out.push(h('span', { class: 'ui-md-sweep', style }, segment))
    else out.push(h('span', { style }, segment))
    pos = nextPos
  }
  return out
}

function renderRevealedCodeBlock(
  node: Extract<MarkdownNode, { kind: 'code_block' }>,
  reveal: TextRevealState,
  maxEdge: number,
): VNode | null {
  const children: Child[] = []
  let settledBuf = ''
  for (const line of node.lines) {
    if (line.start >= maxEdge) break
    if (isRangeSettled(reveal, line.start, line.end)) {
      settledBuf += line.text
      continue
    }
    if (settledBuf) {
      children.push(settledBuf)
      settledBuf = ''
    }
    const hasNewline = line.text.endsWith('\n')
    const body = hasNewline ? line.text.slice(0, -1) : line.text
    const bodyEnd = hasNewline ? line.end - 1 : line.end
    if (body) {
      const style = sweepMaskStyle(reveal, line.start, bodyEnd)
      if (!style) children.push(body)
      else if ('--md-sweep' in style) children.push(h('span', { class: 'ui-md-sweep', style }, body))
      else children.push(h('span', { style }, body))
    }
    if (hasNewline) children.push('\n')
  }
  if (settledBuf) children.push(settledBuf)
  if (!children.length) return null
  const codeAttrs = node.language ? { class: 'language-' + node.language } : {}
  const alpha = revealAlpha(reveal, node.start)
  const preAttrs = alpha < 0.995
    ? { class: 'ui-md-entering', style: { '--md-reveal': formatRevealPct(alpha) } }
    : undefined
  return preAttrs
    ? h('pre', preAttrs, [h('code', codeAttrs, children)])
    : h('pre', [h('code', codeAttrs, children)])
}

function decorateElementAttrs(
  attrs: Record<string, string>,
  tag: string,
  alpha: number,
): Record<string, unknown> {
  if (!DECORATED_TAGS.has(tag) || alpha >= 0.995) return attrs
  const nextClass = [attrs.class, 'ui-md-entering'].filter(Boolean).join(' ')
  const revealDecl = `--md-reveal: ${formatRevealPct(alpha)}`
  const nextStyle = attrs.style ? `${attrs.style}; ${revealDecl}` : revealDecl
  return { ...attrs, class: nextClass, style: nextStyle }
}

function renderRevealedNode(node: MarkdownNode, reveal: TextRevealState, maxEdge: number): Child | Child[] | null {
  if (isRangeSettled(reveal, node.start, node.end)) return renderPlainNode(node)
  if (node.start >= maxEdge) return null
  switch (node.kind) {
    case 'text':
      return renderRevealedText(node.text, node.start, reveal, maxEdge)
    case 'code_inline': {
      if (node.end - node.start > 20) {
        return h('code', renderRevealedText(node.text, node.start, reveal, maxEdge))
      }
      const style = sweepMaskStyle(reveal, node.start, node.end)
      if (!style) return h('code', node.text)
      return '--md-sweep' in style
        ? h('code', { class: 'ui-md-sweep', style }, node.text)
        : h('code', { style }, node.text)
    }
    case 'code_block':
      return renderRevealedCodeBlock(node, reveal, maxEdge)
    case 'break': {
      if (node.tag === 'br') return h('br')
      const style = sweepMaskStyle(reveal, node.start, node.end)
      if (!style) return h('hr')
      return '--md-sweep' in style ? h('hr', { class: 'ui-md-sweep', style }) : h('hr', { style })
    }
    case 'element': {
      const children = renderRevealedNodes(node.children, reveal, maxEdge)
      if (node.children.length > 0 && !children.length) return null
      const attrs = decorateElementAttrs(node.attrs, node.tag, revealAlpha(reveal, node.start))
      return h(node.tag, attrs, children)
    }
  }
}

function renderRevealedNodes(nodes: MarkdownNode[], reveal: TextRevealState, maxEdge: number): Child[] {
  const out: Child[] = []
  for (const node of nodes) {
    const rendered = renderRevealedNode(node, reveal, maxEdge)
    if (Array.isArray(rendered)) out.push(...rendered)
    else if (rendered !== null) out.push(rendered)
  }
  return out
}

export default defineComponent({
  props: {
    text: { type: String, required: true },
    reveal: { type: Object as PropType<TextRevealState>, default: undefined },
  },
  setup(props) {
    const doc = computed(() => parseMarkdownDocument(props.text))
    return () => {
      const reveal = props.reveal
      if (!reveal) return h('div', { class: 'ui-markdown' }, doc.value.nodes.map(renderPlainNode))
      const maxEdge = revealMaxEdge(reveal)
      return h('div', { class: 'ui-markdown' }, renderRevealedNodes(doc.value.nodes, reveal, maxEdge))
    }
  },
})
