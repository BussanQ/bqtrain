import { label } from '../words.ts'
import { formattedDate } from '../formatting.ts'
import type { Json, Plan } from './config.ts'

export type OptionalNumber = number | null | undefined
export type Point = [number, number]
export type MetricMap = Record<string, Point[]>
type Line = Array<number | null>
type RecordRow = { step: number; rewards?: Record<string, number> } & Json
export interface Series {
  truncated?: boolean
  first_step?: number
  last_step?: number
  video_loss_steps?: Line
  audio_loss_steps?: Line
  steps?: Line
  loss?: Line
  lr?: Line
  grad_norm?: Line
  grad_norm_steps?: Line
  eval_steps?: Line
  eval_loss?: Line
  video_loss?: Line
  audio_loss?: Line
  rl?: RecordRow[]
  step_history?: Line
  loss_history?: Line
  loss_step_history?: Line
  lr_history?: Line
  lr_step_history?: Line
  grad_norm_history?: Line
  grad_norm_step_history?: Line
  eval_loss_history?: Line
  eval_step_history?: Line
  rl_history?: RecordRow[]
  final_epoch?: number
  final_num_tokens?: number
}
export interface Peaks {
  backend?: string
  gpu_peak_allocated_bytes?: number
  gpu_peak_reserved_bytes?: number
  host_peak_rss_bytes?: number
  host_peak_commit_bytes?: number
}
export interface Sample {
  step: number
  path: string
  prompt: string
  seed?: number
}
export interface Drafter {
  strategy: string
  status: string
  path?: string
  step?: number
  total_steps?: number
  loss?: number
  samples?: number
}
export interface Progress {
  initial_step?: number
  steps_per_second?: number
  streaming?: boolean
  transfer?: { bytes_done: number; bytes_total: number; bytes_per_second: number; eta_seconds: number }
  eval_steps?: number
  metric_steps?: Record<string, number>
  video_loss?: number
  audio_loss?: number
  backend?: string
  step: number
  total_steps: number
  loss?: number
  learning_rate?: number
  epoch?: number
  elapsed_seconds?: number
  eta_seconds?: number
  grad_norm?: number
  num_tokens?: number
  eval_loss?: number
  output_dir?: string
  rl_metrics?: Json
  memory_peaks?: Peaks
  job_id?: string
  drafter?: Drafter
  model_download_repo_id?: string
}
export interface Live {
  stopping?: boolean
  save_requested?: boolean
  job_id: string
  start_request_id?: string
  start_request_state?: string
  phase: string
  is_training_running: boolean
  message: string
  error?: string
  warnings: string[]
  details?: Progress
  parallel?: Plan
  metric_history?: Series
  memory_peaks?: Peaks
}
export interface MediaLive extends Progress {
  start_request_state?: string
  start_request_id?: string
  stopping?: boolean
  save_requested?: boolean
  job_id: string
  active: boolean
  status: string
  message: string
  samples: Sample[]
  metric_history?: Series
  avg_loss?: number
  lora_path?: string
  ema_path?: string
  family?: string
  base_model?: string
  catalog_path?: string
  samples_per_second?: number
  peak_memory_gb?: number
  num_images?: number
  started_at?: number
  updated_at?: number
  checkpoint_step?: number
  checkpoint_path?: string
  preparation?: { stage: string; done?: number; total?: number }
  model_load_progress?: { done: number; total: number; unit: string; label: string }
  download_progress?: { bytes_done: number; bytes_total: number; label: string }
  resume_blocked_reason?: string
}
export interface Run extends Peaks {
  family?: string
  drafter?: Drafter
  legacy?: boolean
  id: string
  status: string
  model_name: string
  project_name?: string
  dataset_name: string
  display_name?: string
  started_at: string | number
  ended_at?: string | number
  total_steps?: number
  final_step?: number
  final_loss?: number
  output_dir?: string
  duration_seconds?: number
  error_message?: string
  loss_sparkline?: number[]
  can_resume: boolean
  resume_blocked_reason?: string
  resumed_later?: boolean
  artifacts_available: boolean
  can_delete_artifacts?: boolean
  artifact_path?: string
  preview_ref?: string
  preview_sig?: string
  diffusion?: boolean
  adapter?: string
  catalog_path?: string
  checkpoint_path?: string
  checkpoint_step?: number
}
export interface RunDetail {
  run: Run
  config: Json
  metrics: Series
  samples?: Sample[]
  lora_path?: string
  ema_path?: string
}
export interface MediaRun extends Peaks {
  job_id: string
  status: string
  message: string
  family?: string
  base_model?: string
  adapter?: string
  saved: boolean
  display_name?: string
  can_delete_artifacts?: boolean
  artifact_path?: string
  catalog_path?: string
  step: number
  total_steps: number
  avg_loss?: number
  loss?: number
  started_at?: number
  ended_at?: number
  output_dir?: string
  can_resume: boolean
  checkpoint_path?: string
  checkpoint_step?: number
  resume_blocked_reason?: string
  config?: Json
  metric_history?: Series
  samples?: Sample[]
  lora_path?: string
  ema_path?: string
}
export const phases: Record<string, string> = {
  idle: '空闲',
  loading_model: '加载模型',
  loading_dataset: '加载数据',
  configuring: '准备中',
  training: '训练中',
  training_drafter: '训练草稿模型',
  finalizing: '保存中',
  completed: '已完成',
  complete: '已完成',
  error: '失败',
  failed: '失败',
  stopped: '已停止',
  running: '训练中',
  starting: '启动中',
  preparing: '准备中',
  cancelled: '已取消',
  pending: '等待中',
  queued: '已排队',
  saving: '保存中',
  finished: '已完成',
  stopping: '正在停止',
}
export const metricNames: Record<string, string> = {
  loss: '训练损失',
  eval_loss: '验证损失',
  lr: '学习率',
  grad_norm: '梯度范数',
  video_loss: '视频损失',
  audio_loss: '音频损失',
  reward: '奖励',
  eval_reward: '评估奖励',
  eval_kl: '评估 KL 散度',
  eval_completion_length: '评估回答长度',
  entropy: '熵',
  reward_std: '奖励标准差',
  kl: 'KL 散度',
  completion_length: '回答长度',
  clipped_ratio: '裁切比例',
  chosen_reward: '偏好奖励',
  rejected_reward: '拒绝奖励',
  reward_margin: '奖励差',
  reward_accuracy: '奖励准确率',
  log_odds_ratio: '对数优势比',
  nll_loss: '负对数似然',
}
export const metricLabel = (key: string) =>
  Object.hasOwn(metricNames, key) ? metricNames[key] : key.replace(/^rewards\./, '奖励 · ')
export const pct = (a: OptionalNumber, b: OptionalNumber) =>
  a && b ? Math.min(100, Math.max(0, (a / b) * 100)) : 0
export function fmt(value: OptionalNumber, places = 4) {
  if (value == null || !Number.isFinite(value)) return '—'
  if (value !== 0 && (Math.abs(value) < Math.pow(10, -places) || Math.abs(value) > 1e9))
    return value.toExponential(2)
  return Number(value.toFixed(places)).toLocaleString('zh-CN', { maximumFractionDigits: places })
}
export function duration(s: OptionalNumber) {
  if (s == null || s < 0 || !Number.isFinite(s)) return '—'
  if (s > 0 && s < 1) return s < 0.01 ? label('<0.01 秒') : fmt(s, 2) + label(' 秒')
  const h = Math.floor(s / 3600)
  const m = Math.floor(s / 60) % 60
  const sec = Math.floor(s % 60)
  return (h ? h + label(' 小时 ') : '') + (h || m ? m + label(' 分 ') : '') + sec + label(' 秒')
}
export function size(bytes: OptionalNumber) {
  if (bytes == null || bytes < 0 || !Number.isFinite(bytes)) return '—'
  const u = Math.min(4, Math.max(0, Math.floor(Math.log2(Math.max(1, bytes)) / 10)))
  return fmt(bytes / 1024 ** u, 2) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB'][u]
}
export const timestamp = (v?: string | number) => (typeof v === 'number' ? v * 1000 : v ? Date.parse(v) : NaN)
export function date(v?: string | number) {
  if (!Number.isFinite(timestamp(v))) return '—'
  return formattedDate(timestamp(v), {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  })
}
export const title = (r: Run) => r.display_name || r.project_name || r.adapter || r.model_name || r.id
export function mediaDetail(d: MediaRun): RunDetail {
  return {
    run: {
      id: d.job_id,
      backend: d.backend,
      diffusion: true,
      status: d.status,
      model_name: d.base_model || d.family || '图像与视频',
      display_name: d.display_name || d.adapter,
      can_delete_artifacts: d.can_delete_artifacts,
      artifact_path: d.artifact_path,
      dataset_name: String(d.config?.data_dir || d.family || ''),
      started_at: d.started_at || '',
      ended_at: d.ended_at,
      duration_seconds: d.ended_at && d.started_at ? d.ended_at - d.started_at : undefined,
      output_dir: d.output_dir,
      final_step: d.step,
      total_steps: d.total_steps,
      final_loss: d.avg_loss ?? d.loss,
      error_message: ['error', 'failed'].includes(d.status) ? d.message : undefined,
      artifacts_available: d.saved,
      can_resume: d.can_resume,
      resume_blocked_reason: d.resume_blocked_reason,
      catalog_path: d.catalog_path,
      checkpoint_path: d.checkpoint_path,
      checkpoint_step: d.checkpoint_step,
      gpu_peak_allocated_bytes: d.gpu_peak_allocated_bytes,
      gpu_peak_reserved_bytes: d.gpu_peak_reserved_bytes,
      host_peak_rss_bytes: d.host_peak_rss_bytes,
      host_peak_commit_bytes: d.host_peak_commit_bytes,
    },
    config: d.config || {},
    metrics: d.metric_history || {},
    samples: d.samples,
    lora_path: d.lora_path,
    ema_path: d.ema_path,
  }
}
function add(map: MetricMap, key: string, x: unknown, y: unknown) {
  if (typeof x !== 'number' || typeof y !== 'number' || !Number.isFinite(x) || !Number.isFinite(y) || x < 0) return
  const points = (map[key] ??= [])
  const last = points.at(-1)
  if (last?.[0] === x) last[1] = y
  else if (!last || last[0] < x) points.push([x, y])
}
const rewardKeys: Record<string, string> = {
  'rewards/chosen': 'chosen_reward',
  'rewards/rejected': 'rejected_reward',
  'rewards/margins': 'reward_margin',
  'rewards/accuracies': 'reward_accuracy',
  'completions/mean_length': 'completion_length',
  'completions/clipped_ratio': 'clipped_ratio',
  'eval_completions/mean_length': 'eval_completion_length',
  'rewards/mean': 'reward',
  'eval_rewards/mean': 'eval_reward',
}
function rlRecord(map: MetricMap, x: number, data: Json) {
  for (const [key, v] of Object.entries(data)) {
    if (key === 'rewards' && v && typeof v === 'object') {
      for (const [k, val] of Object.entries(v)) add(map, 'rewards.' + k, x, val)
    } else if (key !== 'step') add(map, Object.hasOwn(rewardKeys, key) ? rewardKeys[key] : key, x, v)
  }
}
// A series can have its own sparse step axis. Never filter nulls before pairing.
export function metrics(s?: Series, latest?: Progress): MetricMap {
  const map: MetricMap = Object.create(null)
  const steps = s?.steps || s?.step_history || []
  function series(key: string, ys?: Line, xs?: Line) {
    const x = xs?.length ? xs : steps
    ys?.forEach((y, i) => add(map, key, x[i], y))
  }
  series('loss', s?.loss || s?.loss_history, s?.loss_step_history)
  series('eval_loss', s?.eval_loss || s?.eval_loss_history, s?.eval_steps || s?.eval_step_history)
  series('lr', s?.lr || s?.lr_history, s?.lr_step_history)
  series('grad_norm', s?.grad_norm || s?.grad_norm_history, s?.grad_norm_steps || s?.grad_norm_step_history)
  series('video_loss', s?.video_loss, s?.video_loss_steps)
  series('audio_loss', s?.audio_loss, s?.audio_loss_steps)
  for (const r of s?.rl || s?.rl_history || []) rlRecord(map, r.step, r)
  if (latest?.step && latest.step > 0) {
    const at = (key: string) => latest.metric_steps?.[key] ?? latest.step
    for (const k of ['loss', 'eval_loss', 'grad_norm', 'video_loss', 'audio_loss'] as const)
      add(map, k, at(k), latest[k])
    add(map, 'lr', at('learning_rate'), latest.learning_rate)
    if (latest.rl_metrics) rlRecord(map, at('rl_metrics'), latest.rl_metrics)
  }
  return map
}
export function csv(map: MetricMap) {
  const cols = Object.keys(map)
  const rows = new Map<number, (number | string)[]>()
  cols.forEach((k, col) => {
    for (const [step, v] of map[k]) {
      const r = rows.get(step) || [step, ...cols.map(() => '')]
      r[col + 1] = v
      rows.set(step, r)
    }
  })
  const names = cols.map((k) => '"' + k.replace(/^[=+\-@\t\r\n]/, "'$&").replace(/"/g, '""') + '"')
  return [
    ['step', ...names].join(','),
    ...[...rows.keys()].sort((a, b) => a - b).map((k) => rows.get(k)!.join(',')),
  ].join('\r\n')
}
export function safeConfig(config: Json): Json {
  const hidden =
    /^(?:hf_token|wandb_token|access_key_id|secret_access_key|accessKeyId|secretAccessKey|approved_remote_code_fingerprint|trust_remote_code|start_request_id|resume_from_checkpoint|resumed_from_job_id)$/i
  return JSON.parse(JSON.stringify(config, (k, v) => (hidden.test(k) ? undefined : v)))
}
