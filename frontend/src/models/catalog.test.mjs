import test from 'node:test'
import assert from 'node:assert/strict'
import {
  datasetExtensions,
  datasetTrainParams,
  infrastructure,
  jobKey,
  mergeInventory,
  repoId,
  selectedVariant,
  transferEndpoints,
  transferVariant,
} from './catalog.ts'
import { launchBody, memoryQuote, readLaunch, storedPreferences, adapterRows, changeAdapter } from './launch.ts'

test('repository parsing accepts Hub pages and rejects local paths, credentials and invalid IDs', () => {
  assert.equal(repoId('https://huggingface.co/datasets/org/repo/tree/main'), 'org/repo')
  assert.equal(repoId('https://www.modelscope.cn/models/Org/Item-3.0'), 'Org/Item-3.0')
  for (const value of [
    '/Users/dev/weights',
    'a/../other',
    '/repo',
    'https://example.org/a/b',
    'a/.b',
    'a/b-',
    'org/b--c',
    'https://token@huggingface.co/a/b',
  ])
    assert.equal(repoId(value), '')
})

test('cache inventory stays scoped to a physical copy and keeps opaque load IDs', () => {
  const a = {
    id: 'org/model',
    model_id: 'org/model',
    inventory_id: 'snapshot:a',
    display_name: 'Model',
    path: '/root/a',
    source: 'hf_cache',
    model_format: 'gguf',
  }
  const rows = mergeInventory(
    [a],
    [
      {
        repo_id: a.id,
        inventory_id: 'snapshot:a',
        model_format: 'gguf',
        cache_path: a.path,
        size_bytes: 10,
        load_id: 'ref:A',
      },
      {
        repo_id: a.id,
        inventory_id: 'snapshot:b',
        model_format: 'gguf',
        cache_path: '/root/b',
        size_bytes: 15,
        load_id: 'ref:B',
      },
    ]
  )
  assert.equal(rows.length, 2)
  assert.equal(rows[0].load_id, 'ref:A')
  assert.equal(rows[1].cache_path, '/root/b')
  assert.equal(rows[1].load_id, 'ref:B')
  assert.equal(a.load_id, undefined)
  assert.equal(infrastructure(a, { exact_ids: ['org/model'], needles: [], exact_paths: [] }), true)
  assert.equal(infrastructure(a, { exact_ids: ['other/model'], needles: [], exact_paths: [] }), false)
})

test('training receives the cached checkpoint path, updates retain the repository cache root', () => {
  const root = '/cache/hub/models--org--demo'
  const path = root + '/snapshots/deadbeef/4-bit'
  const [row] = mergeInventory(
    [],
    [{ repo_id: 'org/demo', path, load_id: path, cache_path: root, model_format: 'mlx' }]
  )
  assert.equal(row.path, path)
  assert.equal(row.cache_path, root)
  assert.equal(row.model_format, 'mlx')
})

test('download generations use distinct keys and progress channels for GGUF, MLX and subset transfers', () => {
  const repo_id = 'org/name'
  const mlx = { repo_id, scope_id: 'mlx' }
  assert.notEqual(jobKey(mlx), jobKey({ repo_id }))
  assert.equal(transferVariant(mlx), '@mlx')
  let urls = transferEndpoints('models', mlx, 40)
  assert.match(urls.status, /gguf_variant=%40mlx/)
  assert.match(urls.progress, /^\/api\/models\/download-progress\?.*mlx_load=true/)
  urls = transferEndpoints('models', { repo_id, scope_id: 'subset' }, 200)
  assert.equal(urls.progress, undefined)
  assert.match(urls.status, /gguf_variant=%40subset/)
  urls = transferEndpoints('models', { repo_id, gguf_variant: 'Q4_K_M', engram_precision: 'q8_0' }, 40)
  assert.match(urls.progress, /gguf-download-progress\?.*variant=Q4_K_M.*engram_precision=q8_0.*expected_bytes=40/)
  assert.match(transferEndpoints('datasets', { repo_id }, 0).progress, /^\/api\/hub\/datasets\/download-progress/)
})

test('selected GGUF favors installed variants and skips cleanup-only placeholders', () => {
  const result = {
    variants: [
      { quant: 'missing', cleanable: true },
      { quant: 'recommended' },
      { quant: 'ready', downloaded: true },
    ],
    default_variant: 'recommended',
  }
  assert.equal(selectedVariant(result), 'ready')
  assert.equal(selectedVariant(result, 'missing'), 'ready')
  assert.equal(selectedVariant(result, 'recommended'), 'recommended')
  assert.equal(selectedVariant({ variants: [] }), '')
})

test('dataset uploads include text, tabular and Arrow formats', () => {
  assert.deepEqual(datasetExtensions, ['.csv', '.json', '.jsonl', '.parquet', '.tsv', '.txt', '.arrow'])
})

test('dataset forwarding preserves the exact cached source, split and suggested mapping', () => {
  const dataset = {
    id: 'org/data',
    local: { source: 'cache', load_cache_path: 'ref:snapshot', cache_path: 'ref:root' },
  }
  assert.deepEqual(
    datasetTrainParams(dataset, 'en', 'train', { is_audio: true, suggested_mapping: { audio: 'wave' } }),
    {
      dataset: dataset.id,
      subset: 'en',
      train_split: 'train',
      dataset_local_path: 'ref:snapshot',
      mode: 'audio',
      mapping: '{"audio":"wave"}',
    }
  )
})

test('launch settings round trip across preference, load and memory quote formats', () => {
  const prefs = readLaunch({
    kv_cache_dtype: 'q8_0',
    gpu_ids: [0, 2],
    tensor_split: [3, 2],
    llama_extra_args: ['--top-k', '20'],
  })
  prefs.max_seq_length = 8192
  const body = launchBody(prefs)
  assert.deepEqual(body.gpu_ids, [0, 2])
  assert.deepEqual(body.tensor_split, [3, 2])
  assert.deepEqual(body.llama_extra_args, ['--top-k', '20'])
  const stored = storedPreferences(body, { untouched: true }, 'org/name:Q4_K_M')
  assert.equal(stored.untouched, true)
  assert.equal(stored.kv_cache_dtype, 'q8_0')
  assert.deepEqual(readLaunch(stored), prefs)
  assert.equal(memoryQuote(body).n_ctx, 8192)
  assert.deepEqual(memoryQuote(body).selected_gpu_ids, [0, 2])
})

test('invalid GPU placement and batch settings fail before being submitted', () => {
  for (const patch of [
    { gpu_ids: '-1' },
    { gpu_ids: '0,0' },
    { gpu_ids: '2,' },
    { gpu_ids: '0,1', tensor_split: '0,0' },
    { gpu_ids: '2,3', tensor_split: '1' },
    { n_batch: 32, n_ubatch: 64 },
  ]) {
    assert.throws(() => launchBody({ ...readLaunch(), ...patch }))
  }
})

test('Splash allows automatic draft matching and isolates runtime flags across engine changes', () => {
  const prefs = readLaunch({
    engine: 'splash',
    llama_extra_args: ['--seed', '1'],
    chat_template_override: 'custom',
  })
  assert.equal(launchBody(prefs).splash_draft, '')
  assert.equal(storedPreferences(launchBody(prefs), { splash_draft: '/manual' }, 'target').splash_draft, '')
  Object.assign(prefs, { splash_draft: '/draft', splash_memory_gib: 24, max_seq_length: 4096, n_parallel: 2 })
  const body = launchBody(prefs)
  assert.deepEqual(body, {
    engine: 'splash',
    splash_draft: '/draft',
    splash_memory_gib: 24,
    max_seq_length: 4096,
    n_parallel: 2,
  })
  const saved = storedPreferences(body, { unrelated: true }, 'target')
  assert.equal(saved.unrelated, true)
  assert.deepEqual(launchBody(readLaunch(saved)), body)
  prefs.engine = 'llama.cpp'
  assert.equal('splash_draft' in launchBody(prefs), false)
  assert.equal('splash_memory_gib' in launchBody(prefs), false)
  assert.deepEqual(launchBody(prefs).llama_extra_args, ['--seed', '1'])
})

test('managed engines keep device and runtime flags scoped to a single engine', () => {
  const options = readLaunch({
    engine: 'vllm',
    gpu_ids: [1, 0],
    engine_precision: 'fp8',
    engine_parallelism: 'data',
    engine_kv_cache_dtype: 'fp8',
    engine_seed: 0,
    engine_gpu_memory_utilization: 0.7,
    engine_mtp: 'on',
    engine_parallel_requests: 4,
    npu_img_pre_resize: 0,
    npu_power_mode: 'balanced',
    npu_family: 'qwen3vl',
    llama_extra_args: ['--lora', 'a.gguf'],
    tensor_split: [8, 4],
    max_seq_length: 8192,
  })
  const v = launchBody(options)
  assert.deepEqual(v.gpu_ids, [1, 0])
  assert.equal(v.engine_parallelism, 'data')
  assert.equal(v.engine_seed, 0)
  for (const key of ['engine_mtp', 'npu_power_mode', 'llama_extra_args', 'tensor_split'])
    assert.equal(key in v, false)
  const s = launchBody({ ...options, engine: 'strata' })
  assert.equal(s.engine_mtp, 'on')
  assert.equal(s.engine_precision, undefined)
  const f = launchBody({ ...options, engine: 'flm' })
  assert.equal(f.npu_img_pre_resize, 0)
  assert.equal(f.npu_family, 'qwen3vl')
  assert.equal(f.engine_seed, undefined)
  assert.equal(f.gpu_ids, undefined)
  assert.equal(launchBody({ ...options, engine: 'lemonade' }).npu_power_mode, undefined)
})

test('GGUF adapter edits preserve other adapters and raw tuning parameters', () => {
  const raw = '--seed\n71\n--lora\n/model a.gguf\n--lora-scaled\n/blue.gguf\n-0.25\n--top-k\n37'
  const { rows } = adapterRows(raw)
  assert.deepEqual(
    rows.map((r) => r.scale),
    [1, -0.25]
  )
  const next = changeAdapter(raw, rows[0].index, 0)
  const after = adapterRows(next)
  assert.deepEqual(
    after.rows.map((r) => r.scale),
    [0, -0.25]
  )
  assert.equal(
    changeAdapter(next, after.rows[1].index),
    '--seed\n71\n--lora-scaled\n/model a.gguf\n0\n--top-k\n37'
  )
})

test('device order preserves tensor weights, resets invalid pairs and roundtrips through load settings', async () => {
  const { readDeviceLayout, updateDeviceLayout } = await import('./launchDevices.ts')
  const read = (v) => readDeviceLayout(v.ids, v.shares)
  let next = updateDeviceLayout([], { select: 2 })
  next = updateDeviceLayout(read(next), { select: 0 })
  next = updateDeviceLayout(read(next), { id: 2, weight: 3 })
  assert.deepEqual(next, { ids: '2, 0', shares: '3, 1' })
  next = updateDeviceLayout(read(next), { move: 0, offset: -1 })
  assert.deepEqual(next, { ids: '0, 2', shares: '1, 3' })
  const settings = launchBody({ ...readLaunch(), gpu_ids: next.ids, tensor_split: next.shares })
  assert.deepEqual(settings.gpu_ids, [0, 2])
  assert.deepEqual(settings.tensor_split, [1, 3])
  assert.equal(updateDeviceLayout(read(next), { select: 0 }).shares, '')
  assert.equal(updateDeviceLayout(read(next), { reset: true }).shares, '')
  assert.equal(readDeviceLayout('0,0', '1,2'), undefined)
  assert.equal(readDeviceLayout('0,1', '1'), undefined)
  assert.equal(readDeviceLayout('0,1', '-1,1'), undefined)
})

test('MLX acceleration settings survive profiles and stay isolated from other engines', () => {
  const prefs = readLaunch({
    engine: 'mlx-lm',
    mlx_ple_offload: '0.4',
    mlx_expert_offload: 'auto',
    mlx_preserve_dtype: true,
    mlx_fast_verify: true,
    spec_draft_model: 'draft',
    mlx_ane_prefill: true,
  })
  const body = launchBody(prefs)
  assert.equal(body.mlx_ple_offload, 0.4)
  assert.equal(body.mlx_expert_offload, 'auto')
  assert.equal(memoryQuote(body).mlx_ane_prefill, true)
  assert.deepEqual(launchBody(readLaunch(storedPreferences(body, {}, 'model'))), body)
  for (const engine of ['mlx-vlm', 'llama.cpp', 'transformers', 'splash']) {
    const other = launchBody({ ...prefs, engine })
    assert.equal(other.mlx_ple_offload, undefined)
    assert.equal(other.mlx_fast_verify, undefined)
    assert.equal(other.mlx_ane_prefill, undefined)
  }
  for (const mlx_expert_offload of [' ', '0x1', '1.5', -0.5, 'NaN', 'offf']) {
    assert.throws(() => launchBody({ ...prefs, mlx_expert_offload }))
  }
  assert.throws(() => launchBody({ ...prefs, mlx_int8_prefill: true }))
  assert.throws(() => launchBody({ ...prefs, spec_draft_model: ' ' }))
  const low = launchBody({ ...prefs, text_precision: 'int4' })
  assert.equal(low.mlx_expert_offload, 'off')
  assert.equal(low.mlx_ane_prefill, false)
  assert.equal(low.mlx_preserve_dtype, false)
})
