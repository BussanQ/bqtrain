import { reactive } from 'vue'
import { api } from '../api'

export const personDefaults = {
  defaultAssistant: '',
  starters: true,
  modelHint: true,
  showAssistants: true,
  shape: 'square',
  sort: 'recent',
  avatars: 'circle',
  timestamps: true,
  suggestions: true,
  trimIncomplete: false,
  collapseBlank: false,
  examples: true,
  autoNarrate: false,
  narration: 'all',
  scanDepth: 12,
  budget: 1024,
  replyOrder: 'natural' as 'natural' | 'manual' | 'list',
  selfReplies: false,
  view: 'chat' as 'chat' | 'stage' | 'novel',
}
export const personOptions = reactive({ ...personDefaults })
let seq = 0
export async function refreshOptions(patch?: Partial<typeof personOptions>) {
  const ticket = ++seq
  const data = await api('/api/characters/preferences', patch, patch ? 'PUT' : 'GET')
  if (ticket === seq) Object.assign(personOptions, data)
}
export function displayReply(text: string, complete: boolean) {
  if (personOptions.collapseBlank) text = text.replace(/\n[ \t]*\n(?:[ \t]*\n)+/g, '\n\n')
  if (complete && personOptions.trimIncomplete && !text.includes('```')) {
    const last = [...text.matchAll(/[.!?。？！…](?:["”」』’）)*]*)?(?=\s|$)/gu)].at(-1)
    if (last?.index != null && last.index + last[0].length > text.length / 3)
      text = text.slice(0, last.index + last[0].length)
  }
  return text
}
export function spokenReply(text: string) {
  if (personOptions.narration === 'plain') return text.replace(/\*[^*\n]+\*|（[^）\n]+）/g, '').trim()
  if (personOptions.narration === 'dialogue')
    return Array.from(
      text.matchAll(/(?:“([^”]+)”|「([^」]+)」|『([^』]+)』|"([^"\n]+)")/g),
      (m) => m[1] || m[2] || m[3] || m[4]
    ).join('\n')
  return text
}
