import { api, blobURL, external } from '../api'
import { query, repoId, type HubRecord, type Kind } from './catalog'

interface Health {
  hub_source?: string
  hub_proxy?: string
  native?: boolean
  mirror?: boolean
  modelscope_pages?: { aliases: Record<string, Record<string, string>>; orgs: Record<string, string> }
}
export interface HubSource {
  name: string
  base: string
  modelScope: boolean
  links?: Health['modelscope_pages']
}
export async function hubSource(): Promise<HubSource> {
  const health = await api<Health>('/api/health')
  const modelScope = health.hub_source === 'modelscope'
  const proxy =
    health.hub_proxy && /^\/api\/hub\/proxy\/[a-z0-9]+$/i.test(health.hub_proxy) ? health.hub_proxy : ''
  return {
    name: modelScope ? 'ModelScope' : (health.native ? health.mirror : proxy) ? 'Hub 镜像' : 'Hugging Face',
    base: modelScope ? '/api/hub/modelscope' : proxy,
    modelScope,
    links: health.modelscope_pages,
  }
}
async function lookup<T>(
  source: HubSource,
  path: string,
  signal?: AbortSignal
): Promise<{ data: T; next: URLSearchParams | undefined }> {
  // Public catalog metadata only. For the built-in Hub and configured mirrors,
  // the native gateway owns authentication and the upstream selection.
  const url = source.base ? blobURL(source.base + path) : 'https://huggingface.co' + path
  const response = await fetch(url, {
    signal,
    credentials: 'omit',
    cache: 'no-store',
    referrerPolicy: 'no-referrer',
    redirect: 'error',
  })
  if (!response.ok) throw new Error(source.name + ' 返回 HTTP ' + response.status)
  const data = await response.json()
  if (data?._deferred_error) throw new Error(data._deferred_error.detail || source.name + ' 请求失败')
  const link = response.headers.get('link')?.match(/<([^>]+)>\s*;\s*rel="?next"?/i)
  // Never follow a Link URL. Only reuse the pagination fields with our
  // already validated host, path and filters.
  let next: URLSearchParams | undefined
  if (link)
    try {
      next = new URL(link[1], url).searchParams
    } catch {}
  return { data, next }
}
export interface SearchOptions {
  search: string
  author: string
  filter: string
  task: string
  sort: string
  page: number
  cursor?: string
}
export async function searchHub(source: HubSource, kind: Kind, opts: SearchOptions, signal: AbortSignal) {
  // Old relays may omit Link. In that case prefetched Hub pages expand
  // the same result window, while ModelScope supports page numbers.
  const limit = source.modelScope ? 50 : opts.cursor ? 30 : Math.min(1000, 30 * opts.page)
  const params = query({
    search: opts.search.trim(),
    author: opts.author.trim(),
    limit,
    full: true,
    filter: opts.filter,
    pipeline_tag: opts.task,
    sort: opts.sort,
    direction: -1,
    p: source.modelScope ? opts.page : undefined,
    cursor: opts.cursor,
  })
  const { data, next } = await lookup<HubRecord[]>(source, '/api/' + kind + '?' + params, signal)
  if (!Array.isArray(data)) throw new Error('模型源未返回有效的仓库列表。')
  const cursor = next?.get('cursor') || ''
  const nextPage = Number(next?.get('p'))
  return {
    records: data.filter((r) => !!r?.id),
    more: source.modelScope
      ? (Number.isSafeInteger(nextPage) && nextPage > opts.page) || (!next && data.length > 0)
      : cursor
        ? cursor !== opts.cursor
        : !opts.cursor && data.length >= limit && limit < 1000,
    page: source.modelScope && nextPage ? nextPage : opts.page + 1,
    cursor,
  }
}
export async function hubDetail(kind: Kind, id: string) {
  const repo = repoId(id)
  if (!repo) throw new Error('请输入有效的仓库 ID。')
  const source = await hubSource()
  const request = new AbortController()
  const timer = window.setTimeout(() => request.abort(), 25000)
  try {
    return (await lookup<HubRecord>(source, '/api/' + kind + '/' + repo + '?blobs=true', request.signal)).data
  } finally {
    clearTimeout(timer)
  }
}
export async function viewRepo(kind: Kind, id: string) {
  if (!repoId(id)) throw new Error('无法打开此仓库地址。')
  const source = await hubSource()
  if (source.modelScope) {
    const [org, name] = id.split('/')
    const mapped =
      source.links?.aliases[kind === 'models' ? 'model' : 'dataset']?.[id] ||
      (source.links?.orgs[org] || org) + '/' + name
    return external('https://www.modelscope.cn/' + kind + '/' + (repoId(mapped) || repoId(id)))
  }
  return external('https://huggingface.co/' + (kind === 'datasets' ? 'datasets/' : '') + repoId(id))
}
