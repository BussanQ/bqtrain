import { separateSources } from './retrieval.ts'
import type { Generation, Message, Part, Tool } from './protocol.ts'

interface ToolEvent {
  type?: string
  tool_name?: string
  tool_call_id?: string
  approval_id?: string
  awaiting_confirmation?: boolean
  arguments?: unknown
  arguments_text?: string
  provenance?: Record<string, unknown>
  content?: string
  prompt_tokens?: number
  completion_tokens?: number
  context_tokens?: number
  result?: unknown
  output?: string
  text?: string
  delta?: string
  error?: unknown
}

interface StreamChunk extends ToolEvent {
  _toolEvent?: ToolEvent
  choices?: {
    delta?: {
      content?: string
      reasoning_content?: string
      reasoning?: string
      audio?: { data: string; format?: string }
    }
    finish_reason?: string
  }[]
  usage?: { prompt_tokens?: number; completion_tokens?: number }
  timings?: { predicted_n?: number; prompt_n?: number }
}

export interface Cursor {
  seq: number
  status: string
  phase?: string
  context?: number
  input?: number
  tokens?: number
  error?: string
  finish?: string
  run?: Generation
}

// Python reports offsets in Unicode code points. A snapshot can already contain a later delta.
export function appendReport(report: string, update: { offset?: number; delta?: string }) {
  const start = update.offset
  if (typeof update.delta !== 'string' || start === undefined || !Number.isSafeInteger(start) || start < 0)
    return report
  const count = Array.from(report).length
  if (start > count) return report
  return (
    report +
    Array.from(update.delta)
      .slice(count - start)
      .join('')
  )
}

function append(parts: Part[], type: 'text' | 'reasoning', text?: string) {
  if (typeof text !== 'string' || !text) return
  const last = parts.at(-1)
  if (last?.type === type) last.text += text
  else parts.push({ type, text })
}

function addTool(parts: Part[], ev: ToolEvent) {
  const id = ev.tool_call_id || ev.approval_id
  let part = id
    ? parts.find(
        (p): p is Tool =>
          p.type === 'tool-call' &&
          (p.toolCallId === id || (!!ev.approval_id && p.toolApprovalId === ev.approval_id))
      )
    : undefined
  if (!part) {
    part = { type: 'tool-call', toolName: ev.tool_name || '工具', toolCallId: id || 'call-' + parts.length }
    parts.push(part)
  }
  if (ev.tool_name) part.toolName = ev.tool_name
  if (ev.arguments !== undefined) part.args = ev.arguments
  if (ev.arguments_text) part.argsText = ev.arguments_text
  if (ev.provenance) {
    part.provenance = ev.provenance
    if (typeof ev.provenance.approval_outcome === 'string') part.approvalOutcome = ev.provenance.approval_outcome
  }
  if (ev.type === 'tool_start') {
    part.pending = !!(ev.awaiting_confirmation && ev.approval_id)
    part.toolApprovalId = ev.approval_id
  } else if (ev.type === 'tool_output') {
    // Bound the live preview. The full result is delivered by tool_end.
    part.output = ((part.output || '') + (ev.output || ev.text || ev.delta || '')).slice(-16_384)
  } else if (ev.type === 'tool_args') {
    part.argsText = (part.argsText || '') + (ev.delta || ev.text || '')
  } else if (ev.type === 'tool_approved') {
    part.pending = false
  } else if (ev.type === 'tool_end') {
    part.pending = false
    part.result = ev.result ?? ev.error ?? part.output ?? ''
    if (typeof part.result === 'string') {
      const { text, references } = separateSources(part.result)
      if (references.length) {
        part.result = text
        part.sources = references
      }
    }
    part.isError = !!ev.error || !!part.approvalOutcome
  }
}

function applyChunk(m: Message, state: Cursor, chunk: StreamChunk) {
  if (!chunk || typeof chunk !== 'object') return
  if (chunk.error && !(chunk.type || '').startsWith('tool_')) {
    state.error =
      typeof chunk.error === 'string'
        ? chunk.error
        : (chunk.error as { message?: string }).message || JSON.stringify(chunk.error)
  }
  const choice = chunk.choices?.[0]
  append(m.content, 'reasoning', choice?.delta?.reasoning_content || choice?.delta?.reasoning)
  append(m.content, 'text', choice?.delta?.content)
  const speech = choice?.delta?.audio
  if (speech?.data && /^[a-z0-9+/=\s]+$/i.test(speech.data)) {
    m.content.push({ type: 'audio', audio: { data: speech.data, format: speech.format || 'wav' } })
  }
  if (choice?.finish_reason) state.finish = choice.finish_reason
  if (chunk.usage || chunk.timings) {
    state.input = chunk.usage?.prompt_tokens ?? chunk.timings?.prompt_n ?? state.input
    state.tokens = chunk.usage?.completion_tokens ?? chunk.timings?.predicted_n ?? state.tokens
  }
  const ev = chunk._toolEvent || chunk
  if (ev.type === 'context_usage') {
    state.input = ev.prompt_tokens ?? state.input
    state.tokens = ev.completion_tokens ?? state.tokens
    state.context = ev.context_tokens
  }
  if (ev.type === 'tool_status' || ev.type === 'status') state.phase = ev.content || ev.text || ''
  if (ev.type && ['tool_start', 'tool_args', 'tool_approved', 'tool_output', 'tool_end'].includes(ev.type))
    addTool(m.content, ev)
}

/** Both streams emit OpenAI deltas. Durable runs nest them in sequenced records. */
export function acceptEvent(m: Message, state: Cursor, raw: string, durable: boolean) {
  if (raw === '[DONE]') {
    state.status = state.error ? 'failed' : 'completed'
    return
  }
  if (!raw.trim()) return
  const event = JSON.parse(raw)
  if (!durable) return applyChunk(m, state, event)
  if (!Number.isSafeInteger(event.seq) || event.seq <= state.seq) return
  if (event.seq !== state.seq + 1) throw new Error('响应事件不连续，正在恢复会话')
  state.seq = event.seq
  if (event.type === 'chunk') applyChunk(m, state, event.payload)
  else {
    if (event.run) state.run = event.run
    if (event.payload?.status) state.status = event.payload.status
    if (event.payload?.error) state.error = String(event.payload.error)
  }
}

export function settleMessage(original: Message, parts: Part[], state: Cursor, run: Generation, model: string) {
  if (original.metadata?.generationSettled) return original
  if (state.seq !== run.lastEventSeq || original.metadata?.generationRunId !== run.id) {
    throw new Error('会话有新的输出，请重新打开以继续同步。')
  }
  for (const p of parts) if (p.type === 'tool-call') p.pending = false
  return {
    ...original,
    content: parts,
    metadata: {
      ...original.metadata,
      generationRunId: run.id,
      serverManaged: true,
      generationStatus: run.status,
      generationSeq: state.seq,
      generationSettled: true,
      bq: {
        ...original.metadata?.bq,
        model,
        tokens: state.tokens,
        input: state.input,
        error: run.error || state.error || undefined,
        elapsed: (run.completedAt || Date.now()) - (run.startedAt || run.createdAt),
      },
    },
  } satisfies Message
}
