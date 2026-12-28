import { api, ApiError, blobURL, external } from '../api'
import { modelSearch, rankModels } from './modelSearch'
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
  native?: boolean
  links?: Health['modelscope_pages']
}
// Errors can come from the local gateway, or an arbitrary
// mirror. Only known public diagnostics may be displayed verbatim.
const publicReasons = new Set([
  '运行环境不可用',
  '正在退出',
  '无法连接模型源，请检查网络和镜像地址',
  '无法连接 ModelScope，请检查网络连接',
  '请求 ModelScope 超时，请稍后重试',
  'ModelScope 未找到该仓库或无访问权限',
  'ModelScope 返回的目录数据无效',
  'ModelScope 目录数据超出大小限制',
  'ModelScope 未能完成目录请求',
  '无效的 ModelScope 查询条件',
  '无效的 ModelScope 目录请求',
  '无效的 ModelScope 仓库 ID',
])
function serviceName() {
  return '本地服务'
}
function failure(name: string, status: number, body: unknown) {
  const value = body as { detail?: unknown; error?: unknown; message?: unknown } | null
  const detail = value?.detail ?? value?.error ?? value?.message ?? value
  const reason = typeof detail === 'string' ? detail.trim() : ''
  if (publicReasons.has(reason)) return new Error(reason + '（HTTP ' + status + '）')
  const upstream = reason.match(/^ModelScope (?:返回 HTTP |answered |refs answered )([1-5]\d\d)$/)
  if (upstream) return new Error('ModelScope 返回 HTTP ' + upstream[1])
  if (/^ModelScope request failed: (Connect|Read|Write|Pool)Timeout$/.test(reason))
    return new Error('请求 ModelScope 超时，请稍后重试')
  if (/^ModelScope request failed: (Connect|Read|Write|Network)Error$/.test(reason))
    return new Error('无法连接 ModelScope，请检查网络连接')
  if (reason === 'Sign in again to browse ModelScope.') return new Error('请重新登录后浏览 ModelScope。')
  if (status === 401 || status === 403)
    return new Error(name + ' 拒绝访问，请检查登录状态或仓库权限（HTTP ' + status + '）')
  return new Error(name + ' 返回 HTTP ' + status)
}
export function catalogError(e: unknown): Error {
  if (e instanceof ApiError) return failure(serviceName(), e.status, e.detail)
  if (e instanceof DOMException && e.name === 'AbortError') return e
  return new Error('无法访问' + serviceName() + '，请检查运行环境和连接。')
}
export async function hubSource(signal?: AbortSignal): Promise<HubSource> {
  const health = await api<Health>('/api/health', undefined, 'GET', undefined, signal).catch((e) => {
    throw catalogError(e)
  })
  if (!health || typeof health !== 'object') throw new Error(serviceName() + '未返回有效的模型源信息。')
  const modelScope = health.hub_source === 'modelscope'
  const proxy =
    health.hub_proxy && /^\/api\/hub\/proxy\/[a-z0-9]+$/i.test(health.hub_proxy) ? health.hub_proxy : ''
  return {
    name: modelScope ? 'ModelScope' : (health.native ? health.mirror : proxy) ? 'Hub 镜像' : 'Hugging Face',
    base: modelScope ? '/api/hub/modelscope' : proxy,
    modelScope,
    native: health.native,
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
    credentials: source.base ? 'same-origin' : 'omit',
    cache: 'no-store',
    referrerPolicy: 'no-referrer',
    redirect: 'error',
  }).catch((e) => {
    if (signal?.aborted) throw e
    if (source.base) throw catalogError(e)
    throw new Error('无法连接' + source.name + '，请检查网络连接。')
  })
  if (!response.ok) {
    let body: unknown
    if (source.base && !response.headers.get('content-type')?.includes('text/html')) {
      const raw = await response.text().catch(() => '')
      try {
        body = JSON.parse(raw)
      } catch {
        body = raw
      }
    }
    const name = source.modelScope && source.native && response.status === 503 ? serviceName() : source.name
    throw failure(name, response.status, body)
  }
  const data = await response.json().catch(() => {
    throw new Error(source.name + ' 未返回有效的目录数据。')
  })
  if (data?._deferred_error) {
    const code = Number(data._deferred_error.status_code)
    throw failure(
      source.name,
      Number.isInteger(code) && code >= 400 && code <= 599 ? code : 500,
      data._deferred_error
    )
  }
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
  const search = opts.search.trim()
  const author = opts.author.trim()
  const relevant = kind === 'models' && search && opts.sort === 'relevance'
  const params = query({
    ...(relevant ? modelSearch(search, author, source.modelScope) : { search, author }),
    limit,
    full: true,
    filter: opts.filter,
    pipeline_tag: opts.task,
    sort: relevant ? undefined : opts.sort,
    direction: relevant ? undefined : -1,
    p: source.modelScope ? opts.page : undefined,
    cursor: opts.cursor,
  })
  const { data, next } = await lookup<HubRecord[]>(source, '/api/' + kind + '?' + params, signal)
  if (!Array.isArray(data)) throw new Error('模型源未返回有效的仓库列表。')
  const cursor = next?.get('cursor') || ''
  const nextPage = Number(next?.get('p'))
  const records = data.filter((r) => !!r?.id)
  return {
    records: relevant ? rankModels(records, search) : records,
    more: source.modelScope
      ? (Number.isSafeInteger(nextPage) && nextPage > opts.page) || (!source.native && !next && data.length > 0)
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
  const request = new AbortController()
  const timer = window.setTimeout(() => request.abort(), 25000)
  try {
    const source = await hubSource(request.signal)
    const { data } = await lookup<HubRecord>(source, '/api/' + kind + '/' + repo + '?blobs=true', request.signal)
    if (!data || typeof data !== 'object' || Array.isArray(data))
      throw new Error(source.name + ' 未返回有效的仓库详情。')
    if (source.native) data.nativeSource = source.modelScope ? 'modelscope' : 'huggingface'
    else delete data.nativeSource
    return data
  } catch (e) {
    if (request.signal.aborted) throw new Error('仓库详情请求超时，请重试。')
    throw e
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
      ((kind === 'models' && source.links?.orgs[org]) || org) + '/' + name
    return external('https://www.modelscope.cn/' + kind + '/' + (repoId(mapped) || repoId(id)))
  }
  return external('https://huggingface.co/' + (kind === 'datasets' ? 'datasets/' : '') + repoId(id))
}
