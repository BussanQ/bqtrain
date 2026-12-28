import { computed, shallowRef } from 'vue'

// This module has no dependency on the web session. Dialog code can load
// before sign-in without reading preferences belonging to another account.
export const dictionary = shallowRef<Record<string, string>>({})
// The Chinese UI uses source strings. English is the only translated catalog.
export const englishUI = computed(() => Object.keys(dictionary.value).length > 0)
export function label(text: string) {
  if (typeof text !== 'string') return ''
  const key = text.trim()
  const translated = dictionary.value[key]
  if (!translated || typeof translated !== 'string') return text
  return text.replace(key, () => translated)
}

// Only service diagnostics use these templates. Literal separators are
// matched in order, without treating file names or returned data as code.
const verb = /%[sdgqw]/g
type Format = { parts: string[]; verbs: string[]; target: string }
const prepared = new WeakMap<Record<string, string>, Format[]>()
function formats(entries: Record<string, string>) {
  let all = prepared.get(entries)
  if (!all) {
    all = []
    for (const [raw, target] of Object.entries(entries)) {
      const verbs = raw.match(verb)
      if (!verbs || verbs.join() !== target.match(verb)?.join()) continue
      const parts = raw.split(verb)
      if (parts.some((p, i) => i > 0 && i < parts.length - 1 && !p)) continue
      all.push({ parts, verbs, target })
    }
    all.sort((a, b) => b.parts.join('').length - a.parts.join('').length)
    prepared.set(entries, all)
  }
  return all
}
export function diagnostic(text: string, entries = dictionary.value, depth = 0): string {
  if (!text || depth > 3 || text.length > 4096 || !/[一-鿿]/.test(text)) return text
  const key = text.trim()
  const exact = entries[key]
  if (typeof exact === 'string') return text.replace(key, () => exact)
  for (const { parts, verbs, target } of formats(entries)) {
    if (!key.startsWith(parts[0]) || !key.endsWith(parts[parts.length - 1])) continue
    const args: string[] = []
    let pos = parts[0].length
    for (const [i, op] of verbs.entries()) {
      const part = parts[i + 1]
      const end = i + 1 === verbs.length ? key.length - part.length : key.indexOf(part, pos)
      if (end < pos) break
      const v = key.slice(pos, end)
      if (
        (op === '%d' && !/^-?\d+$/.test(v)) ||
        (op === '%g' && !Number.isFinite(Number(v))) ||
        (op === '%q' && !(v.startsWith('"') && v.endsWith('"')))
      )
        break
      args.push(op === '%w' ? diagnostic(v, entries, depth + 1) : v)
      pos = end + part.length
    }
    if (args.length === verbs.length && pos === key.length) {
      let i = 0
      return text.replace(key, () => target.replace(verb, () => args[i++]))
    }
  }
  return text
}
