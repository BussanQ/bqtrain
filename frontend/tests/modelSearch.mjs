import assert from 'node:assert/strict'
import test from 'node:test'
import { modelSearch, rankModels } from '../src/models/modelSearch.ts'

// Reduced public catalog examples, ordered by downloads. Counts are synthetic.
function top(search, ids, count = 3) {
  const rows = ids.map((id, i) => ({ id, downloads: 1000 ** (ids.length - i) }))
  return rankModels(rows, search).slice(0, count).map((row) => row.id)
}

test('完整 ID 在 HF 保留，ModelScope 限定组织，显式作者不被覆盖', () => {
  const id = 'mlx-community/Qwen3.5-0.8B-4bit'
  assert.deepEqual(modelSearch(id, '', false), { search: id, author: '' })
  assert.deepEqual(modelSearch(id, '', true), { search: 'Qwen3.5-0.8B-4bit', author: 'mlx-community' })
  assert.equal(modelSearch(id, 'Other', true).author, 'Other')
  const ids = [
    'mlx-community/Qwen3.5-0.8B-OptiQ-4bit',
    'mlx-community/Qwen3.5-0.8B-MLX-4bit',
    'Other/Qwen3.5-0.8B-4bit',
    id,
  ]
  assert.equal(top(id.toUpperCase(), ids)[0], id)
})

test('按系列和版本召回，避免把 Qwen4-35B 中的 3 当成 Qwen3', () => {
  const popular = ['unsloth/Qwen4-35B-A3B-GGUF', 'AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF']
  const family = ['Qwen/Qwen3-0.6B', 'Qwen/Qwen3-8B', 'Qwen/Qwen3-TTS-12Hz-1.7B-Base']
  const { search } = modelSearch('qwen  3', '', false)
  assert.equal(search, 'qwen3')
  const candidates = [...popular, 'Qwen/Qwen3.8-27B', 'Qwen/Qwen3.5-4B', ...family]
  assert.deepEqual(top('qwen  3', candidates), family)
  assert.equal(top('qwen3.5', candidates)[0], 'Qwen/Qwen3.5-4B')
})

test('参数量和小数点不能被热门错配挤掉，大小写、空格和分隔符可混用', () => {
  const ids = [
    'unsloth/Qwen3.8-27B-GGUF',
    'unsloth/Qwen3.5-0.8B-GGUF',
    'mlx-community/Qwen3-32B-8bit',
    'Qwen/Qwen3-VL-8B-Instruct-GGUF',
    'Qwen/Qwen3-8B-GGUF',
    'unsloth/qwen3_8b_gguf',
  ]
  assert.deepEqual(top('qwen 3 8b gguf', ids), [ids[4], ids[5], ids[3]])
  assert.equal(top('Qwen3.5-0.8B', [...ids, 'Qwen/Qwen3.5-0.8B'])[0], 'Qwen/Qwen3.5-0.8B')
  assert.equal(modelSearch('qwen3_5_0_8b', '', true).search, 'qwen3.5-0.8b')
  const gguf = ['unsloth', 'ggml-org', 'lmstudio-community'].map((org) => org + '/Qwen3.5-0.8B-GGUF')
  for (const input of ['qwen 3.5  0.8b gguf', 'QWEN3.5_0.8B_GGUF', 'Qwen 3.5 0.8 B gguf']) {
    assert.deepEqual(top(input, ['turintech/Qwen3.5-0.8B-Artemis-GGUF', ...gguf]), gguf)
  }
  assert.equal(modelSearch('qwen 3.5  0.8b gguf', '', false).search, 'qwen3.5-0.8b-gguf')
})

test('MLX 可来自名称、作者、库或标签，部分输入仍保留候选', () => {
  const rows = [
    { id: 'Other/Qwen3.5-8B-MLX', downloads: 1e9 },
    { id: 'Other/Qwen3.5-0.8B', library_name: 'mlx' },
    { id: 'mlx-community/Qwen3.5-0.8B-4bit' },
    { id: 'Other/Qwen3.5-0.8B-8bit', tags: ['MLX'] },
    { id: 'Other/Qwen3.5-0.8B-MLX-4bit' },
  ]
  const result = rankModels(rows, 'qwen 3.5 0.8b mlx')
  assert.deepEqual(result, [rows[4], rows[1], rows[2], rows[3], rows[0]])
  assert.equal(rankModels(rows, 'qwen3.5-0.8b-ml')[0], rows[4])
  assert.equal(rankModels(rows, 'qwen3.5-0.8').length, rows.length)
})
