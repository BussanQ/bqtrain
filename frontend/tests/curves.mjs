import test from 'node:test'
import assert from 'node:assert/strict'
import {
  curves,
  defaultCurves,
  percentile,
  combineMetrics,
  windowStart,
  smoothPoints,
} from '../src/training/curve.ts'
import { metrics, csv } from '../src/training/metrics.ts'

test('平滑先于截取范围，峰值裁剪与对数显示不影响原始导出', () => {
  const input = [
    [1, 3],
    [3, 5],
    [4, 0],
    [8, 101],
  ]
  const series = { loss: input }
  const config = defaultCurves()
  config.average = true
  config.smooth = true
  config.loss = { log: true, clip: 95 }
  config.smoothing = 0.5
  const before = csv(series)
  const lines = curves('loss', [{ name: 'A', data: input }], config, 3)
  assert.equal(lines.omitted, 1)
  assert.equal(lines.clipped, 1)
  assert.ok(Math.abs(lines.limit - 96.2) < 1e-7)
  assert.equal(lines.lines.length, 3)
  assert.deepEqual(lines.lines[1].data, smoothPoints(input, 0.5, 1).slice(1))
  assert.deepEqual(lines.lines[1].data, [
    [3, 4],
    [4, 2],
    [8, 51.5],
  ])
  assert.ok(Math.abs(lines.lines[2].value - 106 / 3) < 1e-8)
  assert.equal(csv(series), before)
  assert.equal(
    percentile(
      [
        [
          [1, 0],
          [2, -0.1],
          [3, 3],
        ],
      ],
      config.loss
    ),
    undefined
  )
  assert.equal(windowStart(series, { loss: [[12, 1]] }, 5), 8)
  assert.equal(windowStart(series, undefined, 0), 0)
})
test('独立验证步号、同一步合并、GRPO 与偏好指标', () => {
  const tail = metrics(
    {
      steps: [8, 10],
      loss: [4, 2],
      video_loss: [0.3],
      video_loss_steps: [9],
      rl: [{ step: 10, 'rewards/chosen': 0.5, 'rewards/rejected': -0.1, 'completions/mean_length': 10 }],
    },
    { step: 12, loss: 2, metric_steps: { loss: 10 }, eval_loss: 3 }
  )
  assert.deepEqual(tail.loss, [
    [8, 4],
    [10, 2],
  ])
  assert.deepEqual(tail.eval_loss, [[12, 3]])
  assert.deepEqual(tail.video_loss, [[9, 0.3]])
  assert.deepEqual(tail.chosen_reward, [[10, 0.5]])
  assert.deepEqual(tail.rejected_reward, [[10, -0.1]])
  assert.deepEqual(tail.completion_length, [[10, 10]])
  const merged = combineMetrics(
    {
      loss: [
        [1, 8],
        [8, 3],
      ],
      lr: [[4, 0.1]],
    },
    tail
  )
  assert.deepEqual(merged.loss, [
    [1, 8],
    [8, 4],
    [10, 2],
  ])
  assert.deepEqual(merged.lr, [[4, 0.1]])
  const cfg = defaultCurves()
  cfg.loss.log = true
  assert.equal(
    curves(
      'loss',
      [
        {
          name: 'A',
          data: [
            [1, -1],
            [2, 0],
          ],
        },
      ],
      cfg,
      0
    ).visible,
    0
  )
})
