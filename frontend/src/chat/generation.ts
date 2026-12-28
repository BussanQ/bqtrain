import { nativeOwner, api, stream, notify, request as sendRequest } from '../api'
import { acceptEvent, appendReport, settleMessage, responseStop, turnMetrics, type Cursor } from './events'
import type { ChatMetrics } from './metrics'
import { chatDisplay } from './conversation'
import { searchBody, asContext, retrievalBudget, type Reference } from './retrieval'
import {
  isMediaTurn,
  humanError,
  isTerminal,
  newID,
  completionRequest,
  requestMessages,
  researchRequest,
  textOf,
} from './protocol'
import type { ChatSettings, Generation, Message, Model, ProjectGrant, ResearchRun, Thread } from './protocol'

import type { TurnLevel, TurnPermit } from './turnAccess'

export interface Job {
  turnMode?: TurnLevel
  id: string
  kind: 'retrieving' | 'creating' | 'durable' | 'live' | 'research'
  messageId: string
  phase: string
  controller: AbortController
  cancelled?: boolean
  metrics?: ChatMetrics
}

export interface Lane {
  undoRewind?: string
  model?: Model
  thread?: Thread
  messages: Message[]
  tip?: string
  job?: Job
  research?: ResearchRun
  error: string
}

export const emptyLane = (model?: Model): Lane => ({ messages: [], model, error: '' })
export const base = '/api/inference/chat-runs'
export const researchBase = '/api/chat/research-runs'
export const pathID = encodeURIComponent
export const threadPath = (id: string) => '/api/chat/threads/' + pathID(id)
export const messagePath = (thread: string, id: string) => threadPath(thread) + '/messages/' + pathID(id)
export const saveMessage = (m: Message) => api<Message>(messagePath(m.threadId, m.id), m, 'PUT')

function begin(lane: Lane, id: string, messageId: string) {
  lane.job = { id, messageId, kind: 'creating', phase: '准备生成', controller: new AbortController() }
  lane.error = ''
  return lane.job
}

const lastStats = new WeakMap<Job, number>()
function liveStats(job: Job, state: Cursor, started: number) {
  if (!chatDisplay.realtime) return
  const now = performance.now()
  if (now - (lastStats.get(job) ?? -Infinity) < 200 && !state.finish) return
  lastStats.set(job, now)
  job.metrics = turnMetrics(state, started, undefined, true)
}
function finish(lane: Lane, job: Job) {
  if (lane.job === job) lane.job = undefined
}

export async function stopJob(job?: Job) {
  if (!job || job.cancelled) return
  job.cancelled = true
  job.phase = '正在停止'
  if (job.kind === 'retrieving') {
    job.controller.abort()
    return
  }
  if (job.kind === 'creating') return
  try {
    if (job.kind === 'live') {
      await api('/api/inference/cancel', { cancel_id: job.id })
      job.controller.abort()
    } else {
      const root = job.kind === 'research' ? researchBase : base
      await api(root + '/' + pathID(job.id) + '/cancel', {})
    }
  } catch (err) {
    job.cancelled = false
    job.phase = '请重试停止'
    notify('停止失败，' + humanError(err), 'error')
  }
}

// Sending Stop while POST is outstanding must target the server-assigned run once known.
function replayEarlyCancel(job: Job) {
  if (!job.cancelled) return
  job.cancelled = false
  void stopJob(job)
}

function statsEngine(model?: Model) {
  if (!model || model.provider) return
  if (model.engine === 'splash') return 'splash'
  return model.isGGUF ? 'llama.cpp' : model.engine
}

async function followGeneration(
  job: Job,
  m: Message,
  initial: Generation,
  model: Model | undefined,
  projectId?: string | null
) {
  const signal = job.controller.signal
  let run = initial
  job.turnMode = initial.turnMode || undefined
  job.kind = 'durable'
  job.phase = '正在生成'
  replayEarlyCancel(job)
  const state: Cursor = { seq: 0, status: 'queued', engine: statsEngine(model) }
  m.content = []
  const path = base + '/' + pathID(run.id)
  for (let attempt = 0; !signal.aborted; attempt++) {
    try {
      await stream(
        path + '/events?after=' + state.seq,
        {},
        (raw) => {
          acceptEvent(m, state, raw, true)
          liveStats(job, state, initial.createdAt ?? initial.startedAt ?? NaN)
          if (!job.cancelled) job.phase = state.phase || (state.status === 'queued' ? '队列中' : '正在生成')
          // A previously answered approval may still be in the replay buffer.
          if (state.seq <= initial.lastEventSeq && m.content.at(-1)?.type === 'tool-call') {
            const tool = m.content.at(-1)!
            if (tool.type === 'tool-call' && tool.pending && tool.toolApprovalId && raw.includes('tool_start')) {
              const approval = tool.toolApprovalId
              void api<{ pending: boolean }>('/api/inference/tool-approval-status', {
                session_id: projectId || m.threadId,
                approval_id: approval,
              })
                .then((r) => {
                  if (!r.pending && tool.toolApprovalId === approval) tool.pending = false
                })
                .catch(() => {})
            }
          }
        },
        signal
      )
      if (signal.aborted) return
      run = state.run ?? (await api<Generation>(path))
      if (isTerminal(run.status) && state.seq === run.lastEventSeq) break
      if (attempt >= 2) throw new Error('生成中断，重新打开对话可恢复输出。')
    } catch (err) {
      if (signal.aborted) return
      if (attempt >= 2) throw err
      job.phase = '恢复连接'
    }
    await new Promise((resolve) => setTimeout(resolve, 400 * (attempt + 1)))
  }
  if (signal.aborted) return
  // The server owns createdAt, incomplete and attachment fields. Keep all three intact.
  const original = await api<Message>(messagePath(m.threadId, m.id))
  const result = settleMessage(original, m.content, state, run, model?.name || '')
  if (m.metadata?.bq?.citations && result.metadata?.bq) result.metadata.bq.citations = m.metadata.bq.citations
  const saved = original.metadata?.generationSettled ? original : await saveMessage(result)
  Object.assign(m, saved)
}

async function liveTurn(
  job: Job,
  m: Message,
  request: ReturnType<typeof completionRequest>,
  model: Model,
  persist = true
) {
  const started = performance.now()
  const state: Cursor = { seq: 0, status: 'running', engine: statsEngine(model) }
  job.kind = 'live'
  job.phase = '正在生成'
  replayEarlyCancel(job)
  try {
    await stream(
      '/api/inference/chat/completions',
      { ...request, use_chat_settings: true, use_chat_memory: persist, context_window: model.context },
      (raw) => {
        acceptEvent(m, state, raw, false, performance.now())
        liveStats(job, state, started)
        if (!job.cancelled) job.phase = state.phase || '正在生成'
      },
      job.controller.signal
    )
    if (state.status === 'running' && !state.finish && !state.error) state.error = '连接提前关闭，回复可能不完整。'
  } catch (err) {
    if (!job.controller.signal.aborted) state.error = humanError(err)
  }
  const reason =
    job.cancelled || job.controller.signal.aborted
      ? 'cancelled'
      : state.error
        ? 'interrupted'
        : responseStop(m.content, state, model.context)
  for (const p of m.content) if (p.type === 'tool-call') p.pending = false
  m.metadata = {
    ...m.metadata,
    bq: {
      ...m.metadata?.bq,
      error: state.error,
      model: model.name,
      ...turnMetrics(state, started, performance.now()),
      completedAt: Date.now(),
    },
    incomplete: reason ? { reason } : undefined,
  }
  if (persist) Object.assign(m, await saveMessage(m))
}

async function followResearch(lane: Lane, job: Job, m: Message, run: ResearchRun) {
  job.id = run.id
  job.kind = 'research'
  job.phase = '深入研究'
  replayEarlyCancel(job)
  const path = researchBase + '/' + pathID(run.id)
  const signal = job.controller.signal
  lane.research = run
  setReport(m, run)
  for (let attempt = 0; !signal.aborted && !isTerminal(run.status); attempt++) {
    try {
      await stream(
        path + '/events?after=' + run.lastEventSeq,
        {},
        (raw, event) => {
          if (signal.aborted) return
          const record = JSON.parse(raw)
          if (record.run) {
            lane.research = record.run
            setReport(m, record.run)
            job.phase = record.run.status === 'awaiting_approval' ? '等待确认计划' : '深入研究'
          } else if (event === 'report.updated' && lane.research) {
            lane.research.report = appendReport(lane.research.report || '', record)
            setReport(m, lane.research)
          } else if (event === 'phase.progress' && typeof record.label === 'string') job.phase = record.label
        },
        signal
      )
    } catch (err) {
      if (signal.aborted) return
      if (attempt >= 2) throw err
      job.phase = '恢复连接'
    }
    if (signal.aborted) return
    run = await api<ResearchRun>(path)
    lane.research = run
    setReport(m, run)
    if (!isTerminal(run.status)) {
      if (attempt >= 2) throw new Error('研究事件中断，重新打开对话可恢复进度。')
      await new Promise((resolve) => setTimeout(resolve, 400 * (attempt + 1)))
    }
  }
  if (signal.aborted) return
  const saved = await api<Message>(messagePath(m.threadId, m.id))
  lane.research = run
  Object.assign(m, saved)
  if (!m.content?.length) setReport(m, run)
}

function setReport(m: Message, run: ResearchRun) {
  m.metadata = { ...m.metadata, researchRunId: run.id, researchStatus: run.status }
  if (run.report) m.content = [{ type: 'text', text: run.report }]
}

export async function resumeResearch(lane: Lane, run: ResearchRun) {
  const m = lane.messages.find((item) => item.id === run.assistantMessageId)
  if (!m || lane.job) return
  const job = begin(lane, run.id, m.id)
  try {
    await followResearch(lane, job, m, run)
  } catch (err) {
    if (!job.controller.signal.aborted) lane.error = humanError(err)
  } finally {
    finish(lane, job)
  }
}

export async function recover(lane: Lane) {
  for (const m of lane.messages) {
    if (lane.job) break
    const meta = m.metadata
    if (!meta || m.role !== 'assistant') continue
    if (meta.researchRunId) {
      const run = await api<ResearchRun>(researchBase + '/' + pathID(meta.researchRunId))
      if (isTerminal(run.status)) lane.research = run
      else await resumeResearch(lane, run)
    } else if (meta.generationRunId && !meta.generationSettled) {
      const job = begin(lane, meta.generationRunId, m.id)
      try {
        const run = await api<Generation>(base + '/' + pathID(job.id))
        await followGeneration(job, m, run, lane.model, lane.thread?.projectId)
      } catch (err) {
        if (!job.controller.signal.aborted) lane.error = humanError(err)
      } finally {
        finish(lane, job)
      }
    }
  }
}

export async function runTurn(
  lane: Lane,
  turns: Message[],
  s: ChatSettings,
  instructions: string,
  research: boolean,
  role?: { speakerId: string; speakerName: string },
  grant?: ProjectGrant,
  permit?: TurnPermit
) {
  const { thread, model } = lane
  const user = turns.at(-1)
  if (!thread || !model || !user || lane.job) return
  const job = begin(lane, permit?.request.cancel_id || newID(), newID())
  job.turnMode = permit?.mode
  lane.messages.push({
    id: job.messageId,
    role: 'assistant',
    threadId: thread.id,
    parentId: user.id,
    createdAt: Date.now(),
    content: [],
    metadata: role ? { roleplay: { kind: 'reply', ...role } } : undefined,
  })
  lane.tip = job.messageId
  const answer = lane.messages.at(-1)!
  try {
    if (research) {
      const payload = researchRequest(thread, user, model, s, answer.id, instructions)
      const run = await api<ResearchRun>(researchBase, payload)
      await followResearch(lane, job, answer, run)
      return
    }
    // Models that cannot call tools still receive the explicitly selected retrieval scope.
    let settings = s
    if (
      s.ragEnabled &&
      (!s.toolsEnabled || model.capabilities?.tools === false || model.provider?.remote_tools_only)
    ) {
      job.kind = 'retrieving'
      job.phase = '检索文档'
      const query = textOf(user).trim()
      if (!query) throw new Error('检索文档需要文字问题。')
      const budget = retrievalBudget(model.context, s.maxTokens, requestMessages(turns, s, model, instructions))
      const response = await sendRequest(
        '/api/rag/search',
        { ...searchBody(query, s, thread.id, thread.projectId), budget_bytes: budget },
        'POST',
        {},
        job.controller.signal
      )
      const { results } = (await response.json()) as { results: Reference[] }
      if (job.cancelled) throw new DOMException('已停止', 'AbortError')
      answer.metadata = { ...answer.metadata, bq: { citations: results } }
      instructions = [instructions, asContext(results)].filter(Boolean).join('\n\n')
      settings = { ...s, ragEnabled: false }
      job.kind = 'creating'
      job.phase = '准备生成'
    }
    const request = permit?.request || completionRequest(thread, turns, model, settings, job.id, instructions)
    if (
      permit &&
      (model.provider ||
        thread.ephemeral ||
        isMediaTurn(user) ||
        request.thread_id !== thread.id ||
        request.user_message_id !== user.id ||
        !request.enable_tools)
    )
      throw new Error('本轮工具授权无效。')
    if (grant) {
      if (
        !nativeOwner() ||
        model.provider ||
        request.enable_tools ||
        request.model !== grant.model ||
        grant.projectId !== thread.projectId ||
        grant.expiresAt <= Date.now()
      )
        throw new Error('本轮项目授权已失效，请重新确认本机模型和资料。')
      Object.assign(request, { native_project_context: grant.token })
    }
    if (model.provider && (request.enable_tools || answer.metadata?.bq?.citations))
      Object.assign(request, { provider_version: model.provider.updated_at })
    if (answer.metadata?.bq?.citations) Object.assign(request, { native_citations: answer.metadata.bq.citations })
    if (model.engine === 'splash' && !model.provider) Object.assign(request, { native_engine: 'splash' })
    if (request.enable_tools) {
      if (model.provider?.remote_tools_only) throw new Error('该提供商无法使用本机工具。')
      Object.assign(request, { native_tools: true, share_tool_results: !!model.provider })
    }
    if (thread.ephemeral) return await liveTurn(job, answer, request, model, false)
    if (!isMediaTurn(user)) {
      let run: Generation | undefined
      try {
        run = await api<Generation>(base, {
          runId: job.id,
          threadId: thread.id,
          userMessageId: user.id,
          assistantMessageId: answer.id,
          requestPayload: request,
          turnPermit: permit?.token,
          context_window: model.context,
          assistantRoleplay: role,
        })
      } catch (err) {
        // Only a known pre-admission refusal is safe to resubmit. Other errors may follow admission.
        if (grant || permit || !/legacy streaming path/i.test(humanError(err))) throw err
      }
      if (run) return await followGeneration(job, answer, run, model, thread.projectId)
      if (permit) throw new Error('本轮工具授权无效。')
      if (grant) throw new Error('本机模型未接受本次项目授权。')
    }
    await liveTurn(job, answer, request, model)
  } catch (err) {
    if (!job.controller.signal.aborted) lane.error = humanError(err)
    if (job.kind === 'creating' || job.kind === 'retrieving') {
      lane.messages = lane.messages.filter((m) => m.id !== answer.id)
      lane.tip = user.id
    }
  } finally {
    finish(lane, job)
  }
}
