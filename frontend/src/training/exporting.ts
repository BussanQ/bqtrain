import { compact, id, shortName } from './config.ts'
import { label } from '../words.ts'

// Identifiers and saved output labels are stable across UI languages.
export const outputLabel = (text: string) => text.split(' · ').map(label).join(' · ')

export type SourceKind = 'text' | 'diffusion' | 'q4nx'
export const formats = {
  fp16: 'FP16',
  fp4: 'FP4',
  torchao_fp8: 'torchao FP8',
  torchao_int8: 'torchao INT8',
  qat: 'QAT 原方案',
  fp8: 'FP8',
  fp8_static: 'FP8 Static',
  w8a8: 'W8A8',
  w4a16: 'W4A16',
  mxfp4: 'MXFP4',
  mxfp8: 'MXFP8',
  nvfp4: 'NVFP4',
}
export type Method = keyof typeof formats
export const compressionMethods: Method[] = [
  'torchao_fp8',
  'torchao_int8',
  'fp8',
  'fp8_static',
  'w8a8',
  'w4a16',
  'mxfp4',
  'mxfp8',
  'nvfp4',
]
export const needsCalibration = (m: Method) => m === 'nvfp4' || m === 'fp8_static'
export const ggufTypes = [
  'Q4_K_M',
  'Q5_K_M',
  'Q6_K',
  'Q8_0',
  'F16',
  'BF16',
  'F32',
  'Q4_K_S',
  'Q5_K_S',
  'Q4_0',
  'Q4_1',
  'Q5_0',
  'Q5_1',
  'Q2_K',
  'Q3_K_S',
  'Q3_K_M',
  'Q3_K_L',
  'IQ1_S',
  'IQ1_M',
  'IQ2_XXS',
  'IQ2_XS',
  'IQ2_S',
  'IQ3_XXS',
  'IQ3_S',
  'IQ4_XS',
  'IQ4_NL',
]
export function options() {
  return {
    source: 'text' as SourceKind,
    checkpoint: '',
    loraId: '',
    ggufFile: '',
    ggufRepo: '',
    ggufFrom: 'local',
    ggufRepoFile: '',
    base: '',
    hf: '',
    fingerprint: '',
    precision: 'auto',
    maxLength: 2048,
    offload: 'auto',
    layers: 0,
    merged: false,
    methods: ['fp16'] as Method[],
    adapter: true,
    adapterFormat: '',
    adapterGguf: false,
    adapterType: 'q8_0',
    gguf: false,
    quants: ['Q4_K_M'],
    imatrix: false,
    imatrixPath: '',
    npu: false,
    original: false,
    reap: false,
    sparsity: 0.25,
    samples: 512,
    dataset: '',
    calibrationFile: '',
    calibrationSamples: 128,
    directory: '',
    push: false,
    repo: '',
    private: true,
    modelId: '',
  }
}
export type ExportForm = ReturnType<typeof options>
export interface CheckpointGroup {
  name: string
  base_model?: string
  peft_type?: string
  lora_rank?: number
  adapter_params?: number
  adapter_bytes?: number
  is_quantized?: boolean
  qat_scheme?: string
  gguf_base?: string
  adapter_features?: Record<string, boolean>
  checkpoints: { display_name: string; path: string; loss?: number }[]
}
export interface Adapter {
  id: string
  display_name: string
  source: string
  format: string
  size_bytes?: number
  families?: string[]
}
export interface Platform {
  q4nx_converter?: boolean
  device_backend?: string
  export_supported?: boolean
  adapter_export_supported?: boolean
  export_unsupported_message?: string
}
export interface Probe {
  ready: boolean
  methods: Method[]
  blocked_reason?: string
  torch?: string
  transformers?: string
}
export interface Analysis {
  mlx_4bit?: boolean
  decision?: { layout: string; adapter: boolean }
  diffusion_lm?: { profile: string; disabled_methods: string[]; reason?: string }
  num_experts?: number
  top_k?: number
  n_group?: number
  topk_group?: number
  fp16_bytes?: number
  total_params?: number
}
export interface Output {
  output_path?: string
  quantizations?: unknown
  npu_q4nx?: unknown
  drafter?: unknown
}
export interface RunState {
  id: string
  phase: 'queued' | 'loading' | 'exporting' | 'success' | 'error' | 'cancelled'
  steps_done: number
  steps_total: number
  outputs: (Output | null)[]
  error?: string
  summary?: { outputLabels?: string[]; model?: string }
}
export interface ExportStatus {
  current_checkpoint?: string
  is_export_active: boolean
  active_op_kind?: string
  last_op_seq: number
  last_op_id?: string
  last_op_status?: string
  last_op_output_path?: string
  last_op_error?: string
  run?: RunState
}
export interface Operation {
  success: boolean
  message: string
  details?: Output
}
export type ExportItem = { key: string; label: string; method?: Method; path: string; repo: string }

export function localLoraId(path: string, list: Adapter[]) {
  const name = shortName(path)
  const stem = name.replace(/\.(?:safetensors|ckpt|pt)$/i, '')
  return list.find((a) => a.id === path || a.id === name)?.id || list.find((a) => a.id === stem)?.id || stem
}

export const calibrating = (f: ExportForm) =>
  f.source === 'text' && !f.original && f.merged && f.methods.some(needsCalibration)
export const needsMatrix = (f: ExportForm) => f.gguf && f.quants.some((q) => q.startsWith('IQ'))
export const canNpu = (f: ExportForm) => f.quants.some((q) => ['Q4_0', 'Q4_1', 'Q4_K_M'].includes(q))
export const canReap = (f: ExportForm) => f.source === 'text' && (f.original || f.gguf || f.merged)
export function inputName(f: ExportForm) {
  if (f.source === 'text') return f.checkpoint.trim()
  if (f.source === 'diffusion') return f.loraId.trim()
  return (f.ggufFrom === 'local' ? f.ggufFile : f.ggufRepoFile).trim()
}
export function defaultDirectory(f: ExportForm) {
  const source = inputName(f)
  const leaf = shortName(source).replace(/\.gguf$/i, '')
  return source ? (leaf.replace(/[<>:"/\\|?*\u0000-\u001f]/g, '_').slice(0, 130) || 'model') + '-export' : ''
}
export function plan(f: ExportForm): ExportItem[] {
  const items: Pick<ExportItem, 'key' | 'label' | 'method'>[] = []
  if (f.source === 'q4nx') items.push({ key: 'q4nx', label: 'AMD Q4NX' })
  else if (f.source === 'diffusion') items.push({ key: 'diffusion', label: '图像 / 视频 LoRA' })
  else if (f.original) items.push({ key: 'base', label: '完整模型' })
  else {
    if (f.merged)
      for (const method of f.methods) items.push({ key: method, label: '合并 · ' + formats[method], method })
    if (f.gguf) items.push({ key: 'gguf', label: 'GGUF · ' + f.quants.join(' / ') })
    if (f.adapter)
      items.push({
        key: 'lora',
        label: 'LoRA · ' + (f.adapterGguf ? 'PEFT + GGUF' : f.adapterFormat.toUpperCase() || '原生'),
      })
  }
  const directory = f.directory.trim() || defaultDirectory(f)
  const push = f.source === 'text' && f.push
  return items.map((item) => ({
    ...item,
    label: item.label + (f.reap && canReap(f) && item.key !== 'lora' ? ' · REAP' : ''),
    path: items.length === 1 ? directory : directory.replace(/[\\/]+$/, '') + '/' + item.key,
    repo: push ? f.repo.trim() + (items.length > 1 ? '-' + item.key : '') : '',
  }))
}
export function issue(f: ExportForm, platform?: Platform, a?: Analysis): string {
  if (!inputName(f))
    return f.source === 'text'
      ? '请选择检查点，或输入模型名称或路径'
      : f.source === 'diffusion'
        ? '请指定本地 LoRA'
        : '请选择 GGUF 文件'
  const items = plan(f)
  if (!items.length) return '至少选择一种输出格式'
  const invalidPath = items.find(
    (i) => !i.path || /[\0\r\n]/.test(i.path) || i.path.split(/[\\/]/).some((s) => s === '..' || s.length > 255)
  )
  if (invalidPath) return '保存位置不能为空或包含父目录、换行、过长的路径段'
  if (f.source === 'q4nx') {
    if (platform?.q4nx_converter === false) return '请先配置独立的 FastFlowLM 转换器'
    if (!/\.gguf$/i.test(inputName(f))) return '请选择以 .gguf 结尾的文件'
    if (f.ggufFrom === 'hub' && !f.ggufRepo.trim()) return '请填写 GGUF 所在仓库'
    if (!f.base.trim()) return '请填写提供配置和分词器的基础模型'
    return ''
  }
  if (f.source === 'diffusion') return ''
  if (items.some((i) => i.path.replace(/[\\/]+$/, '') === f.checkpoint.trim().replace(/[\\/]+$/, '')))
    return '请选择其他目录，避免覆盖源模型'
  if (f.push && !/^[\w.-]+\/[\w.-]+$/.test(f.repo.trim())) return '请填写 owner/repository 格式的目标仓库'
  const full = f.original || f.gguf || f.merged
  if (platform?.export_supported === false && (full || !platform?.adapter_export_supported))
    return platform.export_unsupported_message || '当前设备不支持此导出格式'
  if (!Number.isInteger(f.maxLength) || f.maxLength < 128 || f.maxLength > 32768)
    return '加载序列长度应为 128 到 32,768 的整数'
  if (f.offload === 'manual' && (!Number.isInteger(f.layers) || f.layers < 0 || f.layers > 1024))
    return '卸载层数应为 0 到 1,024 的整数'
  if (f.reap && canReap(f)) {
    if (!f.original && f.merged && f.methods.some((m) => m !== 'fp16'))
      return 'REAP 仅支持 16 位合并，请取消 QAT、4 位或其他压缩方法'
    if (!f.dataset.trim()) return '请指定 REAP 校准文件或 Hub 数据集 ID'
    if (!Number.isFinite(f.sparsity) || f.sparsity <= 0 || f.sparsity >= 1) return '裁剪比例必须大于 0 且小于 1'
    if (!Number.isInteger(f.samples) || f.samples < 8 || f.samples > 4096)
      return '校准样本数应为 8 到 4,096 的整数'
    if (a?.num_experts && a?.top_k && Math.round(a.num_experts * (1 - f.sparsity)) < a.top_k)
      return '剩余专家数小于路由选择数'
  }
  if (a?.decision) {
    if (f.gguf || f.adapterGguf || f.reap || f.methods.some((m) => m !== 'fp16'))
      return '结构化决策模型请导出原生适配器或 16 位合并权重'
    if (f.adapter && !f.original && (!a.decision.adapter || f.adapterFormat)) return '请选择包含决策头的原生适配器'
    if (f.original && a.decision.adapter) return '请选择合并模型，保留已训练的决策头'
  }
  if (f.original) return ''
  if (f.merged) {
    if (!f.methods.length) return '请选择合并精度'
    if (f.methods.includes('qat') && (f.reap || f.precision === '4'))
      return 'QAT 需要 16 位基础模型，且无法同时裁剪专家'
    if (calibrating(f)) {
      if (!f.calibrationFile.trim()) return '请指定本地量化校准数据'
      if (!Number.isInteger(f.calibrationSamples) || f.calibrationSamples < 8 || f.calibrationSamples > 4096)
        return '量化校准样本数应为 8 到 4,096 的整数'
    }
    if (a?.diffusion_lm?.disabled_methods?.some((m) => f.methods.includes(m as Method)))
      return a.diffusion_lm.reason || '当前模型不支持所选压缩格式'
  }
  if (f.gguf) {
    if (!f.quants.length) return '请至少选择一种 GGUF 量化方式'
    if (f.npu && f.push) return 'Q4NX 仅保存到本机，请关闭发布'
    if (f.npu && !canNpu(f)) return 'Q4NX 需同时导出 Q4_0、Q4_1 或 Q4_K_M'
  }
  if (
    f.adapter &&
    f.adapterFormat === 'mlx' &&
    !f.adapterGguf &&
    platform?.device_backend &&
    platform.device_backend !== 'mlx'
  )
    return 'MLX 适配器只能在 Apple Silicon 上生成'
  return ''
}

// ExportRunRequest covers all combinations except a standalone full model,
// diffusion adapter copies and Q4NX conversions, which use dedicated endpoints.
export function requestFor(f: ExportForm) {
  const op_id = id()
  const items = plan(f)
  const first = items[0]
  const save_directory = first.path
  const hf_token = f.hf.trim() || undefined
  if (f.source === 'diffusion')
    return { kind: 'diffusion' as const, body: { op_id, save_directory, lora_id: f.loraId.trim() } }
  if (f.source === 'q4nx')
    return {
      kind: 'q4nx' as const,
      body: compact({
        op_id,
        save_directory,
        hf_token,
        base_model: f.base.trim(),
        ...(f.ggufFrom === 'local'
          ? { gguf_path: f.ggufFile.trim() }
          : { repo_id: f.ggufRepo.trim(), filename: f.ggufRepoFile.trim() }),
      }),
    }
  const load = compact({
    checkpoint_path: f.checkpoint.trim(),
    max_seq_length: f.maxLength,
    load_in_4bit: f.precision === 'auto' ? undefined : f.precision === '4',
    offload_layers: f.offload === 'manual' ? f.layers : f.offload === 'auto' ? 'auto' : 0,
    trust_remote_code: !!f.fingerprint,
    approved_remote_code_fingerprint: f.fingerprint,
    hf_token,
  })
  const reap =
    canReap(f) && f.reap
      ? compact({ sparsity: f.sparsity, num_calibration_samples: f.samples, dataset: f.dataset.trim() })
      : undefined
  const common = (item: ExportItem) =>
    compact({
      save_directory: item.path,
      push_to_hub: f.push,
      private: f.push && f.private,
      repo_id: item.repo,
      hf_token,
      base_model_id: item.key !== 'gguf' && f.push ? f.modelId.trim() : undefined,
    })
  if (f.original)
    return {
      kind: 'base' as const,
      load: { ...load, op_id },
      body: compact({
        ...common(first),
        op_id,
        expected_checkpoint: load.checkpoint_path,
        reap,
      }),
    }
  const merged = items
    .filter((i) => i.method)
    .map((item) =>
      compact({
        ...common(item),
        format_type: item.method === 'fp4' ? '4-bit (FP4)' : '16-bit (FP16)',
        compressed_method: item.method === 'fp16' || item.method === 'fp4' ? undefined : item.method,
        calibration_dataset: needsCalibration(item.method!) ? f.calibrationFile.trim() : undefined,
        num_calibration_samples: needsCalibration(item.method!) ? f.calibrationSamples : undefined,
        reap,
      })
    )
  const ggufItem = items.find((i) => i.key === 'gguf')
  const adapter = items.find((i) => i.key === 'lora')
  const matrix = needsMatrix(f) || f.imatrix
  const gguf = ggufItem
    ? compact({
        ...common(ggufItem),
        quantization_method: [...f.quants],
        imatrix: matrix,
        imatrix_path: matrix ? f.imatrixPath.trim() : undefined,
        npu_q4nx: f.npu,
        reap,
      })
    : undefined
  const lora = adapter
    ? compact({
        ...common(adapter),
        adapter_format: f.adapterGguf ? 'peft' : f.adapterFormat,
        gguf: f.adapterGguf,
        gguf_outtype: f.adapterType,
      })
    : undefined
  return {
    kind: 'run' as const,
    body: {
      op_id,
      load,
      merged,
      gguf,
      lora,
      summary: { outputLabels: items.map((item) => item.label), model: shortName(f.checkpoint) },
    },
  }
}
