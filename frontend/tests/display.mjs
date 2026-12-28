import test from 'node:test'
import assert from 'node:assert/strict'
import { clockOnly, configureDisplay, dayOnly, temperature } from '../src/formatting.ts'
import { gpuMemory, gpuReadings, processShare, plot } from '../src/workspace/monitorMath.ts'
test('跨天时区、十二与二十四小时制和温度单位', () => {
  const options = { locale: 'en', zone: 'UTC', cycle: '24', fahrenheit: false }
  configureDisplay(() => options)
  const stamp = '2026-06-21T23:04:05.000Z'
  assert.equal(clockOnly(stamp, true), '23:04:05')
  const before = dayOnly(stamp)
  options.zone = 'Asia/Shanghai'
  options.cycle = '12'
  assert.notEqual(dayOnly(stamp), before)
  assert.match(clockOnly(stamp), /^07:04.*AM$/)
  assert.equal(temperature(10), '10.0 °C')
  options.fahrenheit = true
  assert.equal(temperature(10), '50.0 °F')
})
test('按时间范围绘图并保留峰值，进程内存按进程号去重', () => {
  const series = [
    { time: 1, value: 80 },
    { time: 100000, value: 70 },
    { time: 129999, value: 80 },
    { time: 130000, value: 40 },
  ]
  assert.equal(plot(series, 130000, 1), '94,16.00 187,12.00')
  assert.equal(plot(series, 130000, 5).split(' ').length, 3)
  const parts = processShare(
    100,
    80,
    [
      { pid: 1, rss_bytes: 12 },
      { pid: 2, rss_bytes: 30 },
      { pid: 2, rss_bytes: 30 },
    ],
    [{ pid: 2, name: 'model' }],
    true
  )
  assert.deepEqual(
    parts.map((item) => item.size),
    [30, 12, 38, 20]
  )
})

test('自动季节主题按本地日历切换，手动选择不受日期影响', async () => {
  const { packFor, festivalGreeting } = await import('../src/seasons.ts')
  for (const [month, day, expected] of [
    [11, 30, undefined],
    [12, 1, 'cedar'],
    [1, 6, 'cedar'],
    [1, 7, 'glacier'],
    [2, 29, 'glacier'],
    [3, 1, undefined],
  ]) {
    const date = new Date(2028, month - 1, day, 12)
    assert.equal(packFor('auto', date), expected)
    assert.equal(packFor('night', date), 'night')
  }
  assert.equal(festivalGreeting('glacier', new Date(2028, 0, 1)), '新年快乐')
})

test('拖动和八个边缘的缩放均不越出可视区，防止重载后复用旧身份', async () => {
  const { fitPanel, residentKey } = await import('../src/workspace/monitorMath.ts')
  const box = { x: 64, y: 64, w: 290, h: 142 }
  assert.deepEqual(fitPanel('', box, 5, -2, 900, 600), { ...box, x: 69, y: 62 })
  assert.deepEqual(fitPanel('ne', box, 80, -12, 900, 600), { ...box, y: 52, w: 370, h: 154 })
  assert.deepEqual(fitPanel('sw', box, 10, 54, 900, 600), { ...box, x: 74, w: 280, h: 196 })
  for (const edge of ['', 's', 'n', 'e', 'w', 'ne', 'nw', 'se', 'sw'])
    for (const dx of [-1000, 10, 1000])
      for (const dy of [-1000, 5, 1000])
        for (const vw of [191, 800]) {
          const { x, y, w, h } = fitPanel(edge, box, dx, dy, vw, 500)
          assert.ok(x >= 8 && y >= 8 && x + w <= vw - 8 && y + h <= 492 && w >= Math.min(240, vw - 16) && h >= 94)
        }
  const model = { id: 'a', pid: 12, quant: 'q4' }
  assert.notEqual(residentKey({ ...model, instance: 'now' }), residentKey({ ...model, instance: 'before' }))
  assert.notEqual(residentKey(model), residentKey({ ...model, quant: 'q8' }))
})

test('GPU 统一内存只取设备计数，独立处理零值、推荐工作集与旧版系统内存', () => {
  const card = {
    shared_memory: true,
    gpu_utilization_pct: 0,
    gpu_memory_in_use_bytes: 0,
    gpu_memory_allocated_bytes: 2 ** 29,
    metal_recommended_working_set_bytes: 10 * 2 ** 30,
    vram_total_gb: 64,
    vram_used_gb: 31,
    vram_free_gb: 33,
  }
  const [gpu] = gpuReadings({ gpu: { devices: [card] } })
  assert.equal(gpu.utilization, 0)
  assert.equal(gpuMemory(gpu.used), '0.00 GiB')
  assert.equal(gpuMemory(gpu.allocated), '0.50 GiB')
  assert.equal(gpu.budget, 10)
  for (const key of ['total', 'free', 'percent']) assert.equal(gpu[key], undefined)
  const [legacy] = gpuReadings({ device_backend: 'mlx', gpu: { devices: [{ vram_used_gb: 31 }] } })
  assert.equal(gpuMemory(legacy.used), '—')
  assert.deepEqual(gpuReadings({ gpu: { devices: [] } }), [])
})

test('多卡显存和趋势图按设备计量，过期与无效采样不显示为零', () => {
  const sample = {
    sampled_at: 9500,
    gpu: {
      sampled_at: 7000,
      devices: [
        { index: 0, gpu_utilization_pct: 132, vram_total_gb: 8, vram_used_gb: 9, power_draw_w: Infinity },
        { index: 1, gpu_utilization_pct: 60, vram_total_gb: 16, vram_used_gb: 4, vram_free_gb: 11 },
      ],
    },
  }
  const [bad, good] = gpuReadings(sample)
  assert.equal(bad.used, undefined)
  assert.equal(bad.utilization, undefined)
  assert.equal(bad.power, undefined)
  assert.equal(good.percent, 25)
  assert.equal(good.utilization, 60)
  assert.equal(plot([{ time: good.time, value: good.used }], 7000, 1, good.total), '187,34.00')
  assert.equal(gpuReadings(sample, true)[1].used, undefined)
  sample.sampled_at = 15000
  const stale = gpuReadings(sample)[1]
  assert.equal(stale.total, 16)
  assert.equal(stale.used, undefined)
  assert.equal(stale.utilization, undefined)
})
