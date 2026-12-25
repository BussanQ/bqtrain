/** Durations in milliseconds. The engine owns the decode window and numerator. */
export interface ChatMetrics {
  input?: number
  tokens?: number
  firstMs?: number
  elapsed?: number
  decodeMs?: number
  decodeTps?: number
  estimated?: boolean
  partial?: boolean
}

export interface StatsChunk {
  id?: string
  type?: string
  partial?: boolean
  usage?: { prompt_tokens?: number; completion_tokens?: number }
  timings?: {
    predicted_n?: number
    predicted_ms?: number
    predicted_per_second?: number
    predicted_per_token_ms?: number
    prompt_n?: number
    cache_n?: number
    source?: string
    estimated?: boolean
  }
}

const positive = (v?: number) => (v !== undefined && Number.isFinite(v) && v > 0 ? v : undefined)
export const count = (v?: number) => (Number.isSafeInteger(v) ? positive(v) : undefined)

// Merge sparse cumulative snapshots, never add per-token timings or count text chunks.
// Native tool summaries already aggregate completed passes, including missing coverage.
export function mergeStats(state: ChatMetrics, chunk: StatsChunk, engine?: string) {
  const { usage, timings: t } = chunk
  if (chunk.type === 'bq_tool_usage') {
    state.tokens = state.input = state.decodeMs = state.decodeTps = undefined
    state.partial = chunk.partial || undefined
    state.estimated = undefined
  }
  state.input =
    count(usage?.prompt_tokens) ?? state.input ?? count((count(t?.prompt_n) ?? 0) + (engine === 'splash' ? 0 : count(t?.cache_n) ?? 0))
  const completion = count(usage?.completion_tokens)
  const predicted = count(t?.predicted_n)
  // Studio external tool summaries may contain just the last pass's timings.
  if (completion && (predicted || chunk.id === 'chatcmpl-external-tools') && completion !== predicted) {
    state.tokens = completion
    state.decodeMs = state.decodeTps = state.estimated = undefined
    return
  }
  const n = completion ?? predicted
  if (n && n !== state.tokens) {
    if (state.tokens) state.decodeMs = state.decodeTps = state.estimated = undefined
    state.tokens = n
  }
  if (!t || (t.predicted_ms != null && !positive(t.predicted_ms))) return
  state.decodeMs = positive(t.predicted_ms) ?? state.decodeMs
  const per = positive(t.predicted_per_token_ms)
  const rate = positive(t.predicted_per_second) ?? (per && positive(1000 / per))
  if (rate) {
    state.decodeTps = rate
    state.estimated = t.source === 'studio' || t.estimated === true || undefined
  } else if (
    !state.decodeTps && predicted && predicted > 1 && positive(t.predicted_ms) &&
    t.source == null && chunk.type !== 'bq_tool_usage'
  ) {
    const steps = engine === 'llama.cpp' ? predicted - 1 : engine === 'mlx-lm' ? predicted : 0
    state.decodeTps = positive((1000 * steps) / t.predicted_ms!)
    state.estimated = !!state.decodeTps || undefined
  }
}

// Existing Studio threads may have no bq object. Only use reported counts:
// timing.tokenCount can be a character estimate and firstTokenTime can be
// prefill time. Neither is sufficient evidence for a new measurement.
export interface StudioMetrics {
  serverTimings?: StatsChunk['timings']
  timing?: { totalStreamTime?: number }
  contextUsage?: { completionTokens?: number; promptTokens?: number }
}

export function studioMetrics(meta: StudioMetrics): ChatMetrics {
  const state: ChatMetrics = { elapsed: positive(meta.timing?.totalStreamTime) }
  mergeStats(state, {
    timings: meta.serverTimings,
    usage: {
      completion_tokens: meta.contextUsage?.completionTokens,
      prompt_tokens: meta.contextUsage?.promptTokens,
    },
  })
  return state
}

export function metricsText(stats?: ChatMetrics) {
  if (!stats) return ''
  const tokens = count(stats.tokens)
  const elapsed = positive(stats.elapsed)
  const first = stats.firstMs
  const rate = stats.decodeMs == null || positive(stats.decodeMs) ? positive(stats.decodeTps) : undefined
  const average = !stats.partial && tokens && elapsed ? positive((tokens / elapsed) * 1000) : undefined
  return [
    tokens && (stats.partial ? '已统计 ' : '') + tokens + ' tokens',
    rate
      ? (stats.estimated ? '约 ' : '') + rate.toFixed(1) + ' tok/s'
      : average && '整轮均速 ' + average.toFixed(1) + ' tok/s',
    first != null && Number.isFinite(first) && first >= 0 && (!elapsed || first <= elapsed)
      ? '首字 ' + (first / 1000).toFixed(1) + 's'
      : '',
    elapsed && '总耗时 ' + (elapsed / 1000).toFixed(1) + 's',
  ]
    .filter(Boolean)
    .join(' · ')
}
