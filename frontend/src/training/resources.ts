import { isRL, quantEnabled, type TrainForm, type Capability } from './config.ts'

type Verdict = { supported: boolean; reason?: string }
export type DeviceFeatures = {
  int8_full_finetuning?: boolean
  lora_precision_support?: Record<string, Verdict> | null
}
export const modes: Record<string, string> = {
  auto: '自动选择',
  single: '单设备',
  layer_split: '分层切分',
  ddp: 'DDP',
  fsdp2: 'FSDP2',
  tp: '张量并行',
  pp: '流水线并行',
  cp: '上下文并行',
  ep: '专家并行',
  custom: '自定义',
}
export const trainingBackend = (f: TrainForm, device: string) =>
  f.p.training_backend === 'cpu' && f.mode !== 'diffusion'
    ? 'cpu'
    : device === 'mlx' &&
        !(f.mode === 'decision' && f.p.decision_head) &&
        (f.mode !== 'text' || isRL(f.objective) || f.p.parallel_mode === 'ddp' || f.p.training_backend === 'cpu')
      ? 'cpu'
      : device
export const cpuOptimizer = (name: string) => (['sgd', 'adafactor'].includes(name) ? name : 'adamw_torch')
export const discreteDevice = (device: string) => ['cuda', 'rocm', 'xpu'].includes(device)
export const ggufModel = (f: TrainForm) => f.p.model_format === 'gguf' || /gguf/i.test(f.p.model_name)
export const explicitMulti = (mode: string) => ['ddp', 'fsdp2', 'tp', 'pp', 'cp', 'ep', 'custom'].includes(mode)
export const asyncUnavailable = (mode: string) => explicitMulti(mode)
export const modeSupportsAdapter = (f: TrainForm) => f.mode !== 'diffusion' && f.objective !== 'full'
export function variantProblem(f: TrainForm, device: string, variant: string) {
  if (!modeSupportsAdapter(f) || !variant || variant === 'use_rslora') return ''
  if (f.mode === 'decision') return '决策训练仅支持普通 LoRA 和 rsLoRA'
  if (variant === 'use_pissa' && f.mode === 'embedding') return '嵌入模型无法使用 PiSSA'
  if (f.objective === 'grpo' && f.grpo.use_vllm) return 'vLLM 生成仅支持普通 LoRA 和 rsLoRA'
  if (['use_pissa', 'use_loftq'].includes(variant)) {
    if (device === 'mlx') return 'MLX 暂不支持 PiSSA 或 LoftQ'
    if (['dpo', 'kto'].includes(f.objective)) return 'DPO 或 KTO 无法使用 PiSSA 和 LoftQ'
  }
  return ''
}

// The device can change after restoring a preset or switching the backend.
// Keep incompatible choices visible and actionable until the user clears them.
export function deviceProblems(f: TrainForm, device: string, cap?: Capability, features?: DeviceFeatures) {
  const p = f.p,
    issues: string[] = []
  if (f.mode === 'diffusion') return issues
  const rl = isRL(f.objective)
  const full = f.objective === 'full'
  const low =
    quantEnabled(f) && (p.qat_scheme || (full ? p.full_finetuning_precision : p.lora_base_precision) !== 'default')
  const cpu = device === 'cpu',
    mlx = device === 'mlx'
  const verdict = features?.lora_precision_support
  if ((mlx || cpu) && (p.async_checkpoint || p.offload_optimizer_state))
    issues.push('当前设备不支持异步保存和优化器状态卸载')
  if ((mlx || cpu) && low) issues.push('低精度基座和量化感知训练需要受支持的 GPU')
  if (mlx && (p.label_smoothing_factor || p.neftune_noise_alpha || (!full && p.loraplus_lr_ratio)))
    issues.push('MLX 不支持标签平滑、NEFTune 和 LoRA+')
  if (!rl) {
    if (low && explicitMulti(p.parallel_mode)) issues.push('低精度训练需要单进程，可选择单设备或分层切分')
    if (low && ggufModel(f)) issues.push('GGUF 文件已包含量化权重，请关闭额外的基座量化和 QAT')
    if (low && p.qat_scheme && (full ? p.full_finetuning_precision : p.lora_base_precision) !== 'default')
      issues.push('QAT 需要默认的基座精度')
    if (low && full && p.full_finetuning_precision === 'int8' && features?.int8_full_finetuning === false)
      issues.push('当前硬件或 Python 核心库不支持 INT8 全量训练')
    if (low && !full && verdict?.[p.lora_base_precision]?.supported === false)
      issues.push(verdict[p.lora_base_precision].reason || '当前 GPU 不支持此 LoRA 基座精度')
    if (p.gguf_int8_base === 'on' && verdict?.gguf_int8_base?.supported === false)
      issues.push(verdict.gguf_int8_base.reason || '当前 GPU 不支持 GGUF INT8 加速')
    if (
      !full &&
      p.offload_layers &&
      ['none', 'false', 'off', '0', 'no'].includes(p.gradient_checkpointing.toLowerCase())
    )
      issues.push('层卸载需要开启梯度检查点')
    if (p.async_checkpoint && asyncUnavailable(p.parallel_mode)) issues.push('所选并行策略不支持异步写入检查点')
    const mode = cap?.modes.find((item) => item.mode === p.parallel_mode)
    if (mode && !mode.available && p.parallel_mode !== 'auto')
      issues.push(mode.reason || '当前服务无法使用所选并行策略')
    if (mode?.min_gpus && p.gpu_ids.length && p.gpu_ids.length < mode.min_gpus)
      issues.push('当前策略至少需要 ' + mode.min_gpus + ' 张显卡')
    if ((p.parallel_mode === 'single' || !['text', 'vision'].includes(f.mode)) && p.gpu_ids.length > 1)
      issues.push('单设备模式最多指定一张显卡')
    if (p.parallel_mode === 'ddp' && ['text', 'vision'].includes(f.mode)) {
      if (p.offload_layers || ggufModel(f)) issues.push('DDP 需要关闭层卸载并使用 Safetensors 基座')
      if (
        (mlx || cpu) &&
        (!Number.isInteger(p.cpu_processes) ||
          p.cpu_processes < 2 ||
          p.cpu_processes > (cap?.max_cpu_processes ?? 8))
      )
        issues.push('请核对 CPU DDP 进程数')
    }
    if (
      p.offload_layers === 'auto' &&
      [p.offload_vram_gb, ...p.offload_vram_gb_per_device].some(
        (v) => v != null && String(v) !== '' && !(v > 0 && v <= 4096)
      )
    )
      issues.push('显存上限必须大于 0 且不超过 4,096 GiB')
  }
  if (cap && p.gpu_ids.some((id) => !cap.gpus.some((g) => g.index === id)))
    issues.push('恢复的显卡编号在当前服务中不可用')
  return issues
}
export function resetDeviceChoices(f: TrainForm, device: string) {
  Object.assign(f.p, {
    full_finetuning_precision: 'default',
    lora_base_precision: 'default',
    qat_scheme: '',
    qat_distill: null,
    offload_layers: null,
    offload_vram_gb: null,
    offload_vram_gb_per_device: [],
    offload_optimizer_state: false,
    offload_expert_lora_lower_rank: false,
    async_checkpoint: false,
    nvtx_ranges: false,
    fp8_experts_keep_sm80: false,
    gguf_int8_base: 'auto',
    gpu_ids: [],
    training_backend: 'auto',
    parallel_mode: 'auto',
    cpu_processes: 2,
    parallel_spec: '',
    fsdp2_row_sharded_embedding: false,
    block_cuda_graphs: 'auto',
    prefetch_depth: 2,
  })
  if (device === 'mlx')
    Object.assign(f.p, { loraplus_lr_ratio: null, label_smoothing_factor: null, neftune_noise_alpha: null })
  if (device === 'mlx' || device === 'cpu') f.drafter.enabled = false
}
