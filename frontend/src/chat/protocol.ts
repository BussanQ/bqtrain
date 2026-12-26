import type { ChatMetrics, StudioMetrics } from './metrics.ts'
import { separateSources, type Reference } from './retrieval.ts'

/** Wire formats shared by the conversation, generation and history panels. */
export interface Provider {
  updated_at?: string
  id: string
  display_name: string
  native?: boolean
  provider_type: string
  api_type: 'responses' | 'chat_completions'
  is_enabled: boolean
  models: string[]
  manual_models?: string[]
  available_models?: string[]
  request_usage?: boolean
  remote_tools_only?: boolean
}

export interface Model {
  id: string
  name: string
  servedAs?: string
  quant?: string
  provider?: Provider
  loaded?: boolean
  isLora?: boolean
  isGGUF?: boolean
  engine?: string
  engineReason?: string
  format?: string
  contextEstimated?: boolean
  context?: number
  capabilities?: {
    vision?: boolean
    tools?: boolean
    reasoning?: unknown
    replayAudio?: boolean
    speaks?: boolean
  }
}

export interface ChatSettings {
  groupConversation?: boolean
  systemPrompt: string
  temperature: number
  topP: number
  topK: number
  minP: number
  presencePenalty: number
  repetitionPenalty: number
  maxTokens: number
  spokenReply?: boolean
  seed: number | null
  reasoningEnabled?: boolean
  reasoningEffort?: string
  toolsEnabled: boolean
  codeToolsEnabled: boolean
  webFetchToolsEnabled: boolean
  mcpEnabledForChat: boolean
  mcpChatServerIds: string[]
  permissionMode: 'ask' | 'auto'
  ragEnabled: boolean
  ragSource: { type: 'kb'; kbId: string } | { type: 'thread' }
  ragMode: 'hybrid' | 'lexical' | 'dense'
  ragTopK: number
  ragAutoInjectMinScore: number
  contextPolicy: 'error' | 'rolling' | 'checkpoint'
  contextMessages: number
  stop: string
  json: boolean
  toolLimit: number
  toolTimeout: number
  researchSteps: number
  researchSources: number
  deepResearchEnabled?: boolean
  insertions?: { role: 'system' | 'user' | 'assistant'; content: string; depth: number }[]
}

export interface Thread {
  id: string
  title: string
  modelType: 'base' | 'lora' | 'model1' | 'model2'
  modelId: string
  modelGgufVariant?: string | null
  archived?: boolean
  pairId?: string | null
  projectId?: string | null
  createdAt: number
  updatedAt?: number
  modifiedAt?: number
  forkedFromThreadId?: string
  sleepUntil?: number | null
  settings?: Partial<ChatSettings> | null
}

export interface Project {
  id: string
  name: string
  instructions: string
  archived: boolean
  memoryMode: 'default' | 'project_only' | 'off'
  createdAt: number
  updatedAt: number
  workingFolder?: string
  workingFolderDisplay?: string
  workingFolderBranch?: string
  mcpServerIds?: string[] | null
}

export interface ProjectGrant {
  token: string
  projectId: string
  threadId?: string
  model: string
  label: string
  expiresAt: number
}

// The settings on the thread remain unchanged. Retrieval still uses the
// explicit selection and injects its results before local generation.
export function localProjectTurn(s: ChatSettings): ChatSettings {
  return {
    ...s, toolsEnabled: false, webFetchToolsEnabled: false, codeToolsEnabled: false,
    mcpEnabledForChat: false, mcpChatServerIds: [],
  }
}

export function restrictProjectMCP(settings: ChatSettings, allowed?: string[] | null) {
  if (!Array.isArray(allowed)) return settings
  const mcpChatServerIds = settings.mcpChatServerIds.filter((id) => allowed.includes(id))
  return {
    ...settings,
    mcpChatServerIds,
    mcpEnabledForChat: settings.mcpEnabledForChat && mcpChatServerIds.length > 0,
  }
}

export interface Tool {
  type: 'tool-call'
  toolCallId: string
  toolName: string
  args?: unknown
  result?: unknown
  argsText?: string
  toolApprovalId?: string
  pending?: boolean
  output?: string
  isError?: boolean
  sources?: Reference[]
  approvalOutcome?: string
  provenance?: Record<string, unknown>
}

export type Part =
  | { type: 'text' | 'reasoning' | 'thinking'; text: string }
  | Tool
  | { type: 'source'; url: string; title?: string }
  | { type: 'image'; image: string }
  | { type: 'audio'; audio: { data: string; format: string } }
  | { type: 'file'; data: string; mimeType: string }

export interface Attachment {
  id: string
  type: 'image' | 'file' | 'document'
  name: string
  contentType: string
  content: Part[]
  status: { type: 'complete' }
  original?: { sha256: string; sizeBytes: number }
}

export interface Message {
  id: string
  threadId: string
  parentId?: string | null
  role: 'user' | 'assistant' | 'system'
  createdAt: number
  content: Part[]
  attachments?: Attachment[] | null
  metadata?: StudioMetrics & {
    generationRunId?: string
    generationSeq?: number
    generationStatus?: string
    generationSettled?: boolean
    serverManaged?: boolean
    modelId?: string
    bq?: ChatMetrics & {
      citations?: Reference[]
      error?: string
      model?: string
    }
    incomplete?: { reason?: string }
    researchRunId?: string
    researchStatus?: string
    roleplay?: { kind?: string; speakerName?: string; speakerId?: string; greeting?: number }
  } | null
}

export interface ResearchRun {
  id: string
  threadId: string
  assistantMessageId: string
  status: string
  plan?: { title: string; steps: { title: string; query: string }[] }
  steps?: { position: number; title: string; status: string }[]
  sources?: { url: string; title: string; snippet?: string }[]
  documentSources?: {
    documentId: string
    chunkId: string
    filename: string
    page?: number
    score?: number
    snippet?: string
  }[]
  planRevision: number
  planHash: string
  report?: string
  error?: string
  lastEventSeq: number
  config?: { budgets?: { maxSteps: number } }
}

export interface Generation {
  id: string
  status: string
  threadId: string
  assistantMessageId: string
  createdAt: number
  startedAt?: number
  completedAt?: number
  lastEventSeq: number
  finishReason?: string
  error?: string
}

export const defaults = (): ChatSettings => ({
  systemPrompt: '',
  temperature: 0.6,
  topP: 0.95,
  topK: 20,
  minP: 0.01,
  presencePenalty: 0,
  repetitionPenalty: 1,
  maxTokens: 0,
  seed: null,
  toolsEnabled: false,
  codeToolsEnabled: false,
  webFetchToolsEnabled: false,
  mcpEnabledForChat: false,
  mcpChatServerIds: [],
  permissionMode: 'ask',
  ragEnabled: false,
  ragSource: { type: 'thread' },
  ragMode: 'hybrid',
  ragTopK: 5,
  ragAutoInjectMinScore: 0,
  contextPolicy: 'rolling',
  contextMessages: 0,
  stop: '',
  json: false,
  toolLimit: 16,
  toolTimeout: 300,
  researchSteps: 8,
  researchSources: 24,
})

export function threadSettings(s: ChatSettings) {
  // ChatThreadSettings rejects fields outside the server's allow-list.
  return {
    systemPrompt: s.systemPrompt,
    temperature: s.temperature,
    topP: s.topP,
    topK: s.topK,
    minP: s.minP,
    minPMode: 'custom',
    repetitionPenalty: s.repetitionPenalty,
    presencePenalty: s.presencePenalty,
    seed: s.seed,
    reasoningEnabled: s.reasoningEnabled,
    reasoningEffort: s.reasoningEffort,
    toolsEnabled: s.toolsEnabled,
    deepResearchEnabled: s.deepResearchEnabled,
    codeToolsEnabled: s.codeToolsEnabled,
    webFetchToolsEnabled: s.webFetchToolsEnabled,
    mcpEnabledForChat: s.mcpEnabledForChat,
    mcpChatServerIds: s.mcpChatServerIds,
    permissionMode: s.permissionMode,
    ragEnabled: s.ragEnabled,
    ragSource: s.ragSource,
    ragTopK: s.ragTopK,
    ragMode: s.ragMode,
    ragAutoInjectMinScore: s.ragAutoInjectMinScore,
  }
}

export function restoreSettings(base: ChatSettings, patch?: Partial<ChatSettings> | null) {
  if (!patch) return { ...base }
  const next = { ...base }
  for (const key of Object.keys(threadSettings(base)) as (keyof ChatSettings)[]) {
    const v = patch[key]
    if (v !== undefined && (v !== null || key === 'seed')) Object.assign(next, { [key]: v })
  }
  if (next.permissionMode !== 'auto') next.permissionMode = 'ask'
  return next
}

export function newID() {
  if (globalThis.crypto.randomUUID) return globalThis.crypto.randomUUID()
  return Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)), (n) =>
    n.toString(16).padStart(2, '0')
  ).join('')
}

export function keyOf(model: Model) {
  return model.provider ? 'external::' + model.provider.id + '::' + encodeURIComponent(model.id) : model.id
}

export function parseModelKey(id: string) {
  const external = /^external::([^:]+)::(.+)$/.exec(id)
  if (external) {
    try {
      return { providerId: external[1], id: decodeURIComponent(external[2]) }
    } catch {
      /* Preserve malformed imported ids for display only. */
    }
  }
  return { id, providerId: undefined }
}

export function shortName(id: string) {
  return id.split(/[\\/]/).pop() || id
}

export function modelKey(model: Model) {
  return keyOf(model) + '\u0000' + (model.quant || '')
}

export function contentParts(m: Message): Part[] {
  if (typeof m.content === 'string') return [{ type: 'text', text: m.content }]
  return Array.isArray(m.content) ? m.content.filter((part) => part && typeof part === 'object') : []
}

export function visibleMessage(m: Message) {
  const kind = m.metadata?.roleplay?.kind
  return m.role !== 'user' || (kind !== 'opening' && kind !== 'turn')
}

export function textOf(m: Message) {
  return contentParts(m)
    .map((p) => (p.type === 'text' ? p.text : ''))
    .join('')
}

/** Follow parent references. Keep all alternate turns for branch switching, never re-send siblings. */
export function branch(messages: Message[], tip?: string | null) {
  if (!messages.length) return []
  const byId = new Map(messages.map((m) => [m.id, m]))
  const result: Message[] = []
  let node = (tip && byId.get(tip)) || messages[messages.length - 1]
  // Imports may have no parent links.
  if (messages.length > 1 && !messages.some((m) => m.parentId))
    return messages.slice(0, messages.indexOf(node) + 1)
  while (node && byId.delete(node.id)) {
    result.push(node)
    if (!node.parentId || !byId.has(node.parentId)) break
    node = byId.get(node.parentId)!
  }
  return result.reverse()
}

export function lastDescendant(messages: Message[], root: string): string {
  const children = new Map(messages.filter((m) => m.parentId).map((m) => [m.parentId!, m.id]))
  let tip = root
  while (children.has(tip)) {
    const next = children.get(tip)!
    children.delete(tip)
    tip = next
  }
  return tip
}

export function modelRequestID(m: Model) {
  if (!m.provider && m.servedAs) return m.servedAs
  if (m.provider || !m.quant || m.id.endsWith(':' + m.quant) || /\.gguf$/i.test(m.id)) return m.id
  return m.id + ':' + m.quant
}

export function retrievalScope(s: ChatSettings, thread: Thread) {
  if (!s.ragEnabled) return undefined
  const scope =
    s.ragSource.type === 'kb'
      ? { kb_id: s.ragSource.kbId }
      : { thread_id: thread.id, project_id: thread.projectId || undefined }
  return {
    ...scope,
    default_top_k: s.ragTopK,
    mode: s.ragMode,
    autoinject: true,
    autoinject_min_score: s.ragAutoInjectMinScore,
  }
}

function inputParts(m: Message, model: Model, latest: boolean): unknown[] {
  const out: unknown[] = []
  const replay = !model.provider && !!(model.capabilities?.replayAudio || model.quant || /\.gguf$/i.test(model.id))
  const all = [
    ...contentParts(m),
    ...(m.attachments || []).flatMap((a) => (Array.isArray(a.content) ? a.content : [])),
  ]
  for (const p of all) {
    if (!p) continue
    if (p.type === 'text' && p.text) out.push({ type: 'text', text: p.text })
    if (p.type === 'image' && /^data:image\//i.test(p.image))
      out.push({ type: 'image_url', image_url: { url: p.image } })
    if (p.type === 'audio' && p.audio?.data) {
      // Non-replay engines lift audio from every message onto the newest turn.
      if (!latest && !replay) out.push({ type: 'text', text: '[本轮未重放历史音频]' })
      else out.push({ type: 'input_audio', input_audio: p.audio, studio_replay: replay || undefined })
    }
    if (p.type === 'file' && /^video\//.test(p.mimeType)) {
      out.push({
        type: 'video_url',
        video_url: { url: p.data.startsWith('data:') ? p.data : 'data:' + p.mimeType + ';base64,' + p.data },
      })
    }
  }
  return out
}

export function requestMessages(messages: Message[], s: ChatSettings, model: Model, instructions = '') {
  const selected = s.contextMessages ? messages.slice(-s.contextMessages) : messages
  const latestUser = selected.filter((m) => m.role === 'user').at(-1)
  const system = [instructions, s.systemPrompt].filter(Boolean).join('\n\n')
  const out: Record<string, unknown>[] = []
  if (system) out.push({ role: 'system', content: system })
  for (const m of selected) {
    if (m.role === 'user') {
      const parts = inputParts(m, model, latestUser === m)
      if (parts.length > 0)
        out.push({
          role: 'user',
          content: parts.length === 1 && !m.attachments?.length && textOf(m) ? textOf(m) : parts,
        })
    } else if (m.role === 'assistant' || m.role === 'system') {
      // Respect interleaved tool and text blocks while retaining the original call ids.
      let text = ''
      for (const p of contentParts(m)) {
        if (p.type === 'text') text += p.text
        else if (
          p.type === 'tool-call' &&
          p.result !== undefined &&
          p.toolCallId &&
          p.toolName &&
          s.toolsEnabled
        ) {
          const args = p.argsText || p.args || {}
          out.push({
            role: 'assistant',
            content: text || null,
            tool_calls: [
              {
                id: p.toolCallId,
                type: 'function',
                function: { name: typeof p.provenance?.function_name === 'string' ? p.provenance.function_name : p.toolName, arguments: typeof args === 'string' ? args : JSON.stringify(args) },
              },
            ],
          })
          out.push({ role: 'tool', tool_call_id: p.toolCallId, content: separateSources(p.result).text })
          text = ''
        }
      }
      const name = s.groupConversation && m.metadata?.roleplay?.speakerName
      if (text) out.push({ role: m.role, content: name ? '「' + name + '」 ' + text : text })
    }
  }
  // Insert scene notes between complete messages. Tool results always travel with the assistant call.
  for (const entry of s.insertions || []) {
    let index = out.length
    for (let k = 0; k < entry.depth && index > (system ? 1 : 0); k++) {
      index--
      while (index > 0 && out[index].role === 'tool') index--
    }
    if (entry.content.trim()) out.splice(index, 0, { role: entry.role, content: entry.content })
  }
  return out
}

export function completionRequest(
  thread: Thread,
  turns: Message[],
  model: Model,
  s: ChatSettings,
  cancelId: string,
  instructions: string
) {
  const provider = model.provider
  const enabled = [
    ...(s.webFetchToolsEnabled
      ? provider?.remote_tools_only && provider.provider_type === 'anthropic'
        ? ['web_search', 'web_fetch']
        : ['web_search']
      : []),
    ...(s.codeToolsEnabled
      ? provider?.remote_tools_only
        ? ['code_execution']
        : ['python', 'terminal', 'edit_file']
      : []),
    ...(s.ragEnabled ? ['search_knowledge_base'] : []),
  ]
  const mcp = s.mcpEnabledForChat && s.mcpChatServerIds.length > 0
  const tools = s.toolsEnabled && (enabled.length > 0 || mcp)
  const stop = s.stop.split('\n').filter(Boolean)
  return {
    model: modelRequestID(model),
    messages: requestMessages(turns, s, model, instructions),
    modalities:
      !provider && model.capabilities?.speaks && s.spokenReply && audioCount(turns.at(-1)) === 1
        ? ['text', 'audio']
        : undefined,
    stream: true,
    stream_options: { include_usage: true },
    thread_id: thread.id,
    session_id: thread.projectId || thread.id,
    user_message_id: turns.at(-1)?.id,
    cancel_id: cancelId,
    ...(provider
      ? {
          provider_id: provider.id,
          provider_type: provider.provider_type,
          provider_api_type: provider.api_type,
          external_model: model.id,
          provider_request_usage: provider.request_usage,
        }
      : {
          top_k: s.topK,
          min_p: s.minP,
          repetition_penalty: s.repetitionPenalty,
          context_overflow: s.contextPolicy === 'error' ? 'error' : 'truncate_oldest',
          context_policy: s.contextPolicy === 'error' ? undefined : s.contextPolicy,
        }),
    temperature: s.temperature,
    top_p: s.topP,
    max_tokens: s.maxTokens || undefined,
    presence_penalty: s.presencePenalty,
    seed: s.seed ?? undefined,
    response_format: s.json ? { type: 'json_object' } : undefined,
    stop: stop.length ? stop : undefined,
    enable_thinking: s.reasoningEnabled,
    reasoning_effort: s.reasoningEnabled ? s.reasoningEffort || undefined : undefined,
    enable_tools: tools,
    enabled_tools: tools ? enabled : [],
    mcp_enabled: tools && mcp,
    ...(tools
      ? {
          permission_mode: s.permissionMode,
          confirm_tool_calls: s.permissionMode === 'ask',
          sandbox_level: 'high',
          tool_call_timeout: s.toolTimeout,
          max_tool_calls_per_message: s.toolLimit,
          studio_tool_history: true,
          mcp_server_ids: mcp ? s.mcpChatServerIds : undefined,
          run_tools_locally: provider ? !provider.remote_tools_only : undefined,
          sandbox_attachments: s.codeToolsEnabled
            ? (turns.at(-1)?.attachments || []).flatMap((a) =>
                a.original ? [{ sha256: a.original.sha256, name: a.name }] : []
              )
            : undefined,
        }
      : {}),
    rag_scope: retrievalScope(s, thread),
  }
}

export function researchRequest(
  thread: Thread,
  user: Message,
  model: Model,
  s: ChatSettings,
  messageId: string,
  instructions: string
) {
  return {
    threadId: thread.id,
    userMessageId: user.id,
    assistantMessageId: messageId,
    question: textOf(user).slice(0, 2000),
    ragScope: retrievalScope(s, thread),
    instructions: [instructions, s.systemPrompt].filter(Boolean).join('\n\n'),
    budgets: { maxSteps: s.researchSteps, maxSources: s.researchSources },
    inferenceRequest: {
      model: modelRequestID(model),
      temperature: s.temperature,
      topP: Math.max(s.topP, 0.01),
      maxTokens: s.maxTokens ? Math.min(s.maxTokens, 8192) : undefined,
      enableThinking: s.reasoningEnabled,
      reasoningEffort: s.reasoningEnabled ? s.reasoningEffort || undefined : undefined,
      ...(model.provider
        ? { providerId: model.provider.id, providerType: model.provider.provider_type, externalModel: model.id }
        : {}),
    },
  }
}

export function isTerminal(status?: string) {
  return !!status && ['completed', 'failed', 'cancelled'].includes(status)
}

export function isMediaTurn(m: Message) {
  return [...contentParts(m), ...(m.attachments || []).flatMap((a) => a.content || [])].some(
    (p) => p && ['image', 'audio', 'file'].includes(p.type)
  )
}

export function audioCount(m?: Message) {
  if (!m) return 0
  return [...contentParts(m), ...(m.attachments || []).flatMap((a) => a.content || [])].filter(
    (p) => p?.type === 'audio' && p.audio?.data
  ).length
}

export function humanError(e: unknown) {
  return e instanceof Error ? e.message : String(e)
}

export function bytes(n: number) {
  if (n < 1024) return n + ' B'
  const power = Math.min(Math.floor(Math.log(n) / Math.log(1024)), 4)
  return (n / 1024 ** power).toFixed(1) + ' ' + ['B', 'KB', 'MB', 'GB', 'TB'][power]
}
