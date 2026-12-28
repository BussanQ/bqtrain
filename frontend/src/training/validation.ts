import { diagnostic, label } from '../words.ts'
import { type DeviceFeatures, deviceProblems, variantProblem } from './resources.ts'
import {
  type Capability,
  type MediaInfo,
  type TrainForm,
  supportsRoles,
  dataName,
  isPreference,
  isRL,
  customMap,
  mlxSchedulers,
  shortName,
} from './config.ts'

export type Issue = { step: number; message: string }
const integer = (n: unknown, min: number, max: number) =>
  typeof n === 'number' && Number.isInteger(n) && n >= min && n <= max
const decimal = (n: unknown, min: number, max: number) =>
  typeof n === 'number' && Number.isFinite(n) && n >= min && n <= max
const rate = (n: string | number) => Number(n) > 0 && Number(n) < 1
const set = (n: unknown) => n != null && n !== ''
import { repositoryName, localPath } from './catalog.ts'
export function validate(
  f: TrainForm,
  device = '',
  cap?: Capability,
  features?: DeviceFeatures,
  info?: MediaInfo,
  member = false
): Issue[] {
  const issues: Issue[] = []
  const fail = (step: number, message: string) => issues.push({ step, message: diagnostic(message) })
  const { mode, objective, p, media: m } = f
  const media = mode === 'diffusion'
  const mlx = device === 'mlx'
  const cpu = device === 'cpu'
  const rl = isRL(objective)
  if (!(media ? m.base_model : p.model_name).trim()) fail(0, '请选择模型或填写模型标识。')
  if (!dataName(f)?.trim()) fail(1, '请选择训练数据集。')
  if (
    !media &&
    p.model_name.trim() &&
    !p.model_local_path &&
    !localPath(p.model_name) &&
    !repositoryName(p.model_name, 'models')
  )
    fail(
      0,
      '请填写绝对路径或有效的 Hub 模型标识。每段最多 96 个字符，不能含连续的点或短横线，也不能以 .git 结尾。'
    )
  if (!media && f.source === 'hub' && p.hf_dataset.trim() && !repositoryName(p.hf_dataset, 'datasets'))
    fail(1, '请填写有效的 Hub 数据集标识。每段最多 96 个字符，不能含连续的点或短横线，也不能以 .git 结尾。')
  if (member && !media) {
    if (['vision', 'audio', 'decision'].includes(mode))
      fail(0, '成员训练可选本地文本、偏好与嵌入任务，图像生成请使用媒体训练。')
    if (f.source === 's3') fail(1, '成员训练仅可使用当前账号内的数据，不支持 S3 凭据。')
    if (f.source === 'hub' && p.hf_dataset && (!p.dataset_local_path || p.dataset_streaming))
      fail(1, '请先下载数据集，选择账号内的缓存版本并关闭流式读取。')
    if (
      f.trustFingerprint ||
      p.enable_wandb ||
      p.enable_tensorboard ||
      f.drafter.enabled ||
      (f.objective === 'grpo' && f.grpo.use_vllm)
    )
      fail(3, '成员训练不支持自定义代码、外部日志、草稿训练或 vLLM。')
  }
  if (media) {
    const id = m.model_family
    if (id === 'moss-image' && !f.trustFingerprint) fail(0, '请检查并允许此版本的 MOSS 管线。')
    const family = info?.families.find((f) => f.name === id)
    const frames = family?.is_video || id === 'wan' ? [family?.min_frames ?? 5, family?.frame_stride ?? 4] : null
    if (frames && (!integer(m.num_frames, frames[0], 129) || (m.num_frames - frames[0]) % frames[1]))
      fail(2, '采样帧数从 ' + frames[0] + ' 开始，每次增加 ' + frames[1] + '，最多 129 帧。')
    const multiple = family?.resolution_multiple || (['', 'sd15', 'sdxl'].includes(id) ? 8 : 16)
    if (m.resolution % multiple) fail(2, '此模型的分辨率应为 ' + multiple + ' 的倍数。')
    if (m.sample_every && !m.sample_prompts.some((v) => v.trim())) fail(3, '请填写采样提示词或关闭定期预览。')
    if (!m.output_dir.trim()) fail(0, '请指定输出目录。')
    if (/[\\/]/.test(m.output_dir) || /^\./.test(m.output_dir)) fail(0, '请填写单个新目录名，不能以点开头。')
    if (!integer(m.resolution, 64, 2048) || m.resolution % 8) fail(2, '图像分辨率需为 64 到 2048 间的 8 的倍数。')
    if (f.bySteps ? !integer(m.train_steps, 1, 100000) : !integer(m.num_epochs, 1, 1000))
      fail(2, '请填写有效的训练步数或轮数。')
    if (!rate(m.learning_rate)) fail(2, '学习率应大于 0 且小于 1。')
    if (!integer(m.train_batch_size, 1, 64) || !integer(m.gradient_accumulation_steps, 1, 256))
      fail(2, '请核对每批样本数与梯度累积步数。')
    if (
      !integer(m.lora_rank, 1, 320) ||
      (set(m.lora_alpha) && !integer(m.lora_alpha, 1, 640)) ||
      !decimal(m.lora_dropout, 0, 1) ||
      m.lora_dropout === 1
    )
      fail(2, '请核对 LoRA 的秩、缩放和随机失活比例。')
    if (m.block_swap && m.block_swap !== 'off' && m.base_precision === 'bf16' && !m.gradient_checkpointing)
      fail(3, '层交换需要开启梯度检查点。')
    if (m.sample_every && m.sample_prompts.filter((v) => v.trim()).length > 4)
      fail(3, '最多可设置 4 条预览提示词。')
    if (
      !integer(m.save_steps, 0, 100000) ||
      !integer(m.save_total_limit, 0, 100) ||
      !integer(m.sample_every, 0, 100000)
    )
      fail(3, '请核对检查点和预览间隔。')
    return issues
  }
  const full = objective === 'full'
  if (!integer(p.max_seq_length, 2, 2000000)) fail(0, '序列长度应为 2 到 2,000,000 之间的整数。')
  if (rl && mode !== 'text') fail(0, '偏好训练与 GRPO 目前仅支持文本模式。')
  if (objective === 'grpo' && (mlx || cpu) && f.grpo.use_vllm) fail(2, 'vLLM 生成需要 CUDA，请关闭 vLLM。')

  if ((mlx || cpu) && (p.model_format === 'gguf' || /[.-]gguf$/i.test(p.model_name)))
    fail(0, 'GGUF 训练需要 CUDA 和 Unsloth，请选择 Safetensors 模型。')
  if (
    !full &&
    !['decision', 'embedding'].includes(mode) &&
    set(p.loraplus_lr_ratio) &&
    (!decimal(p.loraplus_lr_ratio, 0, 1024) || p.loraplus_lr_ratio === 0)
  )
    fail(2, 'LoRA+ 学习率倍率应大于 0 且不超过 1024。')
  if (objective === 'cpt') {
    if (!p.target_modules.some((name) => name.trim() && !['embed_tokens', 'lm_head'].includes(name.trim())))
      fail(2, '继续预训练至少需要一个投影模块，例如 q_proj')
    if (
      set(p.embedding_learning_rate) &&
      (!decimal(p.embedding_learning_rate, 0, 1) ||
        p.embedding_learning_rate === 0 ||
        p.embedding_learning_rate === 1)
    )
      fail(2, '嵌入学习率须大于 0 且小于 1。')
  }
  if (mode === 'embedding' && objective === 'cpt') fail(0, '嵌入模型支持 LoRA 和全量微调。')
  if (mode === 'decision' && p.decision_head === 'd1' && device && !mlx)
    fail(0, 'd1 仅支持 Apple Silicon 上的 LFM3-VL 和 LFM3-Omni。')
  if (mode === 'decision' && objective === 'cpt') fail(0, '决策模型不支持继续预训练。')
  if (mode === 'decision' && p.decision_head && cpu) fail(0, '结构化决策训练需要 MLX 或 CUDA。')
  if (
    mode === 'decision' &&
    p.decision_head === 'clef' &&
    set(p.decision_head_width) &&
    (!integer(p.decision_head_width, 64, 4096) || p.decision_head_width! % 64 !== 0)
  )
    fail(0, '决策头宽度应为 64 到 4096 之间的 64 的倍数。')
  if (mode === 'vision' && set(p.vision_image_size) && !integer(p.vision_image_size, 256, 2048))
    fail(0, '图像长边应在 256 到 2048 之间。')
  if (f.source === 's3' && !f.s3.use_iam_role && (!f.s3.access_key_id.trim() || !f.s3.secret_access_key.trim()))
    fail(1, '请填写 S3 密钥对，或使用 IAM 角色。')
  if (f.source === 'hub' && p.dataset_streaming && mode === 'text' && !rl) {
    if (!f.bySteps) fail(2, '流式数据没有固定长度，请按步数训练。')
    if (p.eval_steps && (!p.eval_split || p.eval_split === p.train_split)) fail(1, '流式评估需要独立的验证分片。')
  }
  const from = p.dataset_slice_start,
    to = p.dataset_slice_end
  if (
    (set(from) && !integer(from, 0, 1e9)) ||
    (set(to) && !integer(to, 0, 1e9)) ||
    (from != null && to != null && set(to) && from > to)
  )
    fail(1, '切片行号从 0 开始，结束行须不小于起始行。')
  if (!isPreference(objective) && !decimal(p.eval_steps, 0, 1)) fail(1, '验证间隔须为 0 到 1 的比例。')
  if (supportsRoles(f) && f.manualMapping && !rl && objective !== 'cpt' && p.format_type !== 'raw') {
    try {
      const map = customMap(f)
      if (!map || !Object.keys(map).some((k) => !k.startsWith('__')))
        fail(1, '请为数据列指定角色，或关闭手动映射。')
    } catch {
      fail(1, '标签映射必须是有效的 JSON 对象。')
    }
  }
  if (!integer(p.batch_size, 1, 4096) || !integer(p.gradient_accumulation_steps, 1, 4096))
    fail(2, '每批样本数和累积步数应为 1 到 4096 之间的整数。')
  if (f.bySteps ? !integer(p.max_steps, 1, 1000000) : !integer(p.num_epochs, 1, 1000))
    fail(2, '请填写有效的训练步数或轮数。')
  if (mlx && !mlxSchedulers.includes(p.lr_scheduler_type)) fail(2, '请选择 MLX 支持的学习率调度。')
  if (!rate(p.learning_rate)) fail(2, '学习率应大于 0 且小于 1。')
  if (f.warmupBySteps ? !integer(p.warmup_steps, 0, 1000000) : !decimal(p.warmup_ratio, 0, 1))
    fail(2, '请核对预热步数或比例。')
  if (!decimal(p.weight_decay, 0, 10) || !integer(p.random_seed, 0, 4294967295))
    fail(2, '请核对权重衰减和随机种子。')
  if (!full) {
    if (
      !integer(p.lora_r, 1, 16384) ||
      !integer(p.lora_alpha, 1, 32768) ||
      !decimal(p.lora_dropout, 0, 1) ||
      p.lora_dropout === 1
    )
      fail(2, '请核对 LoRA 的秩、缩放和随机失活比例。')
    const unsupported = variantProblem(f, device, f.variant)
    if (unsupported) fail(2, unsupported)
    if (f.variant === 'use_pissa' && p.load_in_4bit) fail(0, 'PiSSA 需要 16 位基础模型，请关闭 4 位加载。')
  }
  if ([p.adam_beta1, p.adam_beta2].some((v) => set(v) && (!decimal(v, 0, 1) || v === 1)))
    fail(2, 'Adam 的 β 参数应在 0 到 1 之间且小于 1。')
  if (
    [p.max_grad_norm, p.max_grad_value, p.max_grad_leaf_norm].some(
      (v) => set(v) && (!Number.isFinite(v) || v! < 0)
    )
  )
    fail(2, '梯度裁剪上限必须为非负数。')
  if (isPreference(objective)) {
    const q = f.preference
    if (objective === 'kto' && p.batch_size < 2 && q.loss_type !== 'apo_zero_unpaired')
      fail(2, 'KTO 每批至少需要两条样本。')
    if (
      objective === 'kto' &&
      [q.desirable_weight, q.undesirable_weight].some((v) => set(v) && (!decimal(v, 0, 100) || v === 0))
    )
      fail(2, 'KTO 样本权重应大于 0 且不超过 100。')
    if (set(q.max_prompt_length) && !integer(q.max_prompt_length, 8, Math.min(131072, p.max_seq_length - 1)))
      fail(2, '提示长度需至少 8 个词元，并预留回答空间。')
    if (set(q.beta) && (!decimal(q.beta, 0, 10) || q.beta === 0)) fail(2, '偏好强度应大于 0 且不超过 10。')
  }
  if (objective === 'grpo') {
    const g = f.grpo
    if (!integer(g.num_generations, 2, 64) || (p.batch_size * p.gradient_accumulation_steps) % g.num_generations)
      fail(2, '每步样本数须为每组生成数量的整数倍。')
    if (
      !integer(g.max_completion_length, 8, 131072) ||
      (set(g.max_prompt_length) && !integer(g.max_prompt_length, 8, 131072))
    )
      fail(2, 'GRPO 提示和生成长度应在 8 到 131,072 之间。')
    if (!decimal(g.temperature, 0, 4) || g.temperature === 0) fail(2, '采样温度应大于 0 且不超过 4。')
    if (g.use_vllm && p.gpu_ids.length > 1) fail(3, 'vLLM 生成最多选择一张显卡。')
    const mem = g.vllm_gpu_memory_utilization
    if (g.use_vllm && set(mem) && !(mem! > 0.05 && mem! < 0.96))
      fail(2, 'vLLM 的显存比例应大于 0.05 且小于 0.96。')
    if (g.max_completion_length + (g.max_prompt_length || 1) > p.max_seq_length)
      fail(2, '提示和生成长度之和不得超过序列长度。')
    if (
      !g.rewards.length ||
      g.rewards.length > 8 ||
      g.rewards.some((r) => r.type === 'regex_match' && !r.pattern.trim())
    )
      fail(2, '请至少配置一条有效的奖励规则。')
    if (g.rewards.some((r) => !decimal(r.weight, -100, 100))) fail(2, 'GRPO 奖励权重必须在 -100 到 100 之间')
    else if (g.rewards.length && g.rewards.every((r) => r.weight === 0))
      fail(2, '至少一项 GRPO 奖励的权重需要非零')
    if (set(g.beta) && !decimal(g.beta, 0, 10)) fail(2, 'GRPO 的 KL 系数应在 0 到 10 之间。')
  }
  for (const problem of deviceProblems(f, device, cap, features)) fail(3, problem)
  if (!integer(p.save_steps, 0, 1000000) || !integer(p.save_total_limit, 0, 100))
    fail(3, '请核对检查点间隔和保留数量。')
  if (!rl && p.parallel_mode === 'custom' && !p.parallel_spec.trim()) fail(3, '请填写并行布局。')
  if (!rl && p.offload_layers && p.gradient_checkpointing === 'false') fail(3, '层卸载需要开启梯度检查点。')
  if (
    f.drafter.enabled &&
    (rl ||
      objective === 'cpt' ||
      mode !== 'text' ||
      (cpu && cap?.device !== 'mlx') ||
      p.gpu_ids.length > 1 ||
      !['auto', 'single'].includes(p.parallel_mode) ||
      p.model_format === 'gguf' ||
      /gguf$/i.test(p.model_name))
  )
    fail(3, '草稿训练需要单设备的 Safetensors 文本模型及 Unsloth 计算库。')
  if (
    f.drafter.enabled &&
    (!integer(f.drafter.max_examples, 1, 100000) ||
      !integer(f.drafter.draft_steps, 1, 8) ||
      !decimal(f.drafter.epochs, 0.1, 20))
  )
    fail(3, '请核对草稿模型的样本数、轮次与草稿步数。')
  return issues.sort((a, b) => a.step - b.step)
}
export function runSummary(f: TrainForm) {
  const media = f.mode === 'diffusion'
  const model = media ? f.media.base_model : f.p.model_name
  const amount = f.bySteps
    ? (media ? f.media.train_steps : f.p.max_steps) + label(' 步')
    : (media ? f.media.num_epochs : f.p.num_epochs) + label(' 轮')
  return [shortName(model), shortName(dataName(f)), amount].join(' · ')
}
