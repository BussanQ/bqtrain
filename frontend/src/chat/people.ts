import { personOptions } from './personOptions'
import { api } from '../api'
import { pathID } from './generation'
import type { ChatSettings } from './protocol'

export interface PromptEntry {
  id: string
  name: string
  text: string
  createdAt: number
  updatedAt: number
}

export interface Assistant {
  emoji?: string
  starters?: string[]
  preferredModel?: string
  replyLanguage?: string
  knowledgeBaseId?: string
  contextMessages?: number
  webSearch?: boolean
  deepResearch?: boolean
  webFetch?: boolean
  codeTools?: boolean
  mcpTools?: boolean
  mcpServers?: string[]
  thinking?: boolean
  thinkingEffort?: string
  temperature?: number
  topP?: number
  topK?: number
  minP?: number
  repetitionPenalty?: number
  presencePenalty?: number
}

export interface CharacterVoice {
  engine?: 'system' | 'local' | 'custom'
  localModel?: string
  localModelVariant?: string
  localVoiceId?: string
  systemVoiceURI?: string
  providerVoice?: string
  providerId?: string
  providerModel?: string
  providerInstructions?: string
  rate?: number
  pitch?: number
}
export type LoreEntry = {
  keys?: string[]
  secondary_keys?: string[]
  selective?: boolean
  case_sensitive?: boolean
  content?: string
  constant?: boolean
  enabled?: boolean
  position?: 'before_char' | 'after_char' | 'depth'
  depth?: number
  insertion_order?: number
  name?: string
  comment?: string
  extensions?: Record<string, unknown>
}
export interface Person {
  createdAt?: number
  id: string
  name: string
  voice?: CharacterVoice
  depthPrompt?: { prompt: string; depth: number; role: 'system' | 'user' | 'assistant' }
  characterBook?: {
    entries?: LoreEntry[]
    scan_depth?: number
    token_budget?: number
    recursive_scanning?: boolean
    extensions?: Record<string, unknown>
  }
  talkativeness?: number
  updatedAt?: number
  lastChatAt?: number
  description?: string
  personality?: string
  scenario?: string
  firstMes?: string
  alternateGreetings?: string[]
  mesExample?: string
  systemPrompt?: string
  postHistoryInstructions?: string
  creatorNotes?: string
  creator?: string
  characterVersion?: string
  favorite?: boolean
  tags?: string[]
  hasAvatar?: boolean
  avatarRev?: number
  chatCount?: number
  assistant?: Assistant | null
  model?: { id: string; variant?: string }
}
export interface Persona {
  id: string
  name: string
  description: string
  isDefault: boolean
  hasAvatar?: boolean
  avatarRev?: number
}
export interface Scene {
  threadId: string
  cast: { characterId: string; position: number; muted: boolean }[]
  personaId?: string
  userName?: string
  settings?: {
    scenario?: string
    authorsNote?: { text: string; depth: number }
    replyOrder?: 'natural' | 'list' | 'manual'
    allowSelfReplies?: boolean
    view?: 'chat' | 'stage' | 'novel'
  }
}
export interface Cast {
  scene: Scene
  members: Person[]
  persona?: Persona
  speaker?: Person
}

export async function loadScene(threadId: string): Promise<Cast | undefined> {
  const scene = await api<Scene | null>('/api/characters/chats/' + pathID(threadId))
  if (!scene) return
  const [people, identities] = await Promise.all([
    api<{ characters: Person[] }>('/api/characters'),
    scene.personaId ? api<{ personas: Persona[] }>('/api/characters/personas') : { personas: [] },
  ])
  const members = scene.cast.flatMap((slot) =>
    people.characters.filter((p) => p.id === slot.characterId && !slot.muted)
  )
  const persona = identities.personas.find((p) => p.id === scene.personaId)
  return { scene, members, persona, speaker: members[0] }
}

export function nextSpeaker(cast: Cast, previousId?: string, request = '') {
  const { members, scene, speaker } = cast
  if (members.length < 2) return members[0]
  if (scene.settings?.replyOrder === 'manual') return speaker || members[0]
  const next = members[(members.findIndex((p) => p.id === previousId) + 1) % members.length]
  if (scene.settings?.replyOrder === 'list') return next
  const pool = members.filter((p) => scene.settings?.allowSelfReplies || p.id !== previousId)
  const named = pool.find((p) => request.toLowerCase().includes(p.name.toLowerCase()))
  if (named) return named
  // Use the character card's talkativeness for natural selection.
  const weight = pool.reduce((sum, p) => sum + (p.talkativeness ?? 0.5), 0)
  let pos = Math.random() * weight
  for (const person of pool) {
    pos -= person.talkativeness ?? 0.5
    if (pos < 0) return person
  }
  return next
}

function fill(text: string, speaker: Person, who: string) {
  return text
    .replace(/\{\{\s*char\s*\}\}|<BOT>|<CHAR>/gi, () => speaker.name)
    .replace(/\{\{\s*user\s*\}\}|<USER>/gi, () => who)
}

export function sceneInsertions(cast?: Cast, lore: LoreEntry[] = []) {
  const insertions: NonNullable<ChatSettings['insertions']> = []
  if (!cast?.speaker) return insertions
  const speaker = cast.speaker
  const who = cast.persona?.name || cast.scene.userName || 'User'
  for (const entry of lore)
    if (entry.position === 'depth' && entry.content)
      insertions.push({ role: 'system', content: fill(entry.content, speaker, who), depth: entry.depth || 0 })
  const note = cast.scene.settings?.authorsNote
  const prompt = speaker.depthPrompt
  if (note?.text) insertions.push({ role: 'system', content: fill(note.text, speaker, who), depth: note.depth })
  if (prompt?.prompt)
    insertions.push({ role: prompt.role, content: fill(prompt.prompt, speaker, who), depth: prompt.depth })
  if (speaker.postHistoryInstructions)
    insertions.push({ role: 'system', content: fill(speaker.postHistoryInstructions, speaker, who), depth: 0 })
  return insertions.sort((a, b) => b.depth - a.depth)
}

export function sceneInstructions(cast?: Cast, entries: LoreEntry[] = []) {
  const speaker = cast?.speaker
  if (!cast || !speaker) return ''
  const who = cast.persona?.name || cast.scene.userName || 'User'
  const parts = [
    speaker.assistant
      ? '你是助手「' + speaker.name + '」。'
      : '扮演「' + speaker.name + '」，以这一角色的身份继续对话。',
    ...entries.filter((e) => e.position === 'before_char').map((e) => e.content),
    speaker.systemPrompt,
    speaker.description,
    speaker.personality,
    cast.scene.settings?.scenario || speaker.scenario,
    personOptions.examples && speaker.mesExample,
    cast.persona?.description && who + ' 的设定\n' + cast.persona.description,
    cast.members.length > 1 &&
      '场景中还有 ' +
        cast.members
          .filter((p) => p.id !== speaker.id)
          .map((p) => p.name)
          .join('、'),
    speaker.assistant?.replyLanguage && '回复语言 ' + speaker.assistant.replyLanguage,
    ...entries.filter((e) => e.position !== 'before_char' && e.position !== 'depth').map((e) => e.content),
  ]
  return fill(parts.filter(Boolean).join('\n\n'), speaker, who)
}

export function activeLore(person: Person | undefined, history: string[]) {
  const book = person?.characterBook
  if (!book?.entries?.length) return []
  const depth = Math.min(200, Math.max(0, book.scan_depth ?? personOptions.scanDepth))
  let remaining = Math.min(32768, Math.max(0, book.token_budget ?? personOptions.budget))
  let text = depth ? history.slice(-depth).join('\n').slice(-200000) : ''
  const ordered = book.entries
    .filter((x) => x.enabled !== false && x.content)
    .sort((a, b) => (a.insertion_order ?? 100) - (b.insertion_order ?? 100))
  const chosen = new Set<LoreEntry>()
  for (let pass = 0; pass < (book.recursive_scanning ? 4 : 1); pass++) {
    const start = chosen.size
    const lower = text.toLowerCase()
    for (const row of ordered) {
      if (!row.content || chosen.has(row)) continue
      const has = (keys?: string[]) =>
        !!keys?.some((key) => key && (row.case_sensitive ? text.includes(key) : lower.includes(key.toLowerCase())))
      if (!row.constant && (!has(row.keys) || (row.selective && !has(row.secondary_keys)))) continue
      const cost = Math.ceil([...row.content].reduce((n, c) => n + (c.charCodeAt(0) > 255 ? 1 : 0.3), 0))
      if (cost > remaining) continue
      remaining -= cost
      chosen.add(row)
    }
    if (start === chosen.size || !remaining) break
    text +=
      '\n' +
      [...chosen]
        .slice(start)
        .map((x) => x.content)
        .join('\n')
  }
  return ordered.filter((e) => chosen.has(e))
}
