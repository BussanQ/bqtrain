import type { PromptEntry } from './people'

export interface PromptList extends Omit<PromptEntry, 'text'> {
  items: string[]
}
export type SavedPrompt = PromptEntry | PromptList
export type Format = 'json' | 'jsonl' | 'csv' | 'training' | 'txt'
export const promptText = (item: SavedPrompt) => ('items' in item ? item.items.join('\n\n') : item.text)

function csvRows(raw: string) {
  const rows: string[][] = []
  let row: string[] = [],
    value = '',
    quoted = false
  for (let i = 0; i < raw.length; i++) {
    const c = raw[i]
    if (quoted) {
      if (c !== '"') value += c
      else if (raw[i + 1] === '"') {
        value += '"'
        i++
      } else quoted = false
    } else if (c === '"' && !value) quoted = true
    else if (c === ',') {
      row.push(value)
      value = ''
    } else if (c === '\n' || c === '\r') {
      row.push(value)
      rows.push(row)
      row = []
      value = ''
      if (c === '\r' && raw[i + 1] === '\n') i++
    } else value += c
  }
  if (quoted) throw new Error('CSV 中存在未关闭的引号。')
  if (row.length || value) rows.push([...row, value])
  return rows.filter((r) => r.some((v) => v.trim()))
}
function parseCSV(input: string) {
  const [head = [], ...rows] = csvRows(input)
  const index = (...names: string[]) => head.findIndex((c) => names.includes(c.trim().toLowerCase()))
  const textIndex = index('text', 'prompt', 'prompt_text', '提示词', '内容')
  if (textIndex < 0) throw new Error('CSV 需要 text 或 prompt_text 列。')
  const nameIndex = index('name', 'title', '名称', 'list_name', '列表名称')
  const order = index('order', '序号')
  if (order === -1) return rows.map((r) => ({ name: r[nameIndex], text: r[textIndex] }))
  const group = index('list', 'list_index', 'list_id', 'list_number', '列表编号')
  const lists = new Map<string, { name: string; items: { order: number; text: string }[] }>()
  for (const r of rows) {
    const name = r[nameIndex]
    const id = r[group] || name
    if (!lists.has(id)) lists.set(id, { name, items: [] })
    lists.get(id)!.items.push({ order: Number(r[order]) || 0, text: r[textIndex] })
  }
  return Array.from(lists.values(), (row) => ({
    name: row.name,
    items: row.items.sort((a, b) => a.order - b.order).map((item) => item.text),
  }))
}

export function readPrompts(raw: string, filename: string, generateID: () => string) {
  const input = raw.replace(/^\uFEFF/, '').trim()
  const fallback = filename.replace(/\.[^.]+$/, '').slice(0, 480) || '导入的提示词'
  let pending: unknown[] = []
  if (/\.csv$/i.test(filename)) pending = parseCSV(input)
  else if (/\.(txt|md)$/i.test(filename)) pending = [{ name: fallback, text: input }]
  else {
    try {
      const data = JSON.parse(input)
      if (Array.isArray(data)) pending = data
      else if (data && (Array.isArray(data.entries) || Array.isArray(data.lists)))
        pending = [...(data.entries || []), ...(data.lists || [])]
      else pending = [data]
    } catch {
      pending = input
        .split(/\r?\n/)
        .filter((s) => s.trim())
        .map((line, i) => {
          try {
            return JSON.parse(line)
          } catch {
            throw new Error('第 ' + (i + 1) + ' 行不是有效的 JSON。')
          }
        })
    }
  }
  const entries: PromptEntry[] = []
  const lists: PromptList[] = []
  const time = Date.now()
  const string = (s: unknown): s is string => typeof s === 'string' && !!s.trim()
  let skipped = 0
  pending.forEach((value, i) => {
    const v = (value && typeof value === 'object' ? value : { text: value }) as Record<string, unknown>
    const name = string(v.name) ? v.name.trim() : fallback + (pending.length > 1 ? ' ' + (i + 1) : '')
    const base = { id: generateID(), name, createdAt: time, updatedAt: time }
    if (name.length > 500) throw new Error('第 ' + (i + 1) + ' 条名称超过 500 个字符。')
    const items = Array.isArray(v.items) ? v.items.filter(string) : []
    if (items.length > 10000) throw new Error('单个列表最多支持 10,000 条提示词。')
    if (items.length) lists.push({ ...base, items })
    else if (string(v.text || v.prompt)) {
      const text = String(v.text || v.prompt)
      if (text.length > 100000) throw new Error('第 ' + (i + 1) + ' 条提示词超过 100,000 个字符。')
      entries.push({ ...base, text })
    } else skipped++
  })
  if (!entries.length && !lists.length) throw new Error('没有找到有效提示词。请检查 name、text 或 items 字段。')
  return { entries, lists, skipped }
}

export function writePrompts(rows: SavedPrompt[], format: Format) {
  const out = rows.map((row) =>
    'items' in row ? { name: row.name, items: row.items } : { name: row.name, text: row.text }
  )
  if (format === 'json') return JSON.stringify(out, null, 2)
  if (format === 'jsonl') return out.map((row) => JSON.stringify(row)).join('\n') + '\n'
  if (format === 'txt') return rows.map(promptText).join('\n\n')
  if (format === 'training')
    return (
      rows
        .map((row) =>
          JSON.stringify({
            conversations: ('items' in row ? row.items : [row.text]).flatMap((value) => [
              { from: 'human', value },
              { from: 'gpt', value: '' },
            ]),
          })
        )
        .join('\n') + '\n'
    )
  // Prefix formula-like cells so opening user-written prompts in a spreadsheet is safe.
  const cell = (value: string) => '"' + value.replace(/^([\t\r ]*[=+@-])/, "'$1").replaceAll('"', '""') + '"'
  if (rows.every((r) => 'items' in r))
    return [
      'list,list_name,order,prompt_text',
      ...rows.flatMap((row, j) =>
        row.items.map((text, i) => [j + 1, cell(row.name), i + 1, cell(text)].join(','))
      ),
    ].join('\r\n')
  if (rows.some((r) => 'items' in r)) throw new Error('请分别导出提示词 CSV 与列表 CSV。')
  return ['name,text', ...rows.map((row) => cell(row.name) + ',' + cell(promptText(row)))].join('\r\n')
}
