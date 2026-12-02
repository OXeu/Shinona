interface CsvPreview {
  rows: string[][]
  limited: boolean
}

const rowLimit = 51
const columnLimit = 24

export function parseCsvPreview(source: string, truncated = false): CsvPreview | null {
  const rows: string[][] = []
  let row: string[] = []
  let field = ''
  let state: 'plain' | 'quoted' | 'closed' = 'plain'
  let limited = false

  function finishField() {
    if (row.length < columnLimit) row.push(field)
    else limited = true
    field = ''
    state = 'plain'
  }

  function finishRow() {
    finishField()
    rows.push(row)
    row = []
  }

  for (let index = source.startsWith('\uFEFF') ? 1 : 0; index < source.length; index++) {
    if (rows.length === rowLimit) return { rows, limited: true }
    const character = source.charAt(index)
    if (state === 'quoted') {
      if (character !== '"') field += character
      else if (source[index + 1] === '"') {
        field += '"'
        index++
      } else state = 'closed'
    } else if (character === ',') {
      finishField()
    } else if (/[\r\n]/u.test(character)) {
      if (character === '\r' && source[index + 1] === '\n') index++
      finishRow()
    } else if (state === 'closed') {
      return null
    } else if (character === '"') {
      if (field) return null
      state = 'quoted'
    } else field += character
  }
  if (truncated) return { rows, limited }
  if (state === 'quoted') return null
  if (row.length || field || state === 'closed') finishRow()
  return { rows, limited }
}
