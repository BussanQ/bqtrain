import { test } from 'node:test'
import assert from 'node:assert/strict'
import { scheduleDraft, toSchedule } from '../src/workspace/schedule.ts'
import { EventDecoder } from '../src/events.ts'

test('an SSE message can cross any CRLF or UTF-8 boundary', () => {
  const stream = ': ping\r\nevent: chunk\r\ndata: 一\r\ndata: 二🚀\r\n\r\ndata: [DONE]'
  const bytes = new TextEncoder().encode(stream)
  for (let i = 0; i < bytes.length; i++) {
    const result = []
    const decoder = new EventDecoder((data, event) => result.push([event, data]))
    const text = new TextDecoder()
    decoder.push(text.decode(bytes.slice(0, i), { stream: true }))
    decoder.push(text.decode(bytes.slice(i)), true)
    assert.deepEqual(result, [
      ['chunk', '一\n二🚀'],
      ['message', '[DONE]'],
    ])
  }
})
test('editing and saving preserves each supported schedule without stale form fields', () => {
  for (const wire of [
    { kind: 'once', at: '2029-02-01T00:00' },
    { kind: 'hourly', hours: 4, between: ['07:00', '23:30'], days: [1, 3, 5] },
    { kind: 'hourly', hours: 24 },
    { kind: 'daily', time: '12:34' },
    { kind: 'weekly', time: '09:00', days: [2, 7], every: 2, start: '2028-01-01', until: '2028-12-31' },
    { kind: 'monthly', time: '21:00', day: 31 },
  ])
    assert.deepEqual(toSchedule(scheduleDraft(wire)), wire)
})
test('inconsistent recurring windows give local validation errors', () => {
  const draft = scheduleDraft({ kind: 'hourly', hours: 1, between: ['12:00', '09:00'] })
  assert.throws(() => toSchedule(draft), /结束时间/)
  assert.throws(() => toSchedule({ ...draft, kind: 'weekly', days: [] }), /至少/)
  assert.throws(
    () => toSchedule({ ...draft, kind: 'daily', every: 2, start: '2028-02-03', until: '2028-02-01' }),
    /结束日期/
  )
})
import { ActivityCursor } from '../src/workspace/activity.ts'
test('task notices handle inclusive time cursors, duplicate pages, and notify filters', () => {
  const cursor = new ActivityCursor()
  const page = { now: 42, more: false, runs: [], activeRuns: 0 }
  assert.deepEqual(cursor.push(page), [])
  assert.equal(cursor.since, 42)
  const row = (id, taskNotify, status = 'succeeded') => ({ id, taskNotify, status, finishedAt: 43 })
  const first = [row('silent', 'none'), row('a', 'all'), row('b', 'failures')]
  assert.deepEqual(
    cursor.push({ ...page, now: 44, more: true, runs: first }).map((r) => r.id),
    ['a']
  )
  assert.equal(cursor.since, 43)
  assert.deepEqual(
    cursor.push({ ...page, now: 44, runs: [...first, row('fail', 'failures', 'failed')] }).map((r) => r.id),
    ['fail']
  )
  assert.equal(cursor.since, 44)
  assert.deepEqual(cursor.push({ ...page, now: 45, runs: first }), [])
})
