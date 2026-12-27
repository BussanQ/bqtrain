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
  if (!d.config || !Object.keys(d.config).length) throw new Error('旧记录没有可复用的训练参数。')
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
