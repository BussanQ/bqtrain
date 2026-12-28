import { api } from '../api'
import { mediaDetail, type RunDetail, type MediaRun } from './metrics'
import { hydrate } from './config'

export async function getDetail(id: string, media: boolean): Promise<RunDetail> {
  const root = '/api/train/' + (media ? 'diffusion/' : '') + 'runs/' + encodeURIComponent(id)
  if (media) return mediaDetail(await api<MediaRun>(root))
  return api<RunDetail>(root)
}
export function fromRecord(d: RunDetail, resume: boolean) {
  const run = d.run
  if (!d.config || !Object.keys(d.config).length) throw new Error('该记录没有可复用的训练参数。')
  const form = hydrate(d.config, !!run.diffusion)
  if (resume) {
    if (!run.can_resume || !run.output_dir)
      throw new Error(run.resume_blocked_reason || '找不到完整的可恢复检查点。')
    form.resume = run.checkpoint_path || run.output_dir
    form.parent = run.id
    if (typeof d.config.model_snapshot_path === 'string') form.modelSnapshot = d.config.model_snapshot_path
    if (typeof d.config.dataset_snapshot_path === 'string') form.datasetSnapshot = d.config.dataset_snapshot_path
  }
  // Each run, including a resumed one, gets a fresh output directory.
  if (run.diffusion) form.media.output_dir = ''
  return form
}

export type RunSummary = Pick<RunDetail, 'run' | 'config'>
export function chatArtifact(summary?: RunSummary) {
  if (!summary) return
  const { run, config } = summary
  if (
    run.diffusion ||
    !run.artifacts_available ||
    config.is_embedding ||
    config.is_decision ||
    config.is_dataset_image ||
    config.is_dataset_audio
  )
    return
  return run.artifact_path || run.output_dir
}
export function modelChatParams(detail: RunSummary, compare = false) {
  const model = chatArtifact(detail)
  if (!model) return
  const params: Record<string, string> = { model, new: '1' }
  if (detail.config.training_type !== 'Full Finetuning') params.is_lora = '1'
  if (compare && detail.run.model_name) params.compare = detail.run.model_name
  return params
}
