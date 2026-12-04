import { expect, it } from 'vite-plus/test'

import { parseCsvPreview } from '../src/features/workspace/csvPreview'
import { filePreviewKind, readPreviewPdf, readPreviewText } from '../src/features/workspace/filePreview'

it('parses CSV with a BOM, escaped quotes, quoted separators, multiline fields and blank cells', () => {
  const csv = '\uFEFFname,comment,empty\r\n"one, two","line 1\r\nline ""two""",\r\nplain,,end\n'
  expect(parseCsvPreview(csv)).toEqual({
    rows: [
      ['name', 'comment', 'empty'],
      ['one, two', 'line 1\r\nline "two"', ''],
      ['plain', '', 'end'],
    ],
    limited: false,
  })
  expect(parseCsvPreview('')).toEqual({ rows: [], limited: false })
  expect(parseCsvPreview('""')).toEqual({ rows: [['']], limited: false })
})

it('bounds CSV rows and columns and omits the incomplete last record from a truncated preview', () => {
  const row = Array.from({ length: 28 }, (_, index) => String(index)).join(',')
  const source = Array.from({ length: 60 }, () => row).join('\n')
  const preview = parseCsvPreview(source)
  expect(preview?.rows).toHaveLength(51)
  expect(preview?.rows.every(cells => cells.length === 24)).toBe(true)
  expect(preview?.limited).toBe(true)
  expect(parseCsvPreview('a,b\n1,2\n3,"cut off', true)).toEqual({ rows: [['a', 'b'], ['1', '2']], limited: false })
})

it.each(['a,"unfinished', '"quote"suffix', 'un"quoted'])('rejects malformed CSV %s', (source) => {
  expect(parseCsvPreview(source)).toBeNull()
})

it('preserves UTF-8 bytes needed by the editor and excludes undecodable or truncated data from editing', async () => {
  await expect(readPreviewText(new Response('\uFEFF你好\r\n'))).resolves.toEqual({ text: '\uFEFF你好\r\n', truncated: false })
  await expect(readPreviewText(new Response(new Uint8Array([0x61, 0x00, 0x62])))).resolves.toBeNull()
  await expect(readPreviewText(new Response(new Uint8Array([0xc3, 0x28])))).resolves.toBeNull()
  const limit = 256 * 1024
  const exact = 'x'.repeat(limit)
  await expect(readPreviewText(new Response(exact))).resolves.toEqual({ text: exact, truncated: false })
  const prefix = exact.slice(1)
  await expect(readPreviewText(new Response(prefix + '你'))).resolves.toEqual({ text: prefix, truncated: true })
})

it('keeps SVG in source view and only gives verified PDF bytes an inline PDF MIME type', async () => {
  expect(filePreviewKind('vector.SVG', 'image/png')).toBe('source')
  expect(filePreviewKind('vector', 'image/svg+xml')).toBe('source')
  expect(filePreviewKind('photo.JPG')).toBe('image')
  expect(filePreviewKind('report', 'text/csv; charset=utf-8')).toBe('csv')
  expect(filePreviewKind('README.md', 'text/plain')).toBe('markdown')
  expect(filePreviewKind('record', 'application/ld+json')).toBe('source')
  expect(filePreviewKind('archive.zip', 'application/zip')).toBeUndefined()
  const pdf = await readPreviewPdf(new Response('%PDF-1.6', { headers: { 'Content-Type': 'application/octet-stream' } }))
  expect(pdf?.type).toBe('application/pdf')
  await expect(readPreviewPdf(new Response('<html>'))).resolves.toBeUndefined()
})
