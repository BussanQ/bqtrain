import test from 'node:test'
import assert from 'node:assert/strict'
import { acceptEvent, settleMessage, turnMetrics } from './events.ts'
import { mergeStats, metricsText, legacyMetrics } from './metrics.ts'
import { readHistory } from './history.ts'

const original = () => ({
  id: 'a',
  threadId: 't',
  role: 'assistant',
  content: [],
  createdAt: 1000,
  metadata: { generationRunId: 'g' },
})
const delta = (d) => ({ choices: [{ delta: d }] })
const timing = (rate) => ({ timings: { predicted_n: 101, predicted_ms: 2000, predicted_per_second: rate } })
const expected = (rate) => `101 tokens · ${rate} tok/s · 首字 3.5s · 总耗时 5.5s`

test('持久流用原始事件时间，按序去重，保留思考首字、解码速度与稀疏用量', () => {
  const m = original()
  const state = { seq: 0, status: 'queued' }
  const send = (seq, createdAt, payload) =>
    acceptEvent(m, state, JSON.stringify({ type: 'chunk', seq, createdAt, payload }), true)
  send(1, 1100, delta({ role: 'assistant' }))
  send(2, 1300, { type: 'status', text: 'running' })
  send(3, 1900, delta({ content: '  ' }))
  send(4, 2500, { type: 'generation_progress', phase: 'prefill', tok_per_s: 999 })
  assert.equal(metricsText(turnMetrics(state, 1000, undefined, true)), '')
  send(5, 4500, delta({ reasoning_content: '思考' }))
  send(5, 8999, delta({ reasoning_content: '思考' }))
  send(6, 4750, { type: 'generation_progress', phase: 'decode', tokens: 14, tok_per_s: 52 })
  assert.equal(metricsText(turnMetrics(state, 1000, undefined, true)), '14 tokens · 52.0 tok/s · 首字 3.5s')
  send(7, 5500, delta({ content: '回答' }))
  send(8, 6500, timing(50))
  send(9, 6500, { choices: [], usage: { prompt_tokens: 200, prompt_tokens_details: { cached_tokens: 35 } } })
  send(10, 6500, { usage: { completion_tokens: 0 }, timings: {} })
  const run = {
    id: 'g',
    status: 'completed',
    createdAt: 1000,
    startedAt: 1500,
    completedAt: 6500,
    lastEventSeq: 10,
  }
  const settled = settleMessage(m, m.content, state, run, 'GGUF')
  assert.equal(settled.metadata.bq.input, 200)
  assert.equal(settled.content[0].text, '  ')
  assert.equal(settled.content[1].text, '思考')
  assert.equal(metricsText(settled.metadata.bq), expected('50.0'))
  const backup = JSON.stringify({ threads: [{ id: 't' }], messages: [settled] })
  const reopened = readHistory(backup, 'backup.json').conversations[0].messages[0]
  assert.equal(metricsText(reopened.metadata.bq), expected('50.0'))
  assert.equal(reopened.metadata.bq.cached, 35)
})

test('独立流按通道计算，MLX 最终引擎速度替代实时采样，未完成帧不充当终值', () => {
  const lanes = [50, 50.5].map(() => ({ m: original(), state: { seq: 0, status: 'running' } }))
  const send = (i, at, chunk) => acceptEvent(lanes[i].m, lanes[i].state, JSON.stringify(chunk), false, at)
  send(0, 1000, delta({ content: '' }))
  send(1, 3000, { type: 'tool_status', content: '准备' })
  send(0, 3500, delta({ content: 'a' }))
  send(1, 3500, delta({ reasoning: 'b' }))
  send(1, 4500, { type: 'generation_progress', phase: 'decode', tokens: 51, tok_per_s: 50 })
  assert.equal(metricsText(turnMetrics(lanes[1].state, 0, undefined, true)), '51 tokens · 50.0 tok/s · 首字 3.5s')
  assert.equal(metricsText(turnMetrics(lanes[1].state, 0, 4500)), '首字 3.5s · 总耗时 4.5s')
  send(0, 5500, timing(50))
  send(1, 5500, { ...timing(50.5), usage: { completion_tokens: 101 } })
  for (const [i, rate] of ['50.0', '50.5'].entries())
    assert.equal(metricsText(turnMetrics(lanes[i].state, 0, 5500)), expected(rate))
})

test('缺失字段、旧记录、无效窗口和多轮不完整统计不会伪装成解码速度', () => {
  assert.equal(metricsText({ tokens: 101, elapsed: 5500 }), '101 tokens · 整轮均速 18.4 tok/s · 总耗时 5.5s')
  for (const elapsed of [0, -5, Infinity, NaN]) {
    assert.equal(metricsText({ elapsed, decodeMs: elapsed, decodeTps: 99, firstMs: -1, tokens: 0 }), '')
  }
  const state = { seq: 0, status: 'running' }
  const m = original()
  const send = (v) => acceptEvent(m, state, JSON.stringify(v), false)
  send(delta({ content: '没有事件时间的正文' }))
  send({ usage: { completion_tokens: 101 }, timings: { predicted_per_token_ms: 20 } })
  send({ usage: { prompt_tokens: 200 }, timings: { predicted_per_second: 0 } })
  assert.equal(metricsText(turnMetrics(state, 0, 5500)), '101 tokens · 50.0 tok/s · 总耗时 5.5s')
  send({ type: 'bq_tool_usage', usage: { completion_tokens: 101 }, partial: true, timings: {} })
  assert.equal(metricsText(turnMetrics(state, 0, 5500)), '已统计 101 tokens · 总耗时 5.5s')
  send({ type: 'bq_tool_usage', usage: { completion_tokens: 142 }, timings: {} })
  assert.equal(metricsText(turnMetrics(state, 0, 5500)), '142 tokens · 整轮均速 25.8 tok/s · 总耗时 5.5s')
  send({ timings: { predicted_per_second: 45.45, source: 'studio' } })
  assert.match(metricsText(turnMetrics(state, 0, 5500)), /约 45.5 tok\/s/)
})

test('Studio 外部工具将合计用量和末轮计时同帧发出时，只保留整轮均速', () => {
  const state = { seq: 0, status: 'running' }
  const m = original()
  acceptEvent(
    m,
    state,
    JSON.stringify({
      id: 'chatcmpl-external-tools',
      usage: { completion_tokens: 142 },
      ...timing(50),
    }),
    false
  )
  assert.equal(metricsText(turnMetrics(state, 0, 5500)), '142 tokens · 整轮均速 25.8 tok/s · 总耗时 5.5s')
})

test('旧 Studio 记录只采用可靠统计，忽略可能由字符数估计的 tokenCount 与预填充回退时间', () => {
  const timing = { totalStreamTime: 5500, tokenCount: 200, firstTokenTime: 900 }
  assert.equal(metricsText(legacyMetrics({ timing })), '总耗时 5.5s')
  assert.equal(
    metricsText(
      legacyMetrics({
        timing,
        contextUsage: { completionTokens: 101 },
        serverTimings: { predicted_n: 101, predicted_per_second: 50, predicted_ms: 2000 },
      })
    ),
    '101 tokens · 50.0 tok/s · 总耗时 5.5s'
  )
})

test('只对已知引擎的同帧解码窗口做标注推算，真实速率优先', () => {
  for (const [engine, label] of [
    ['llama.cpp', '约 50.0'],
    ['mlx-lm', '约 50.5'],
    [undefined, '整轮均速 18.4'],
  ]) {
    const m = original()
    const state = { seq: 0, status: 'running', engine }
    acceptEvent(m, state, JSON.stringify(timing(undefined)), false)
    assert.equal(metricsText(turnMetrics(state, 0, 5500)), `101 tokens · ${label} tok/s · 总耗时 5.5s`)
    acceptEvent(m, state, JSON.stringify(timing(49)), false)
    assert.equal(metricsText(turnMetrics(state, 0, 5500)), '101 tokens · 49.0 tok/s · 总耗时 5.5s')
  }
})

test('Splash 的 prompt_n 已包含缓存，推测解码只使用引擎报告的速率', () => {
  const stats = {}
  mergeStats(stats, { timings: { prompt_n: 42, cache_n: 27, predicted_n: 8, predicted_ms: 250 } }, 'splash')
  assert.equal(stats.input, 42)
  assert.equal(stats.decodeTps, undefined)
  mergeStats(stats, { timings: { predicted_n: 8, predicted_ms: 250, predicted_per_second: 20 } }, 'splash')
  mergeStats(stats, { usage: { completion_tokens: 8 } }, 'splash')
  assert.equal(stats.decodeTps, 20)
  assert.equal(stats.tokens, 8)
})

test('仅在要求详细数据时显示有效的输入、缓存、预填充速度和草稿采纳率', () => {
  const state = { seq: 0, status: 'completed' }
  mergeStats(
    state,
    { timings: { prompt_n: 300, prompt_ms: 500, cache_n: 4, draft_n: 10, draft_n_accepted: 0, predicted_n: 3 } },
    'llama.cpp'
  )
  const stats = turnMetrics(state, 1, 120)
  assert.match(metricsText(stats, true), /输入 304 · 缓存 4 · 预填充 600.0 tok\/s · 草稿采纳 0\/10 \(0.0%\)/)
  assert.doesNotMatch(metricsText(stats), /输入|缓存|预填充|采纳/)
  mergeStats(state, { type: 'bq_tool_usage', timings: { draft_n: 2, draft_n_accepted: 5 } })
  assert.doesNotMatch(metricsText(turnMetrics(state, 1, 120), true), /输入|缓存|预填充|采纳/)
})
