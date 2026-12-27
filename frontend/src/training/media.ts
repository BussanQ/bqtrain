import { applyFields, diffusion, type Family, type Json, type MediaDataset, type TrainForm } from './config.ts'

const serverFields = {
  familyName: 'model_family',
  steps: 'train_steps',
  epochs: 'num_epochs',
  learningRate: 'learning_rate',
  rank: 'lora_rank',
  resolution: 'resolution',
  frames: 'num_frames',
  batchSize: 'train_batch_size',
  gradAccum: 'gradient_accumulation_steps',
  seed: 'seed',
  saveSteps: 'save_steps',
  sampleEvery: 'sample_every',
  saveTotalLimit: 'save_total_limit',
  lrScheduler: 'lr_scheduler',
  lrWarmupSteps: 'lr_warmup_steps',
  gradCheckpoint: 'gradient_checkpointing',
  randomFlip: 'random_flip',
  cfgDropout: 'cfg_dropout',
  loraDropout: 'lora_dropout',
  precision: 'mixed_precision',
  basePrecision: 'base_precision',
  compileTransformer: 'compile_transformer',
} as const
export function mediaParams(f: TrainForm, family?: Family): Json {
  const m = f.media
  const preset = Object.fromEntries(Object.entries(serverFields).map(([k, field]) => [k, m[field]]))
  const custom = !family?.base_repos.includes(m.base_model)
  return {
    ...preset,
    baseChoice: custom ? '__custom__' : m.base_model,
    customBase: custom ? m.base_model : '',
    durationUnit: f.bySteps ? 'steps' : 'epochs',
    flowShiftMode: typeof m.flow_shift === 'number' ? 'custom' : 'default',
    flowShift: typeof m.flow_shift === 'number' ? m.flow_shift : 3,
    bucketing: m.bucketing ?? !!family?.supports_bucketing,
  }
}
export function useMediaParams(f: TrainForm, data: Json, families: Family[]) {
  const family = families.find((c) => c.name === data.familyName)
  const next = diffusion()
  applyFields(next, family?.defaults || {})
  applyFields(next, Object.fromEntries(Object.entries(serverFields).map(([k, field]) => [field, data[k]])))
  next.flow_shift = data.flowShiftMode === 'custom' && typeof data.flowShift === 'number' ? data.flowShift : null
  next.bucketing =
    typeof data.bucketing === 'boolean' && family?.supports_bucketing !== false ? data.bucketing : null
  const base = data.baseChoice === '__custom__' ? data.customBase : data.baseChoice
  next.base_model = typeof base === 'string' && base ? base : family?.default_base || ''
  if (family?.supports_checkpoints === false) next.save_steps = 0
  if (family?.supports_samples === false) next.sample_every = 0
  if (family?.supports_compile === false) next.compile_transformer = 'auto'
  const { data_dir, output_dir, instance_prompt, caption_column, sample_prompts } = f.media
  f.bySteps = data.durationUnit !== 'epochs'
  f.media = { ...next, data_dir, output_dir, instance_prompt, caption_column, sample_prompts }
}
export function deployment(families: Family[], base: string, familyName?: string) {
  const row =
    families.find((x) => x.name === familyName) ||
    families.find((x) => x.base_repos.includes(base) || x.default_base === base)
  return { type: row?.is_video ? 'video' : 'image', model: row?.deploy_bases?.[base] || row?.deploy_base || base }
}
export function suggestedSteps(f: TrainForm, family?: Family, data?: MediaDataset) {
  const hint = family?.step_guidance
  if (!hint || !data || !hint.items || !hint.steps || !hint.batch_size) return null
  const n = family?.is_video ? data.clip_count : data.image_count
  const batch = f.media.train_batch_size * f.media.gradient_accumulation_steps * Math.max(1, f.media.num_gpus)
  if (!n || !Number.isFinite(batch) || batch <= 0) return null
  return Math.min(100000, Math.max(1, Math.round((((hint.steps * hint.batch_size) / hint.items) * n) / batch)))
}
