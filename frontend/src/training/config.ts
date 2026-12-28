// The training API uses a flat payload. Keep UI choices separate from API keys so
// switching source, training mode or precision cannot submit a hidden old value.
export type Mode = 'text' | 'vision' | 'audio' | 'embedding' | 'decision' | 'diffusion'
export type Objective = 'sft' | 'cpt' | 'full' | 'dpo' | 'orpo' | 'kto' | 'grpo'
export type Source = 'hub' | 'local' | 's3'
export type Json = Record<string, unknown>
export const modes: Record<Mode, string> = {
  text: '语言模型',
  vision: '视觉语言',
  audio: '音频',
  embedding: '嵌入',
  decision: '决策与分类',
  diffusion: '图像与视频',
}
export const objectives: Record<Objective, string> = {
  sft: 'LoRA / QLoRA',
  full: '全量微调',
  cpt: '继续预训练',
  dpo: 'DPO',
  orpo: 'ORPO',
  kto: 'KTO',
  grpo: 'GRPO',
}
export const mlxSchedulers = ['linear', 'cosine', 'constant', 'constant_with_warmup']
export const schedulers = [
  'linear',
  'cosine',
  'cosine_with_restarts',
  'polynomial',
  'constant',
  'constant_with_warmup',
]
export const targetModules = ['q_proj', 'k_proj', 'v_proj', 'o_proj', 'gate_proj', 'up_proj', 'down_proj']
export const variants = {
  '': '标准 LoRA',
  use_rslora: 'rsLoRA',
  use_dora: 'DoRA',
  use_loftq: 'LoftQ',
  use_pissa: 'PiSSA',
}
export const rewardTypes = {
  exact_match: '精确匹配',
  numeric_match: '数值匹配',
  regex_match: '正则匹配',
  length_penalty: '长度惩罚',
  xml_format: 'XML 格式',
}
export const formats = {
  auto: '自动识别',
  alpaca: 'Alpaca',
  chatml: 'ChatML',
  sharegpt: 'ShareGPT',
  conversational: '多轮对话',
  raw: '纯文本',
}
export const isRL = (obj: Objective) => ['grpo', 'kto', 'dpo', 'orpo'].includes(obj)
export const isPreference = (obj: Objective) => ['kto', 'dpo', 'orpo'].includes(obj)
export const isFile = (v: string) =>
  /^(?:[A-Za-z]:[\\/]|[~./\\]|ref:)/.test(v) || /\.(jsonl?|parquet|csv|txt|arrow|tsv)$/i.test(v)
export const unique = (items: string[]) => [...new Set(items.map((s) => s.trim()).filter(Boolean))]
export const shortName = (s?: string | null) =>
  s
    ?.replace(/[/\\]+$/, '')
    .split(/[/\\]/)
    .pop() || '—'
export function id(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  return 'bq-' + Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}

const unset = (): null | number => null
export function reward() {
  return {
    type: 'exact_match' as keyof typeof rewardTypes,
    weight: 1,
    extract: 'auto',
    case_sensitive: false,
    tolerance: 1e-6,
    pattern: '',
    full_match: false,
    target_chars: 1000,
    think_tag: 'think',
    answer_tag: 'answer',
  }
}
export function settings() {
  return {
    model_name: '',
    project_name: '',
    model_format: '',
    model_local_path: '',
    gguf_variant: '',
    model_subfolder: '',
    decision_head: '',
    decision_head_width: unset(),
    vision_image_size: unset(),
    max_seq_length: 2048,
    hf_dataset: '',
    dataset_local_path: '',
    local_datasets: [] as string[],
    local_eval_datasets: [] as string[],
    train_split: 'train',
    eval_split: '',
    subset: '',
    format_type: 'auto',
    dataset_streaming: false,
    dataset_slice_start: unset(),
    dataset_slice_end: unset(),
    eval_steps: 0,
    early_stopping_patience: 0,
    batch_size: 2,
    gradient_accumulation_steps: 4,
    num_epochs: 1,
    max_steps: 30,
    warmup_steps: 5,
    warmup_ratio: 0.1,
    learning_rate: '2e-4',
    embedding_learning_rate: unset(),
    random_seed: 3407,
    save_steps: 30,
    save_total_limit: 2,
    weight_decay: 0.001,
    lr_scheduler_type: 'linear',
    optim: 'adamw_8bit',
    max_grad_norm: unset(),
    adam_beta1: unset(),
    adam_beta2: unset(),
    max_grad_value: unset(),
    max_grad_leaf_norm: unset(),
    cast_norm_output_to_input_dtype: true,
    packing: true,
    train_on_completions: true,
    gradient_checkpointing: 'unsloth',
    lora_r: 16,
    lora_alpha: 16,
    lora_dropout: 0,
    loraplus_lr_ratio: unset(),
    target_modules: [...targetModules],
    finetune_attention_modules: true,
    finetune_mlp_modules: true,
    finetune_vision_layers: true,
    finetune_language_layers: true,
    load_in_4bit: true,
    label_smoothing_factor: unset(),
    neftune_noise_alpha: unset(),
    gpu_ids: [] as number[],
    training_backend: 'auto',
    parallel_mode: 'auto',
    cpu_processes: 2,
    parallel_spec: '',
    fsdp2_row_sharded_embedding: false,
    offload_layers: null as 'auto' | number | null,
    offload_vram_gb: unset(),
    offload_expert_lora_lower_rank: false,
    offload_vram_gb_per_device: [] as (number | null)[],
    prefetch_depth: 2 as 'auto' | number,
    gguf_int8_base: 'auto',
    lora_base_precision: 'default',
    full_finetuning_precision: 'default',
    qat_scheme: '',
    qat_distill: unset(),
    offload_optimizer_state: false,
    async_checkpoint: false,
    nvtx_ranges: false,
    fp8_experts_keep_sm80: false,
    block_cuda_graphs: 'auto',
    enable_wandb: false,
    wandb_project: '',
    enable_tensorboard: false,
    tensorboard_dir: '',
  }
}
export function diffusion() {
  return {
    base_model: '',
    data_dir: '',
    output_dir: '',
    model_family: '',
    instance_prompt: '',
    resolution: 1024,
    num_frames: 17,
    train_steps: 500,
    num_epochs: 1,
    learning_rate: 1e-4,
    train_batch_size: 1,
    gradient_accumulation_steps: 1,
    lora_rank: 16,
    lora_alpha: unset(),
    lora_dropout: 0,
    lora_target_modules: ['to_k', 'to_q', 'to_v', 'to_out.0'],
    max_grad_norm: 1,
    seed: 42,
    mixed_precision: 'bf16',
    snr_gamma: 5 as number | null,
    gradient_checkpointing: true,
    lr_scheduler: 'constant',
    lr_warmup_steps: 0,
    center_crop: false,
    random_flip: false,
    bucketing: null as boolean | null,
    caption_column: 'text',
    cache_latents: true,
    cache_variants: 4,
    cond_cache_dir: '',
    compile_transformer: 'auto',
    enable_tf32: true,
    base_precision: 'bf16',
    block_swap: null as 'off' | 'auto' | number | null,
    num_gpus: 1,
    ema_decay: 0,
    cfg_dropout: 0,
    weighting_scheme: 'none',
    flow_shift: null as 'auto' | number | null,
    save_steps: 0,
    save_total_limit: 2,
    sample_every: 0,
    sample_prompts: [] as string[],
  }
}
export function newForm() {
  return {
    mode: 'text' as Mode,
    decisionLayout: '',
    objective: 'sft' as Objective,
    source: 'hub' as Source,
    variant: '' as keyof typeof variants,
    bySteps: true,
    warmupBySteps: false,
    mapping: {} as Record<string, string>,
    labels: '',
    system: '',
    manualMapping: false,
    resume: '',
    parent: '',
    modelSnapshot: '',
    datasetSnapshot: '',
    p: settings(),
    media: diffusion(),
    hfToken: '',
    wandbToken: '',
    trustFingerprint: '',
    s3: {
      bucket: '',
      region: 'us-east-1',
      prefix: '',
      use_iam_role: true,
      access_key_id: '',
      secret_access_key: '',
    },
    preference: {
      prompt_column: '',
      chosen_column: '',
      rejected_column: '',
      completion_column: '',
      label_column: '',
      system_prompt: '',
      beta: unset(),
      loss_type: '',
      desirable_weight: unset(),
      undesirable_weight: unset(),
      max_prompt_length: unset(),
    },
    grpo: {
      prompt_column: '',
      answer_column: '',
      system_prompt: '',
      num_generations: 4,
      max_prompt_length: unset(),
      max_completion_length: 256,
      temperature: 1,
      beta: unset(),
      loss_type: '',
      use_vllm: false,
      importance_sampling_correction: null as boolean | null,
      vllm_gpu_memory_utilization: unset(),
      kl_cap: '',
      rewards: [reward()],
    },
    drafter: {
      enabled: false,
      strategy: 'auto',
      data_source: 'dataset',
      max_examples: 2000,
      epochs: 1,
      learning_rate: unset(),
      draft_steps: 3,
    },
  }
}
export type TrainForm = ReturnType<typeof newForm>
export type Media = TrainForm['media']
export interface Device {
  index: number
  name?: string
  gpu_name?: string
  vram_free_gb?: number
  vram_used_gb?: number
  vram_total_gb?: number
  vram_utilization_pct?: number
  gpu_utilization_pct?: number
  temperature_c?: number
  power_draw_w?: number
}
export interface Capability {
  platform?: string
  device: string
  gpus: { index: number; name: string; total_gb: number; free_gb: number }[]
  modes: { mode: string; available: boolean; reason?: string; min_gpus?: number }[]
  multi_process?: boolean
  max_cpu_processes?: number
  multi_process_reason?: string
  identical_gpus?: boolean
  distributed_backend?: string
}
export interface Health {
  device_type?: string
  hardware_detecting?: boolean
  chat_only?: boolean
  cpu_training?: boolean
  chat_only_reason?: string
  chat_only_detail?: string
  chat_only_hint?: string
}
export interface Hardware {
  available: boolean
  backend: string
  devices: Device[]
}
export interface Plan {
  backend?: string
  mode: string
  world_size: number
  gpu_ids?: number[]
  spec?: string
  launcher?: string
  is_moe?: boolean
  distributed_backend?: string
  modes?: Capability['modes']
  reason?: string
  warnings?: string[]
  notes?: string[]
  estimate?: { required_gb?: number; per_gpu_gb?: Record<string, number | null> }
  error?: { message?: string }
}
export interface LocalModel {
  id: string
  memory?: import('./catalog').Footprint
  partial?: boolean
  cache_path?: string
  active_cache?: boolean
  load_id?: string
  model_id?: string
  display_name: string
  model_format: string
  path: string
  source: string
  format_variant?: string
  size_bytes: number
  capabilities?: { can_train: boolean; train_block_reason?: string }
}
export interface Family {
  name: string
  label: string
  default_base: string
  base_repos: string[]
  defaults: Json
  params: string
  gated: boolean
  precision_modes: string[]
  recommended_precision: string
  supports_samples: boolean
  supports_block_swap: boolean
  supports_compile: boolean
  supports_checkpoints: boolean
  supports_bucketing: boolean
  is_video: boolean
  resolution_multiple?: number
  frame_stride?: number
  min_frames?: number
  vram_note: string
  note: string
  max_train_batch_size?: number
  qlora_vram_gb?: number
  deploy_base?: string
  deploy_bases?: Record<string, string>
  step_guidance?: { steps: number; items: number; batch_size: number }
  base_specs?: Record<string, { params?: string; vram_note?: string; qlora_vram_gb?: number }>
}
export interface MediaDataset {
  name: string
  path: string
  image_count: number
  clip_count: number
  caption_count: number
}
export interface MediaInfo {
  families: Family[]
  datasets: MediaDataset[]
  dataset_names: string[]
  continuation_dataset_names: string[]
  datasets_root: string
  outputs_root: string
}

export function headers(token: string): Record<string, string> {
  return token.trim() ? { 'X-HF-Token': token.trim() } : {}
}
export function compact<T extends Json>(obj: T): Partial<T> {
  return Object.fromEntries(Object.entries(obj).filter(([, v]) => v != null && v !== '')) as Partial<T>
}
export function parseObject(raw: string): Json {
  const data: unknown = JSON.parse(raw)
  if (!data || Array.isArray(data) || typeof data !== 'object') throw new Error('需要 JSON 对象。')
  return data as Json
}

// Only import declared fields of the right scalar type from historical or user-supplied JSON.
export function applyFields<T extends Json>(dest: T, src: Json) {
  for (const [k, v] of Object.entries(dest)) {
    if (!Object.hasOwn(src, k) || src[k] == null || src[k] === '') continue
    let value = src[k]
    if (k === 'learning_rate' && typeof v === 'string' && typeof value === 'number') value = String(value)
    if (k === 'gradient_checkpointing' && typeof v === 'string' && typeof value === 'boolean')
      value = value ? 'true' : 'none'
    if (k === 'gradient_checkpointing' && typeof v === 'string' && value === 'false') value = 'none'
    if (typeof v === 'number' && typeof value === 'string' && Number.isFinite(Number(value))) value = Number(value)
    if (Array.isArray(v)) {
      if (!Array.isArray(value)) continue
      if (k === 'gpu_ids' || k === 'offload_vram_gb_per_device') {
        if (value.some((i) => !Number.isFinite(i) && !(i === null && k !== 'gpu_ids'))) continue
      } else if (value.some((i) => typeof i !== 'string')) continue
      value = [...value]
    } else if (k === 'bucketing' || k === 'importance_sampling_correction') {
      if (typeof value !== 'boolean') continue
    } else if (['offload_layers', 'block_swap', 'prefetch_depth', 'flow_shift'].includes(k)) {
      if (value !== 'auto' && value !== 'off' && !Number.isFinite(value)) continue
    } else if (v === null || typeof v === 'number') {
      if (!Number.isFinite(value)) continue
    } else if (typeof value !== typeof v || typeof v === 'object') continue
    Object.assign(dest, { [k]: value })
  }
}
export function loadMapping(form: TrainForm, map: Json) {
  form.mapping = Object.fromEntries(
    Object.entries(map).filter(
      ([k, v]) => !k.startsWith('__') && k !== 'constructor' && k !== 'prototype' && typeof v === 'string'
    ) as [string, string][]
  )
  form.system = typeof map.__system_prompt === 'string' ? map.__system_prompt : ''
  form.labels = map.__label_mapping ? JSON.stringify(map.__label_mapping, null, 2) : ''
  form.manualMapping = Object.keys(form.mapping).length > 0 || Boolean(form.system || form.labels)
}
export function hydrate(
  raw: Json,
  media = (typeof raw.base_model === 'string' && Object.hasOwn(raw, 'data_dir')) ||
    (Object.hasOwn(raw, 'train_steps') && Object.hasOwn(raw, 'lora_rank'))
) {
  const form = newForm()
  if (media) {
    form.mode = 'diffusion'
    applyFields(form.media, raw)
    if (raw.snr_gamma === null) form.media.snr_gamma = null
    form.bySteps = !raw.num_epochs
    if (!form.media.num_epochs) form.media.num_epochs = 1
    return form
  }
  const p = form.p
  applyFields(p, raw)
  if (raw.is_decision) {
    form.mode = 'decision'
    form.decisionLayout = typeof raw.decision_layout === 'string' ? raw.decision_layout : ''
  } else if (raw.is_embedding) form.mode = 'embedding'
  else if (raw.is_dataset_audio) form.mode = 'audio'
  else if (raw.is_dataset_image) form.mode = 'vision'
  if (raw.training_type === 'Full Finetuning') form.objective = 'full'
  else if (raw.training_type === 'Continued Pretraining') form.objective = 'cpt'
  else {
    const rl = String(raw.rl_method || raw.training_type || '').toLowerCase() as Objective
    if (isRL(rl)) form.objective = rl
    form.variant = (Object.keys(variants) as TrainForm['variant'][]).find((k) => raw[k] === true) || ''
  }
  form.warmupBySteps = raw.warmup_steps != null
  form.bySteps = Number(raw.max_steps || 0) > 0
  if (!p.max_steps) p.max_steps = 30
  if (!p.num_epochs) p.num_epochs = 1
  const s3 = raw.s3_config || raw.s3_dataset
  if (p.local_datasets.length) form.source = 'local'
  else if (s3 && typeof s3 === 'object') {
    form.source = 's3'
    applyFields(form.s3, s3 as Json)
    const iam = (s3 as Json).useIamRole
    if (typeof iam === 'boolean') form.s3.use_iam_role = iam
    form.s3.access_key_id = ''
    form.s3.secret_access_key = ''
  }
  if (!p.gguf_variant && typeof raw.gguf_file === 'string') p.gguf_variant = shortName(raw.gguf_file)
  if (raw.parallel && typeof raw.parallel === 'object') {
    const parallel = raw.parallel as Json
    if (typeof parallel.requested_mode === 'string') p.parallel_mode = parallel.requested_mode
    if (p.parallel_mode === 'custom' && typeof parallel.spec === 'string') p.parallel_spec = parallel.spec
  }
  if (raw.custom_format_mapping && typeof raw.custom_format_mapping === 'object')
    loadMapping(form, raw.custom_format_mapping as Json)
  if (raw.drafter && typeof raw.drafter === 'object') applyFields(form.drafter, raw.drafter as Json)
  if (raw.preference && typeof raw.preference === 'object') applyFields(form.preference, raw.preference as Json)
  if (raw.grpo && typeof raw.grpo === 'object') {
    const { rewards, ...other } = raw.grpo as Json
    applyFields(form.grpo, other)
    if (Array.isArray(rewards))
      form.grpo.rewards = rewards.slice(0, 8).map((r) => {
        const next = reward()
        if (r && typeof r === 'object') applyFields(next, r)
        if (r?.answer_tag === null) next.answer_tag = ''
        return next
      })
  }
  // Authorizations are never restored from a preset. Training must be confirmed separately.
  return form
}
export function dataName(f: TrainForm) {
  if (f.mode === 'diffusion') return f.media.data_dir
  return f.source === 'hub' ? f.p.hf_dataset : f.source === 's3' ? f.s3.bucket : f.p.local_datasets[0] || ''
}
export function applyRoute(f: TrainForm, params: Record<string, string>) {
  if (Object.hasOwn(modes, params.mode)) f.mode = params.mode as Mode
  else if (f.mode === 'diffusion' && (params.model || params.dataset)) f.mode = 'text'
  if (f.mode === 'diffusion') {
    if (params.model) f.media.base_model = params.model
    if (params.dataset) f.media.data_dir = params.dataset
    return
  }
  if (params.model) {
    Object.assign(f.p, {
      model_name: params.model,
      model_local_path: params.model_local_path || '',
      model_format: params.model_format || '',
      gguf_variant: params.gguf_variant || '',
      model_subfolder: '',
      decision_head: '',
    })
    f.trustFingerprint = ''
    f.decisionLayout = ''
  }
  if (params.dataset) {
    f.source = isFile(params.dataset) ? 'local' : 'hub'
    Object.assign(f.p, {
      hf_dataset: f.source === 'hub' ? params.dataset : '',
      local_datasets: f.source === 'local' ? [params.dataset] : [],
      local_eval_datasets: [],
      dataset_local_path: params.dataset_local_path || '',
      train_split: params.train_split || 'train',
      eval_split: params.eval_split || '',
      subset: params.subset || '',
      format_type: params.format_type || 'auto',
      dataset_streaming: false,
      dataset_slice_start: null,
      dataset_slice_end: null,
    })
    loadMapping(f, params.mapping ? parseObject(params.mapping) : {})
  }
  if (params.dataset || params.model) {
    f.parent = f.resume = f.modelSnapshot = f.datasetSnapshot = ''
  }
}
export const supportsRoles = (f: TrainForm) => ['text', 'vision', 'audio'].includes(f.mode)
export const quantEnabled = (f: TrainForm) => !isRL(f.objective) && ['text', 'vision'].includes(f.mode)
export const force16Bit = (f: TrainForm) =>
  f.mode === 'embedding' ||
  (f.mode === 'decision' &&
    (['d1', 'laya'].includes(f.p.decision_head) || f.decisionLayout === 'laya' || !!f.p.model_subfolder))
export function canMask(f: TrainForm) {
  return (
    !isRL(f.objective) &&
    ['vision', 'text'].includes(f.mode) &&
    !f.p.dataset_streaming &&
    f.objective !== 'cpt' &&
    f.p.format_type !== 'raw'
  )
}
export function customMap(f: TrainForm) {
  if (
    !supportsRoles(f) ||
    !f.manualMapping ||
    isRL(f.objective) ||
    f.objective === 'cpt' ||
    f.p.format_type === 'raw'
  )
    return undefined
  const map: Json = compact(f.mapping)
  if (f.mode === 'text' && f.system.trim()) map.__system_prompt = f.system.trim()
  if (f.mode === 'text' && f.labels.trim()) map.__label_mapping = parseObject(f.labels)
  return Object.keys(map).length ? map : undefined
}
export function trainType(objective: Objective) {
  return objective === 'full' ? 'Full Finetuning' : objective === 'cpt' ? 'Continued Pretraining' : 'LoRA/QLoRA'
}
export function trainPayload(f: TrainForm, includeSecrets = false): Json {
  const hf_token = includeSecrets ? f.hfToken.trim() : ''
  const resume_from_checkpoint = includeSecrets ? f.resume : ''
  if (f.mode === 'diffusion') {
    const { snr_gamma, ...media } = f.media
    return {
      ...compact({
        ...media,
        start_request_id: includeSecrets ? id() : undefined,
        trust_remote_code: includeSecrets && media.model_family === 'moss-image' && !!f.trustFingerprint,
        approved_remote_code_fingerprint:
          includeSecrets && media.model_family === 'moss-image' ? f.trustFingerprint : '',
        hf_token,
        resume_from_checkpoint,
        resumed_from_job_id: resume_from_checkpoint && f.parent,
        num_epochs: f.bySteps ? 0 : media.num_epochs,
        sample_prompts: media.sample_every ? unique(media.sample_prompts).slice(0, 4) : [],
        block_swap: media.base_precision === 'bf16' ? media.block_swap : null,
      }),
      snr_gamma: typeof snr_gamma === 'number' ? snr_gamma : null,
    }
  }
  const p = f.p
  const rl = isRL(f.objective)
  const pref = isPreference(f.objective)
  const full = f.objective === 'full'
  const cpt = f.objective === 'cpt'
  const hub = f.source === 'hub'
  const streaming = hub && p.dataset_streaming && !rl && f.mode === 'text'
  const cache = !streaming && hub && p.dataset_local_path
  const regularizer = !rl && !['decision', 'embedding'].includes(f.mode)
  const quant = quantEnabled(f)
  const loraPrecision = full || !quant ? 'default' : p.lora_base_precision
  const qat = quant ? p.qat_scheme : ''
  const autoOffload = !rl && p.offload_layers === 'auto'
  const perDevice = autoOffload && p.offload_vram_gb_per_device.some((v) => v != null)
  const layerSpec = p.parallel_mode === 'custom'
  const payload: Json = compact({
    ...p,
    model_name: p.model_name.trim(),
    hf_token,
    model_known_cached: !!p.model_local_path,
    model_snapshot_path: resume_from_checkpoint && f.modelSnapshot,
    dataset_snapshot_path: resume_from_checkpoint && f.datasetSnapshot,
    resume_from_checkpoint,
    start_request_id: includeSecrets ? id() : undefined,
    train_split: hub ? p.train_split || 'train' : 'train',
    eval_split: hub && !pref && p.eval_steps ? p.eval_split : null,
    eval_steps: pref ? 0 : p.eval_steps,
    early_stopping_patience: rl || !p.eval_steps ? 0 : p.early_stopping_patience,
    hf_dataset: hub ? p.hf_dataset.trim() : null,
    subset: hub ? p.subset : null,
    dataset_local_path: cache || null,
    dataset_known_cached: !!cache,
    dataset_streaming: streaming,
    local_datasets: f.source === 'local' ? unique(p.local_datasets) : [],
    local_eval_datasets: f.source === 'local' && !pref && p.eval_steps ? unique(p.local_eval_datasets) : [],
    training_type: trainType(f.objective),
    format_type: cpt ? 'raw' : rl || !supportsRoles(f) ? 'auto' : p.format_type,
    custom_format_mapping: customMap(f),
    train_on_completions: canMask(f) && p.train_on_completions,
    packing: !rl && f.mode === 'text' && p.packing,
    use_lora: !full,
    num_epochs: f.bySteps ? 0 : p.num_epochs,
    max_steps: f.bySteps ? p.max_steps : 0,
    warmup_ratio: f.warmupBySteps ? null : p.warmup_ratio,
    warmup_steps: f.warmupBySteps ? p.warmup_steps : null,
    embedding_learning_rate: cpt ? p.embedding_learning_rate : null,
    loraplus_lr_ratio: full || ['decision', 'embedding'].includes(f.mode) ? null : p.loraplus_lr_ratio,
    target_modules: full ? [] : unique(p.target_modules),
    load_in_4bit: !force16Bit(f) && !full && !qat && loraPrecision === 'default' && p.load_in_4bit,
    is_dataset_image: f.mode === 'vision',
    is_dataset_audio: f.mode === 'audio',
    is_decision: f.mode === 'decision',
    is_embedding: f.mode === 'embedding',
    model_subfolder:
      f.mode === 'decision' && !['llm', 'clef'].includes(f.decisionLayout) ? p.model_subfolder : null,
    decision_head:
      f.mode === 'decision' && (f.decisionLayout !== 'laya' || p.decision_head === 'laya')
        ? p.decision_head
        : null,
    decision_head_width: f.mode === 'decision' && p.decision_head === 'clef' ? p.decision_head_width : null,
    vision_image_size: f.mode === 'vision' ? p.vision_image_size : null,
    training_backend: !rl && f.mode === 'text' ? p.training_backend : 'auto',
    parallel_mode: rl || !['text', 'vision'].includes(f.mode) ? 'single' : p.parallel_mode,
    cpu_processes: !rl && p.parallel_mode === 'ddp' ? p.cpu_processes : null,
    parallel_spec: !rl && layerSpec ? p.parallel_spec : null,
    fsdp2_row_sharded_embedding:
      !rl && (p.parallel_mode === 'fsdp2' || layerSpec) && p.fsdp2_row_sharded_embedding,
    gpu_ids: p.gpu_ids.length ? p.gpu_ids : null,
    offload_layers: rl ? 0 : p.offload_layers,
    offload_vram_gb: autoOffload && !perDevice ? p.offload_vram_gb : null,
    offload_vram_gb_per_device: perDevice ? p.offload_vram_gb_per_device : null,
    offload_expert_lora_lower_rank: autoOffload && p.offload_expert_lora_lower_rank,
    lora_base_precision: loraPrecision,
    full_finetuning_precision: full && quant ? p.full_finetuning_precision : 'default',
    qat_scheme: qat,
    qat_distill: qat && !full ? p.qat_distill : null,
    label_smoothing_factor: regularizer ? p.label_smoothing_factor : null,
    neftune_noise_alpha: regularizer ? p.neftune_noise_alpha : null,
    wandb_token: p.enable_wandb && includeSecrets ? f.wandbToken.trim() : '',
    wandb_project: p.enable_wandb ? p.wandb_project : '',
    tensorboard_dir: p.enable_tensorboard ? p.tensorboard_dir : '',
    trust_remote_code: includeSecrets && !!f.trustFingerprint,
    approved_remote_code_fingerprint: includeSecrets ? f.trustFingerprint : '',
  })
  if (f.variant && Object.hasOwn(variants, f.variant) && !full) payload[f.variant] = true
  if (f.drafter.enabled && !rl && !cpt && f.mode === 'text') payload.drafter = compact(f.drafter)
  if (rl) payload.rl_method = f.objective
  if (pref) {
    const kto = f.objective === 'kto'
    const { completion_column, label_column, desirable_weight, undesirable_weight, loss_type, ...common } =
      f.preference
    payload.preference = compact({
      ...common,
      loss_type: f.objective === 'orpo' ? null : loss_type,
      ...(kto ? { completion_column, label_column, desirable_weight, undesirable_weight } : {}),
    })
  }
  if (f.objective === 'grpo') {
    const { use_vllm, vllm_gpu_memory_utilization, importance_sampling_correction, rewards, ...common } = f.grpo
    payload.grpo = compact({
      ...common,
      use_vllm,
      ...(use_vllm ? { vllm_gpu_memory_utilization, importance_sampling_correction } : {}),
      rewards: rewards.map((r) => ({
        ...compact(r),
        ...(r.type === 'xml_format' && !r.answer_tag ? { answer_tag: null } : {}),
      })),
    })
  }
  if (f.source === 's3') {
    const { access_key_id, secret_access_key, ...location } = f.s3
    payload.s3_config = compact({
      ...location,
      ...(includeSecrets && !location.use_iam_role ? { access_key_id, secret_access_key } : {}),
    })
  }
  return payload
}
