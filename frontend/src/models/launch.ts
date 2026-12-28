// API field names differ slightly between persisted overrides, a memory quote
// and the runtime load request. Keep conversion here so the quote matches load.
export interface LaunchPreferences {
  splash_draft: string
  splash_memory_gib?: number
  engine: string
  engine_precision: string
  engine_parallelism: string
  engine_kv_cache_dtype: string
  engine_seed?: number
  engine_gpu_memory_utilization?: number
  engine_mtp: string
  engine_parallel_requests?: number
  idle_seconds?: number
  max_seq_length: number
  cache_type_kv: string
  text_precision: string
  load_in_4bit: boolean
  mlx_preserve_dtype: boolean
  mlx_kv_quant: string
  mlx_int8_prefill: boolean
  mlx_ane_prefill: boolean
  mlx_fast_verify: boolean
  mlx_ple_offload: string | number
  mlx_expert_offload: string | number
  npu_family: string
  npu_power_mode: string
  npu_prefill_chunk_len?: number
  npu_img_pre_resize?: number
  gpu_memory_mode: string
  gpu_layers: number
  n_cpu_moe: number
  gpu_ids: string
  tensor_split: string
  tensor_parallel: boolean
  disable_vision: boolean
  n_parallel?: number
  n_batch?: number
  n_ubatch?: number
  load_mode: string
  speculative_type: string
  spec_draft_n_max?: number
  spec_draft_model: string
  spec_draft_cache_type: string
  ctx_checkpoints?: number
  cache_ram?: number
  reasoning_budget: number
  reasoning_budget_message: string
  chat_template_override: string
  llama_extra_args: string
}
type Dict = Record<string, unknown>
export function readLaunch(source: Dict = {}): LaunchPreferences {
  const defaults: LaunchPreferences = {
    splash_draft: '',
    splash_memory_gib: undefined,
    engine: 'auto',
    engine_precision: 'auto',
    engine_parallelism: 'tensor',
    engine_kv_cache_dtype: 'auto',
    engine_seed: undefined,
    engine_gpu_memory_utilization: undefined,
    engine_mtp: 'auto',
    engine_parallel_requests: undefined,
    idle_seconds: undefined,
    max_seq_length: 0,
    cache_type_kv: '',
    text_precision: 'stored',
    load_in_4bit: true,
    mlx_preserve_dtype: false,
    mlx_kv_quant: 'auto',
    mlx_int8_prefill: false,
    mlx_ane_prefill: false,
    mlx_fast_verify: false,
    mlx_ple_offload: 'auto',
    mlx_expert_offload: 'auto',
    npu_family: '',
    npu_power_mode: '',
    npu_prefill_chunk_len: undefined,
    npu_img_pre_resize: undefined,
    gpu_memory_mode: 'auto',
    gpu_layers: -1,
    n_cpu_moe: 0,
    gpu_ids: '',
    tensor_split: '',
    tensor_parallel: false,
    disable_vision: false,
    n_parallel: undefined,
    n_batch: undefined,
    n_ubatch: undefined,
    load_mode: '',
    speculative_type: 'auto',
    spec_draft_n_max: undefined,
    spec_draft_model: '',
    spec_draft_cache_type: '',
    ctx_checkpoints: undefined,
    cache_ram: undefined,
    reasoning_budget: -1,
    reasoning_budget_message: '',
    chat_template_override: '',
    llama_extra_args: '',
  }
  for (const key of Object.keys(defaults)) {
    const value = source[key === 'cache_type_kv' ? 'kv_cache_dtype' : key]
    if (value == null) continue
    if (Array.isArray(value)) {
      if (key === 'llama_extra_args') defaults.llama_extra_args = value.join('\n')
      else if (key === 'tensor_split' || key === 'gpu_ids') defaults[key] = value.join(', ')
    } else if (typeof value !== 'object') Object.assign(defaults, { [key]: value })
  }
  return defaults
}
function numbers(raw: string, ids: boolean) {
  const values = raw
    .trim()
    .split(/[,，\s]+/)
    .map((s) => (s ? Number(s) : NaN))
  if (values.some((v) => !Number.isFinite(v) || v < 0 || (ids && !Number.isInteger(v)))) {
    throw new Error(ids ? 'GPU 编号必须为非负整数。' : '显存分配比例必须为非负数。')
  }
  if (ids && new Set(values).size !== values.length) throw new Error('GPU 编号不能重复。')
  return values
}
export function launchBody(prefs: LaunchPreferences): Dict {
  if (prefs.engine === 'splash') {
    const draft = prefs.splash_draft.trim()
    return {
      engine: 'splash',
      splash_draft: draft,
      splash_memory_gib: prefs.splash_memory_gib || undefined,
      max_seq_length: prefs.max_seq_length,
      ...(typeof prefs.idle_seconds === 'number' ? { idle_seconds: prefs.idle_seconds } : {}),
      n_parallel: prefs.n_parallel || undefined,
    }
  }
  if (['vllm', 'sglang', 'strata', 'exllamav3', 'lemonade', 'flm'].includes(prefs.engine)) {
    const body: Dict = {
      engine: prefs.engine,
      max_seq_length: prefs.max_seq_length,
      disable_vision: prefs.disable_vision,
    }
    if (typeof prefs.idle_seconds === 'number') body.idle_seconds = prefs.idle_seconds
    let keys: (keyof LaunchPreferences)[] = []
    switch (prefs.engine) {
      case 'flm':
        keys = ['npu_family', 'npu_power_mode', 'npu_prefill_chunk_len', 'npu_img_pre_resize']
        break
      case 'strata':
        keys = ['engine_mtp', 'engine_parallel_requests']
        break
      case 'vllm':
      case 'sglang':
        keys = [
          'engine_precision',
          'engine_seed',
          'engine_parallelism',
          'engine_gpu_memory_utilization',
          'engine_kv_cache_dtype',
        ]
        break
    }
    if (!['flm', 'lemonade'].includes(prefs.engine) && prefs.gpu_ids.trim())
      body.gpu_ids = numbers(prefs.gpu_ids, true)
    for (const key of keys) if (prefs[key] != null && prefs[key] !== '') body[key] = prefs[key]
    return body
  }
  const body: Dict = Object.fromEntries(Object.entries(prefs).filter(([, value]) => value !== '' && value != null))
  delete body.splash_draft
  delete body.splash_memory_gib
  if (prefs.n_batch && prefs.n_ubatch && prefs.n_ubatch > prefs.n_batch)
    throw new Error('物理微批次不能超过逻辑批次。')
  if (prefs.gpu_ids.trim()) body.gpu_ids = numbers(prefs.gpu_ids, true)
  else delete body.gpu_ids
  if (prefs.tensor_split.trim()) {
    const ratios = numbers(prefs.tensor_split, false)
    if (
      !Array.isArray(body.gpu_ids) ||
      ratios.length !== body.gpu_ids.length ||
      ratios.length < 2 ||
      !ratios.some((v) => v > 0)
    ) {
      throw new Error('分配比例应与至少两个指定的 GPU 一一对应，且总和必须大于零。')
    }
    body.tensor_split = ratios
  } else delete body.tensor_split
  if (prefs.llama_extra_args.trim())
    body.llama_extra_args = prefs.llama_extra_args
      .split(/\r?\n/)
      .map((v) => v.trim())
      .filter(Boolean)
  else delete body.llama_extra_args
  for (const key of ['mlx_ple_offload', 'mlx_expert_offload']) {
    if (body[key] != null && !['off', 'auto'].includes(String(body[key]))) {
      const amount = Number(body[key])
      if (!Number.isFinite(amount) || amount < 0 || amount > 1) throw new Error('MLX 卸载比例应在 0 到 1 之间。')
      body[key] = amount
    }
  }
  return body
}
export function storedPreferences(body: Dict, source: Dict, modelId: string) {
  const stored: Dict = {
    ...source,
    ...body,
    model_id: modelId,
    remove: false,
    mirrors_server_tuning: true,
    mirrors_reasoning_budget: true,
    mirrors_spec_draft_model: true,
    mirrors_engram_precision: true,
  }
  for (const key of Object.keys(readLaunch())) {
    if (!(key in body)) delete stored[key]
  }
  if (!body.max_seq_length) delete stored.max_seq_length
  delete stored.cache_type_kv
  stored.kv_cache_dtype = body.cache_type_kv || undefined
  stored.llama_extra_args = body.llama_extra_args || []
  stored.engram_precision = body.engram_precision || ''
  return stored
}
export function memoryQuote(body: Dict) {
  return { ...body, n_ctx: body.max_seq_length || 0, selected_gpu_ids: body.gpu_ids }
}

export function adapterRows(raw: string) {
  const lines = raw
    .split(/\r?\n/)
    .map((v) => v.trim())
    .filter(Boolean)
  const rows: { path: string; scale: number; index: number; length: number }[] = []
  for (let n = 0; n < lines.length; n++) {
    if (lines[n] !== '--lora' && lines[n] !== '--lora-scaled') continue
    const length = lines[n] === '--lora' ? 2 : 3
    if (n + length > lines.length) continue
    const scale = length === 2 ? 1 : Number(lines[n + 2])
    if (!Number.isFinite(scale)) continue
    rows.push({ path: lines[n + 1], scale, index: n, length })
    n += length - 1
  }
  return { lines, rows }
}
export function changeAdapter(raw: string, index: number, scale?: number) {
  const { lines, rows } = adapterRows(raw)
  const row = rows.find((r) => r.index === index)
  if (!row || (scale !== undefined && !Number.isFinite(scale))) return raw
  lines.splice(index, row.length, ...(scale === undefined ? [] : ['--lora-scaled', row.path, String(scale)]))
  return lines.join('\n')
}
