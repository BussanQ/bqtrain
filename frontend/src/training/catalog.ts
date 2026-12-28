import type { TrainForm, Capability } from './config'

export type Kind = 'models' | 'datasets'
export type Footprint = { lora: number; qlora: number; full: number; cpu: number }
export type CatalogRow = {
  id: string
  pipeline_tag?: string
  library_name?: string
  format?: string
  gated?: boolean
  private?: boolean
  downloads?: number
  likes?: number
  memory?: Footprint
}

export function repositoryName(raw: string, kind: Kind): string {
  let id = raw.trim()
  if (id.startsWith('https://')) {
    try {
      const url = new URL(id)
      if (
        !['huggingface.co', 'hf.co'].includes(url.host) ||
        url.username ||
        url.password ||
        url.search ||
        url.hash
      )
        return ''
      const parts = url.pathname.split('/').filter(Boolean)
      if (parts[0] === 'datasets' || parts[0] === 'models') {
        if (parts.shift() !== kind) return ''
      } else if (kind === 'datasets') return ''
      id = parts.join('/')
    } catch {
      return ''
    }
  }
  const parts = id.split('/')
  return parts.length <= 2 &&
    parts.every((p) => /^[\w][\w.-]{0,95}$/.test(p) && !/(?:\.\.|--|\.git$|[-.]$)/i.test(p))
    ? id
    : ''
}
export function localPath(path: string) {
  return /^(?:\/|[a-z]:[\\/]|\\\\[^\\/]+[\\/])/i.test(path.trim())
}
export function modelBudget(form: TrainForm, device: string, gpus?: Capability['gpus']) {
  const p = form.p
  const full = form.objective === 'full'
  const force16 =
    form.mode === 'embedding' ||
    (form.mode === 'decision' &&
      (p.decision_head === 'd1' ||
        p.decision_head === 'laya' ||
        form.decisionLayout === 'laya' ||
        !!p.model_subfolder))
  const key: keyof Footprint = full
    ? 'full'
    : device === 'cpu'
      ? 'cpu'
      : p.load_in_4bit && !force16 && !p.qat_scheme && p.lora_base_precision === 'default'
        ? 'qlora'
        : 'lora'
  const cards = p.gpu_ids.length ? p.gpu_ids.flatMap((i) => gpus?.filter((g) => g.index === i) || []) : gpus || []
  const limit =
    ['cuda', 'rocm', 'xpu'].includes(device) &&
    cards.length > 0 &&
    !(p.parallel_mode === 'auto' && p.gpu_ids.length > 1) &&
    ['auto', 'single', 'ddp', ''].includes(p.parallel_mode)
      ? p.parallel_mode === 'ddp'
        ? Math.min(...cards.map((c) => c.total_gb))
        : cards[0]?.total_gb
      : undefined
  return { key, limit }
}

export function budgetStatus(estimate?: number, limit?: number) {
  return !estimate || !limit ? '' : estimate > limit ? 'over' : estimate >= limit * 0.82 ? 'tight' : ''
}
