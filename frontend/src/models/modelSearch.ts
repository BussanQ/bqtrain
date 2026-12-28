import { repoId, type HubRecord } from './catalog.ts'

// Keep the family and version together. A separate "3" in "qwen 3" can
// otherwise match the 35B in Qwen4-35B before any Qwen3 repository.
function modelName(input: string) {
  return input
    .replace(/(\d)\s+([bm])\b/gi, '$1$2')
    .replace(/^(\p{L}+)\s+(\d+(?:\.\d+)?)(?=$|[\s_-])/u, '$1$2')
    .replace(/\s+/g, '-')
    .replace(/^(\p{L}+\d+)[_-](\d+)[_-](\d+)[_-](\d+[bm])\b/iu, '$1.$2-$3.$4')
}

// Both providers reject sort=relevance. Use their search order to obtain
// candidates, keeping the same query for every cursor/page.
export function modelSearch(search: string, author: string, modelScope: boolean) {
  const id = repoId(search)
  if (!id) return { search: modelName(search), author }
  const [owner, name] = id.split('/')
  // ModelScope treats the owner as a loose keyword. HF can return no hits
  // for author + basename even when searching the full ID succeeds.
  if (modelScope && (!author || author.toLowerCase() === owner.toLowerCase()))
    return { search: name, author: author || owner }
  return { search: id, author }
}

// Decimal versions and parameter sizes are atomic: 3 != 3.5, 8B != 0.8B or 8bit.
function tokens(value: string) {
  return value.toLowerCase().match(/\d+(?:\.\d+)*(?:[bm](?!\p{L}))?|\p{L}+/gu) || []
}

export function rankModels(records: HubRecord[], search: string) {
  const id = repoId(search).toLowerCase()
  const raw = id ? id.split('/')[1] : search.toLowerCase()
  const terms = tokens(modelName(raw))
  if (!terms.length) return records
  const phrase = terms.join(' ')
  function score(row: HubRecord) {
    const key = row.id.toLowerCase()
    if (key === id) return 10
    const name = key.split('/').at(-1)!
    if (name === raw) return 9
    const words = tokens(name)
    const title = words.join(' ')
    if (title === phrase) return 8
    if (title.startsWith(phrase + ' ')) return 7
    if ((' ' + title + ' ').includes(' ' + phrase + ' ')) return 6

    // Formats such as MLX may be identified only by the owner or library.
    const attributes = new Set([...words, ...tokens(key.split('/')[0]), row.library_name?.toLowerCase()])
    for (const tag of row.tags || []) attributes.add(tag.toLowerCase())
    const matched = terms.filter((term) => attributes.has(term)).length
    if (matched === terms.length) return 5
    if (title.startsWith(phrase)) return 4
    return matched / terms.length
  }
  return records
    .map((row) => ({ row, score: score(row) }))
    .sort((a, b) => b.score - a.score || (b.row.downloads || 0) - (a.row.downloads || 0))
    .map(({ row }) => row)
}
