import assert from 'node:assert/strict'
import test from 'node:test'
import { fitsQuant, fitsRepo, modelSegments } from './capacity.ts'
test('只过滤已知权重本身超出容量的未缓存仓库或版本', () => {
  const device = { total: 500, cached: ['user/local'] }
  const large = {
    id: 'user/demo',
    siblings: [
      { rfilename: 'model-Q5.gguf', size: 701 },
      { rfilename: 'model-Q4.gguf', size: 600 },
      { rfilename: 'config.json', size: 20 },
    ],
  }
  assert.equal(fitsRepo(device, large), false)
  assert.equal(fitsRepo(device, { ...large, id: 'user/local' }), true)
  assert.equal(fitsRepo(device, { ...large, siblings: [...large.siblings, { rfilename: 'small.gguf' }] }), true)
  assert.equal(fitsRepo(device, { id: 'heavy', usedStorage: 1e15 }), true)
  assert.equal(fitsQuant(device.total, { downloaded: true, size_bytes: 600 }), true)
  assert.equal(fitsQuant(device.total, { downloaded: false, size_bytes: 600 }), false)
})
test('草稿权重是权重总量的一部分，分段不可超出整个进度条', () => {
  const parts = modelSegments({ weights_bytes: 40, draft_bytes: 10, total_bytes: 80, kv_bytes: 30 }, 100)
  assert.deepEqual(
    parts.map((p) => p.size),
    [30, 30, 10, 10]
  )
  assert.equal(
    parts.reduce((n, p) => n + p.width, 0),
    80
  )
  assert.deepEqual(
    modelSegments({ weights_bytes: 100, total_bytes: 60 }, 75).map((p) => p.width),
    [100]
  )
})
