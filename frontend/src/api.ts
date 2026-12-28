import { reactive, ref, shallowRef } from 'vue'
import web, { browserMode, expire, user, restricted } from './web'
import { EventDecoder } from './events'
import { label as uiText, diagnostic } from './words'

export interface Config {
  trainingBackend?: string
  python: string
  tools: boolean
  shareHub: boolean
  cacheDir?: string
  llamaDir?: string
}
export interface TrainingInstallPlan {
  existing: boolean
  managed: boolean
  broken: boolean
  backend: string
  detected: string
  repair: string
  free_bytes?: number
}
export interface Engine {
  trainingInstall?: TrainingInstallPlan
  ownerLocked?: boolean
  modelCount?: number
  modelLoading?: boolean
  phase: 'stopped' | 'starting' | 'running' | 'stopping' | 'error' | 'installing'
  error: string
  base: string
  python: string
  home: string
  pid: number
  platform: string
  videoHelp?: string
  longPaths?: 'enabled' | 'disabled' | 'unsupported' | 'unknown'
  started: number
  canManageTraining?: boolean
  trainingFlavors?: { id: string; name: string }[]
  canInstall: boolean
  canInstallLlama: boolean
  llamaDir: string
  llamaSource: '' | 'shared' | 'private' | 'selected' | 'system'
  config: Config
  candidates: string[]
}
export type DesktopOptions = {
  login: boolean
  menuBar: boolean
  hideDock: boolean
  closeToTray: boolean
  port: number
  rendering: 'auto' | 'off' | 'on'
}
export type DesktopStatus = {
  saved: DesktopOptions
  active: DesktopOptions
  boundPort: number
  fixedPort: boolean
  fixedRendering: boolean
  restart: boolean
  warning: string
  trayAvailable: boolean
}
export type DesktopWorkspace = {
  active: string
  next: string
  default: string
  managed: boolean
  warning: string
  loginItem: boolean
}
export interface Desktop {
  EnableWindowsLongPaths?(): Promise<void>
  WorkspaceLocation?(): Promise<DesktopWorkspace>
  ChooseWorkspaceLocation?(reset: boolean): Promise<DesktopWorkspace>
  DesktopSettings?(): Promise<DesktopStatus>
  SaveDesktopSettings?(value: DesktopOptions): Promise<DesktopStatus>
  NavigationReady(): Promise<void>
  SetMenuBar(visible: boolean): Promise<void>
  NotificationCount(count: number): Promise<void>
  RequestNotices?(): Promise<boolean>
  NotifyActivity?(kind: string, lang: string): Promise<void>
  SetLanguage?(id: 'zh-CN' | 'en'): Promise<void>
  State(): Promise<Engine>
  ValidateConfig(config: Config): Promise<void>
  Configure(config: Config): Promise<void>
  Start(): Promise<void>
  Install(component: 'training' | 'repair' | 'llama', config: Config): Promise<void>
  Stop(): Promise<void>
  Logs(): Promise<string[]>
  PickWorkspaceFolder(): Promise<string>
  Pick(kind: string, title: string): Promise<string>
  External(url: string): Promise<void>
  OpenHome(): Promise<void>
  OpenLogFolder?(): Promise<void>
  OpenApplicationUpdate?(tag: string): Promise<void>
  StartApplicationUpdate?(tag: string): Promise<void>
  SavePNG(filename: string, value: string): Promise<boolean>
  CopyPNG?(value: string): Promise<void>
  WorkspaceFile?(
    action: 'open' | 'path' | 'reveal',
    thread: string,
    project: string,
    path: string
  ): Promise<string>
  SaveText(filename: string, value: string): Promise<boolean>
  Download(path: string, filename: string, body: string): Promise<boolean>
  EncryptCredential(value: string): Promise<string>
  Confirm(message: string, title: string): Promise<boolean>
}
declare global {
  interface Window {
    go?: { main: { App: Desktop } }
    runtime?: {
      EventsOn: (name: string, callback: (...args: any[]) => void) => () => void
      ClipboardSetText: (content: string) => Promise<boolean>
      OnFileDrop?: (callback: (x: number, y: number, paths: string[]) => void, useDropTarget?: boolean) => void
      OnFileDropOff?: () => void
    }
  }
}
export function desktop(): Desktop {
  return window.go?.main.App ?? web
}
export const engine = ref<Engine>()
export async function refreshState() {
  const seq = ++stateRequest
  const value = await desktop().State()
  if (seq === stateRequest) engine.value = value
  return value
}
let stateRequest = 0
export const connected = () => engine.value?.phase === 'running'
export const nativeOwner = () => connected() && !engine.value?.ownerLocked
export const canManageHost = () => nativeOwner() && !restricted.value && (!user.value || user.value.owner)
export const route = reactive({ page: 'chat', params: {} as Record<string, string>, key: 0 })
export function navigate(page: string, params: Record<string, string> = {}) {
  Object.assign(route, { page, params, key: route.key + 1 })
}
export type Toast = { id: number; message: string; kind: 'success' | 'error' | 'info' }
export const toasts = ref<Toast[]>([])
// Native modal dialogs form a separate browser top layer.
export const toastHosts = shallowRef<HTMLElement[]>([])
export function toastHost(el: HTMLElement) {
  toastHosts.value = [...toastHosts.value, el]
  return () => {
    toastHosts.value = toastHosts.value.filter((x) => x !== el)
  }
}
let nextID = 0
export function notify(message: string, kind: Toast['kind'] = 'success') {
  if (!message) return
  if (toasts.value.some((t) => t.message === message)) return
  const id = ++nextID
  toasts.value = [...toasts.value.slice(-3), { id, message, kind }]
  setTimeout(() => dismiss(id), kind === 'error' ? 8500 : 3500)
}
export function dismiss(id: number) {
  toasts.value = toasts.value.filter((t) => t.id !== id)
}
export function alertError(e: unknown) {
  if (!(e instanceof DOMException && e.name === 'AbortError'))
    notify(diagnostic(e instanceof Error ? e.message : String(e)), 'error')
}
export async function confirmAction(message: string, title = uiText('请确认')) {
  return window.go ? desktop().Confirm(message, title) : window.confirm(message)
}
export async function pick(kind: 'file' | 'dataset' | 'directory' | 'save', title = '') {
  return desktop().Pick(kind, title)
}
export async function external(url: string) {
  if (!/^https?:\/\//i.test(url)) throw new Error('仅支持打开 HTTP 或 HTTPS 链接')
  return desktop().External(url)
}
export async function saveText(name: string, text: string) {
  if (await desktop().SaveText(name, text)) notify('文件已保存')
}
export async function download(path: string, filename: string, body?: unknown) {
  if (await desktop().Download(path, filename, body === undefined ? '' : JSON.stringify(body))) notify('下载完成')
}
export async function copy(text: string) {
  try {
    if (window.runtime?.ClipboardSetText) await window.runtime.ClipboardSetText(text)
    else await navigator.clipboard.writeText(text)
    notify('已复制到剪贴板')
  } catch (e) {
    alertError(e)
  }
}

export function blobURL(path: string) {
  const b = engine.value?.base
  if (!b) throw new Error('运行环境尚未连接')
  if (!/^\/(api|v1)\//.test(path)) throw new Error('无效的资源路径')
  return b + path
}
export class ApiError extends Error {
  status: number
  detail: any
  constructor(status: number, detail: any) {
    let msg = detail?.detail ?? detail?.error ?? detail?.message ?? detail
    if (Array.isArray(msg))
      msg = msg.map((x) => [x.loc?.slice(1).join('.'), x.msg].filter(Boolean).join(' ')).join(' ，')
    if (typeof msg === 'object') msg = msg?.message ?? msg?.error ?? JSON.stringify(msg)
    super(diagnostic(String(msg || '请求失败').slice(0, 1800)) + ' (HTTP ' + status + ')')
    this.status = status
    this.detail = detail
  }
}
export async function request(
  path: string,
  body?: unknown,
  method?: string,
  headers?: Record<string, string>,
  signal?: AbortSignal
) {
  const h = new Headers(headers)
  const init: RequestInit = {
    method: method ?? (body === undefined ? 'GET' : 'POST'),
    headers: h,
    cache: 'no-store',
    credentials: browserMode ? 'same-origin' : 'omit',
    redirect: 'error',
    referrerPolicy: browserMode ? 'same-origin' : 'no-referrer',
    signal,
  }
  if (body instanceof FormData || body instanceof Blob || body instanceof ArrayBuffer) init.body = body
  else if (body !== undefined && !['HEAD', 'GET'].includes(init.method || '')) {
    init.body = JSON.stringify(body)
    h.set('Content-Type', 'application/json')
  }
  let response: Response
  const url = blobURL(path)
  try {
    response = await fetch(url, init)
  } catch (err) {
    if (signal?.aborted) throw new DOMException('已取消', 'AbortError')
    throw new Error('无法访问服务，请检查运行环境和网络连接')
  }
  if (!response.ok) {
    const raw = await response.text()
    let error: any = raw
    try {
      error = JSON.parse(raw)
    } catch {}
    if (browserMode && response.status === 401 && error?.detail === '登录已失效，请重新登录') expire()
    throw new ApiError(response.status, error)
  }
  return response
}
export async function api<T = any>(
  path: string,
  body?: unknown,
  method?: string,
  headers?: Record<string, string>,
  signal?: AbortSignal
): Promise<T> {
  const response = await request(path, body, method, headers, signal)
  const raw = await response.text()
  if (!raw) return null as T
  if (response.headers.get('content-type')?.includes('json')) {
    const value = JSON.parse(raw)
    if (value?._deferred_error) throw new ApiError(value._deferred_error.status_code || 500, value._deferred_error)
    return value as T
  }
  return raw as T
}
export async function upload<T = any>(path: string, data: FormData): Promise<T> {
  return api<T>(path, data)
}
export async function blob(path: string, body?: unknown): Promise<Blob> {
  return (await request(path, body)).blob()
}
export async function stream(
  path: string,
  body: unknown,
  onEvent: (data: string, event: string) => void,
  signal?: AbortSignal,
  method?: string
) {
  const headers: Record<string, string> = { Accept: 'text/event-stream' }
  if (path.startsWith('/api/inference/')) headers['X-BQTrain-Events'] = '1'
  const response = await request(path, body, method, headers, signal)
  if (response.headers.get('content-type')?.includes('application/json')) {
    onEvent(await response.text(), 'message')
    return
  }
  const reader = response.body?.getReader()
  if (!reader) throw new Error('服务未返回数据流')
  const utf8 = new TextDecoder()
  const events = new EventDecoder(onEvent)
  try {
    while (true) {
      const { done, value } = await reader.read()
      events.push(utf8.decode(value, { stream: !done }), done)
      if (done) break
    }
  } finally {
    await reader.cancel().catch(() => {})
    reader.releaseLock()
  }
}
