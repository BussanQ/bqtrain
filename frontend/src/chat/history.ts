import { legacyMetrics } from './metrics.ts'
import {
  defaults,
  newID,
  textOf,
  visibleMessage,
  threadSettings,
  type Attachment,
  type ChatSettings,
  type Message,
  type Part,
  type Project,
  type Thread,
} from './protocol.ts'

interface Row {
  [key: string]: unknown
}
interface RecordSet {
  sourceID: string
  thread: Thread
  messages: Message[]
  projectID?: string
  pairID?: string
}
interface ProjectInfo {
  id: string
  name: string
  instructions: string
  memoryMode: Project['memoryMode']
}
export interface ImportBatch {
  conversations: RecordSet[]
  projects: ProjectInfo[]
  ignored: number
  format: string
}

const row = (value: unknown): Row =>
  typeof value === 'object' && value !== null && !Array.isArray(value) ? (value as Row) : {}
const list = (value: unknown): unknown[] => (Array.isArray(value) ? value : [])
const text = (value: unknown) => (typeof value === 'string' ? value : '')
const number = (value: unknown) => (typeof value === 'number' && Number.isFinite(value) ? value : undefined)
function timestamp(value: unknown, fallback: number) {
  const n = number(value) ?? Date.parse(text(value))
  if (!Number.isFinite(n) || n < 0 || n > 8.64e15) return fallback
  return Math.round(n > 1e9 && n < 1e11 ? n * 1000 : n)
}

function parts(raw: unknown): Part[] {
  if (typeof raw === 'string') return raw ? [{ type: 'text', text: raw }] : []
  if (Array.isArray(row(raw).parts)) return parts(row(raw).parts)
  return list(raw).flatMap((value): Part[] => {
    if (typeof value === 'string') return [{ type: 'text', text: value }]
    const p = row(value)
    const name = text(p.type)
    const valueText = text(p.text)
    if (valueText) return [{ type: name === 'reasoning' || name === 'thinking' ? name : 'text', text: valueText }]
    if (name === 'source' && /^https?:\/\//i.test(text(p.url)))
      return [{ type: 'source', url: text(p.url), title: text(p.title) }]
    const src = text(p.image) || text(row(p.image_url).url)
    if (
      (name === 'image' || name === 'image_url') &&
      /^data:image\/(?:png|jpeg|gif|webp);base64,[a-z0-9+/=\s]+$/i.test(src)
    )
      return [{ type: 'image', image: src }]
    if (name === 'audio' || name === 'input_audio') {
      const a = row(p.audio || p.input_audio)
      if (/^[\w.+-]+$/.test(text(a.format)) && /^[a-z0-9+/=\s]+$/i.test(text(a.data)))
        return [{ type: 'audio', audio: { data: text(a.data), format: text(a.format) } }]
    }
    if (name === 'file' && /^video\/[\w.+-]+$/i.test(text(p.mimeType)) && /^[a-z0-9+/=\s]+$/i.test(text(p.data)))
      return [{ type: 'file', data: text(p.data), mimeType: text(p.mimeType) }]
    if (name === 'tool-call' && text(p.toolName)) {
      // Historical calls are inert. Never restore an approval id or a pending tool.
      return [
        {
          type: 'tool-call',
          toolName: text(p.toolName),
          toolCallId: text(p.toolCallId) || newID(),
          args: p.args,
          argsText: text(p.argsText),
          result: p.result,
          output: text(p.output),
          pending: false,
          isError: p.isError === true,
        },
      ]
    }
    return []
  })
}

function attachments(raw: unknown) {
  return list(raw).flatMap((v): Attachment[] => {
    const a = row(v)
    const content = parts(a.content)
    if (!content.length) return []
    const first = content[0]
    const type = first.type === 'image' ? 'image' : first.type === 'text' ? 'document' : 'file'
    const contentType = text(a.contentType) || 'application/octet-stream'
    return [
      { id: newID(), name: text(a.name) || '附件', type, contentType, content, status: { type: 'complete' } },
    ]
  })
}

function safeSettings(raw: unknown) {
  const source = row(raw)
  const result = defaults()
  result.systemPrompt = text(source.systemPrompt)
  const ranges = {
    temperature: [0, 2],
    topP: [0, 1],
    topK: [-1, 100],
    minP: [0, 1],
    repetitionPenalty: [1, 2],
    presencePenalty: [0, 2],
  }
  for (const k of Object.keys(ranges) as (keyof typeof ranges)[]) {
    const n = number(source[k])
    const [min, max] = ranges[k]
    if (n != null && n >= min && n <= max && (k !== 'topK' || Number.isInteger(n))) result[k] = n
  }
  if (typeof source.reasoningEnabled === 'boolean') result.reasoningEnabled = source.reasoningEnabled
  if (/^(none|minimal|low|medium|high|max|xhigh)$/.test(text(source.reasoningEffort)))
    result.reasoningEffort = text(source.reasoningEffort)
  return threadSettings(result) as Partial<ChatSettings>
}

function parseMessage(v: unknown, threadId: string, created: number): Message | undefined {
  const m = row(v)
  const roleName = (text(m.role) || text(m.from) || text(m.sender) || text(row(m.author).role)).toLowerCase()
  const role = ['user', 'human'].includes(roleName)
    ? 'user'
    : ['gpt', 'assistant', 'bot', 'model', 'claude'].includes(roleName)
      ? 'assistant'
      : ['system', 'developer'].includes(roleName)
        ? 'system'
        : null
  if (!role) return
  const content = parts(m.content ?? m.value ?? m.text)
  if (!content.length && text(m.text)) content.push({ type: 'text', text: text(m.text) })
  const files = attachments(m.attachments)
  if (!content.length && !files.length) return
  const meta = row(m.metadata)
  const character = row(meta.roleplay)
  const usage = meta.bq ? row(meta.bq) : { ...legacyMetrics(meta), model: undefined }
  const metadata: NonNullable<Message['metadata']> = {}
  if (text(character.speakerName) || ['opening', 'turn'].includes(text(character.kind)))
    metadata.roleplay = {
      kind: text(character.kind),
      speakerName: text(character.speakerName),
      greeting: number(character.greeting),
    }
  if (text(usage.model) || number(usage.tokens) || number(usage.elapsed) || number(usage.decodeTps))
    metadata.bq = {
      model: text(usage.model),
      tokens: number(usage.tokens),
      input: number(usage.input),
      cached: number(usage.cached),
      completedAt: number(usage.completedAt),
      promptMs: number(usage.promptMs),
      promptTps: number(usage.promptTps),
      drafted: number(usage.drafted),
      accepted: number(usage.accepted),
      elapsed: number(usage.elapsed),
      firstMs: number(usage.firstMs),
      decodeMs: number(usage.decodeMs),
      decodeTps: number(usage.decodeTps),
      estimated: usage.estimated === true || undefined,
      partial: usage.partial === true || undefined,
    }
  return {
    id: newID(),
    threadId,
    role,
    content,
    attachments: files.length ? files : null,
    metadata: Object.keys(metadata).length ? metadata : null,
    createdAt: timestamp(m.createdAt ?? m.created_at ?? m.create_time, created),
  }
}

function readRows(raw: string) {
  const source = raw.trim().replace(/^\uFEFF/, '')
  try {
    return JSON.parse(source) as unknown
  } catch {
    return source
      .split(/\r?\n/)
      .filter((s) => s.trim())
      .map((line, index) => {
        try {
          return JSON.parse(line) as unknown
        } catch {
          throw new Error('无法读取第 ' + (index + 1) + ' 行，请选择 JSON 或 JSONL 对话文件。')
        }
      })
  }
}

export function readHistory(raw: string, fileName: string): ImportBatch {
  return parseHistory(readRows(raw), fileName)
}
export function parseHistory(parsed: unknown, fileName: string): ImportBatch {
  const value = row(parsed)
  const now = Date.now()
  const batch: ImportBatch = { conversations: [], projects: [], ignored: 0, format: 'JSON' }
  const sourceName = fileName.replace(/\.[^.]+$/, '')
  const projects = list(value.projects)
  for (const p of projects.map(row)) {
    if (text(p.id) && text(p.name))
      batch.projects.push({
        id: text(p.id),
        name: text(p.name),
        instructions: text(p.instructions),
        memoryMode: p.memoryMode === 'off' || p.memoryMode === 'project_only' ? p.memoryMode : 'default',
      })
  }
  function add(t: Row, items: unknown[], tree = false) {
    const sourceID = text(t.id) || newID()
    const threadId = newID()
    const messages: Message[] = []
    const created = timestamp(t.createdAt ?? t.created_at ?? t.create_time, now)
    const rewrites = new Map<string, string>()
    const parents = new Map<string, string>()
    const links = new Map<string, string>()
    for (const [n, source] of items.entries()) {
      const item = row(source)
      const originalID = text(item.id) || text(item.uuid)
      const parentID = text(item.parentId) || text(item.parent) || text(item.parent_message_uuid)
      if (originalID && parentID) parents.set(originalID, parentID)
      const entry = parseMessage(source, threadId, created + n)
      if (!entry) {
        batch.ignored++
        continue
      }
      if (originalID) rewrites.set(originalID, entry.id)
      if (tree && parentID) links.set(entry.id, parentID)
      else if (!tree) entry.parentId = messages.at(-1)?.id || null
      messages.push(entry)
    }
    for (const message of messages) {
      let pid = links.get(message.id)
      if (!pid) continue
      const seen = new Set<string>()
      while (pid && !rewrites.has(pid) && !seen.has(pid)) {
        seen.add(pid)
        pid = parents.get(pid)
      }
      message.parentId = pid && rewrites.get(pid) !== message.id ? rewrites.get(pid) || null : null
    }
    if (!messages.length) {
      batch.ignored++
      return
    }
    const title = (
      text(t.title) ||
      text(t.name) ||
      textOf(messages.find((m) => m.role === 'user') || messages[0]) ||
      sourceName ||
      '导入对话'
    )
      .replace(/\s+/g, ' ')
      .trim()
    const modelType = ['model1', 'model2', 'lora'].includes(text(t.modelType))
      ? (t.modelType as Thread['modelType'])
      : 'base'
    batch.conversations.push({
      sourceID,
      projectID: text(t.projectId),
      pairID: text(t.pairId),
      messages,
      thread: {
        id: threadId,
        title: Array.from(title).slice(0, 200).join(''),
        createdAt: created,
        updatedAt: timestamp(t.updatedAt ?? t.update_time, messages.at(-1)!.createdAt),
        archived: t.archived === true,
        modelType,
        modelId: text(t.modelId),
        modelGgufVariant: text(t.modelGgufVariant) || null,
        settings: safeSettings(t.settings),
      },
    })
  }
  if (Array.isArray(value.threads)) {
    batch.format = 'BQTrain'
    const byThread = new Map<string, unknown[]>()
    for (const item of list(value.messages)) {
      const id = text(row(item).threadId)
      if (!byThread.has(id)) byThread.set(id, [])
      byThread.get(id)!.push(item)
    }
    for (const t of value.threads.map(row)) {
      const rawMessages = byThread.get(text(t.id)) || list(t.messages)
      add(
        t,
        rawMessages,
        rawMessages.some((m) => text(row(m).parentId))
      )
    }
  } else {
    const rows = Array.isArray(parsed) ? parsed : [parsed]
    const direct = rows.some((r) => row(r).role || row(r).from || row(r).sender)
    if (direct)
      add(
        {},
        rows,
        rows.some((v) => !!text(row(v).parentId))
      )
    else
      for (const data of rows) {
        const t = row(data)
        if (t.mapping) {
          batch.format = 'ChatGPT'
          const items = Object.entries(row(t.mapping)).map(([id, value]) => {
            const node = row(value)
            const msg = row(node.message)
            const hidden = row(msg.metadata).is_visually_hidden_from_conversation === true
            return { ...(hidden ? {} : msg), id, parent: node.parent }
          })
          add(t, items, true)
        } else if (t.chat_messages) {
          batch.format = 'Claude'
          add(
            t,
            list(t.chat_messages),
            list(t.chat_messages).some((m) => text(row(m).parent_message_uuid))
          )
        } else if (t.conversations) {
          batch.format = 'ShareGPT'
          add(t, list(t.conversations))
        } else if (t.messages)
          add(
            t,
            list(t.messages),
            list(t.messages).some((v) => !!text(row(v).parentId))
          )
        else batch.ignored++
      }
  }
  if (!batch.conversations.length)
    throw new Error('没有找到可导入的对话。支持 BQTrain 备份、ChatGPT、Claude、ShareGPT 和 OpenAI 消息列表。')
  return batch
}

export function trainingHistory(groups: Message[][], shareGPT = false) {
  const rows = groups.flatMap((group) => {
    const messages = group.filter(visibleMessage).flatMap((m) => {
      const content = textOf(m)
      return content ? [{ role: m.role, content }] : []
    })
    if (!messages.length) return []
    if (!shareGPT) return [JSON.stringify({ messages })]
    return [
      JSON.stringify({
        conversations: messages.map((m) => ({
          from: m.role === 'assistant' ? 'gpt' : m.role === 'user' ? 'human' : 'system',
          value: m.content,
        })),
      }),
    ]
  })
  return rows.join('\n') + '\n'
}

/** Removing a system instruction must not detach its children from the conversation. */
export function withoutSystemMessages(messages: Message[]) {
  const removed = new Map(messages.filter((m) => m.role === 'system').map((m) => [m.id, m.parentId]))
  return messages
    .filter((m) => m.role !== 'system')
    .map((m) => {
      let parent = m.parentId
      const seen = new Set<string>()
      while (parent && removed.has(parent) && !seen.has(parent)) {
        seen.add(parent)
        parent = removed.get(parent)
      }
      return { ...m, parentId: parent && !seen.has(parent) && parent !== m.id ? parent : null }
    })
}
