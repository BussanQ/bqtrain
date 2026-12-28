/** Durations in milliseconds. The engine owns the decode window and numerator. */
export interface ChatMetrics {
  cached?: number
  completedAt?: number
  promptMs?: number
  promptTps?: number
  drafted?: number
  accepted?: number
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
  usage?: {
    prompt_tokens?: number
    completion_tokens?: number
    prompt_tokens_details?: { cached_tokens?: number }
  }
  timings?: {
    predicted_n?: number
    predicted_ms?: number
    predicted_per_second?: number
    predicted_per_token_ms?: number
    prompt_n?: number
    prompt_ms?: number
    prompt_per_second?: number
    draft_n?: number
    draft_n_accepted?: number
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
    state.promptMs = state.promptTps = state.drafted = state.accepted = undefined
    state.cached = state.tokens = state.input = state.decodeMs = state.decodeTps = undefined
    state.partial = chunk.partial || undefined
    state.estimated = undefined
  }
  state.input =
    count(usage?.prompt_tokens) ??
    state.input ??
    count((count(t?.prompt_n) ?? 0) + (engine === 'splash' ? 0 : (count(t?.cache_n) ?? 0)))
  const cached = count(usage?.prompt_tokens_details?.cached_tokens) ?? count(t?.cache_n)
  if (cached && state.input) state.cached = Math.min(cached, state.input)
  if (t) {
    const prompt = count(t.prompt_n)
    state.promptMs = positive(t.prompt_ms) ?? state.promptMs
    state.promptTps =
      positive(t.prompt_per_second) ??
      (prompt && state.promptMs ? positive((1000 * prompt) / state.promptMs) : state.promptTps)
    const drafted = count(t.draft_n)
    const accepted = t.draft_n_accepted
    if (drafted && accepted != null && Number.isSafeInteger(accepted) && accepted >= 0 && accepted <= drafted) {
      state.drafted = drafted
      state.accepted = accepted
    }
  }
  const completion = count(usage?.completion_tokens)
  const predicted = count(t?.predicted_n)
  // Legacy external tool summaries may contain just the last pass's timings.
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
    !state.decodeTps &&
    predicted &&
    predicted > 1 &&
    positive(t.predicted_ms) &&
    t.source == null &&
    chunk.type !== 'bq_tool_usage'
  ) {
    const steps = engine === 'llama.cpp' ? predicted - 1 : engine === 'mlx-lm' ? predicted : 0
    state.decodeTps = positive((1000 * steps) / t.predicted_ms!)
    state.estimated = !!state.decodeTps || undefined
  }
}

// Existing legacy threads may have no bq object. Only use reported counts:
// timing.tokenCount can be a character estimate and firstTokenTime can be
// prefill time. Neither is sufficient evidence for a new measurement.
export interface LegacyMetrics {
  serverTimings?: StatsChunk['timings']
  timing?: { totalStreamTime?: number }
  contextUsage?: { completionTokens?: number; promptTokens?: number }
}

export function legacyMetrics(meta: LegacyMetrics): ChatMetrics {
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

export function metricsText(stats?: ChatMetrics, details = false, tr = (s: string) => s) {
  if (!stats) return ''
  const tokens = count(stats.tokens)
  const elapsed = positive(stats.elapsed)
  const first = stats.firstMs
  const rate = stats.decodeMs == null || positive(stats.decodeMs) ? positive(stats.decodeTps) : undefined
  const average = !stats.partial && tokens && elapsed ? positive((tokens / elapsed) * 1000) : undefined
  const input = count(stats.input),
    cached = count(stats.cached),
    prompt = positive(stats.promptTps),
    drafted = count(stats.drafted)
  const accepted = stats.accepted
  return [
    details && input && tr('输入') + ' ' + input,
    details && cached && input && cached <= input && tr('缓存') + ' ' + cached,
    details && prompt && tr('预填充') + ' ' + prompt.toFixed(1) + ' tok/s',
    details &&
      drafted &&
      accepted != null &&
      Number.isSafeInteger(accepted) &&
      accepted >= 0 &&
      accepted <= drafted &&
      tr('草稿采纳') + ' ' + accepted + '/' + drafted + ' (' + ((100 * accepted) / drafted).toFixed(1) + '%)',
    tokens && (stats.partial ? tr('已统计') + ' ' : '') + tokens + ' tokens',
    rate
      ? (stats.estimated ? tr('约') + ' ' : '') + rate.toFixed(1) + ' tok/s'
      : average && tr('整轮均速') + ' ' + average.toFixed(1) + ' tok/s',
    first != null && Number.isFinite(first) && first >= 0 && (!elapsed || first <= elapsed)
      ? tr('首字') + ' ' + (first / 1000).toFixed(1) + 's'
      : '',
    elapsed && tr('总耗时') + ' ' + (elapsed / 1000).toFixed(1) + 's',
  ]
    .filter(Boolean)
    .join(' · ')
}
