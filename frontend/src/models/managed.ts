import { api, confirmAction } from '../api'
import { size } from './catalog'
export interface EngineGeneration {
  dir: string
  version: string
  created: number
  profile: string
}
export type EngineTask = 'install' | 'repair' | 'rollback' | 'update' | 'remove' | 'setup'
export type RuntimeStatus = {
  id: string
  name: string
  version: string
  profile: string
  ready: boolean
  python?: string
  wsl?: boolean
  size?: number
  reason?: string
  current?: EngineGeneration
  previous?: EngineGeneration
  problem?: string
  custom?: boolean
  system: string
}
export type ManagedJob = {
  engine: string
  id: string
  state: string
  phase: string
  action: EngineTask
  done: number
  total: number
  log?: string[]
  error?: string
  started: number
}
export type EngineInventory = {
  items: RuntimeStatus[]
  local: boolean
  uv: boolean
  wsl: boolean
  in_use: string[]
  device: string
  cards?: { name: string; index: number; total_gb?: number; free_gb?: number }[]
  job: ManagedJob
}
export const managedPath = '/api/settings/engines'
export const engineNames: Record<string, string> = {
  whispercpp: 'whisper.cpp',
  audiocpp: 'audio.cpp',
  vllm: 'vLLM',
  sglang: 'SGLang',
  exllamav3: 'ExLlamaV3',
  strata: 'Strata',
  flm: 'FastFlowLM',
  lemonade: 'Lemonade',
  wsl: 'WSL2',
}
export const systemEngines = ['vllm', 'sglang', 'exllamav3', 'strata']
export const managedNames = [...systemEngines, 'flm', 'lemonade']
export const operationNames = {
  setup: '设置',
  install: '安装',
  repair: '修复',
  rollback: '恢复上一版',
  update: '更新',
  remove: '移除',
}
export function inventory(signal?: AbortSignal) {
  return api<EngineInventory>(managedPath, undefined, 'GET', undefined, signal)
}
export async function manageInstall(item: RuntimeStatus, action: EngineTask, load = false) {
  const verb = operationNames[action]
  let text =
    verb +
    ' ' +
    item.name +
    ' ' +
    item.version +
    '？' +
    (item.size ? ' 需下载 ' + size(item.size) + ' 的运行时。' : ' 可能下载数 GB 依赖。')
  if (item.id === 'audiocpp') text += ' 同时下载独立的 eSpeak NG 发音组件和语言数据（GPL-3.0 或更新版）。'
  if (item.id === 'whispercpp') text += ' 将用 CMake 和本机 C++ 工具链在工作区编译命令行程序。'
  if (item.id === 'strata') text += ' 首次启动模型还可能下载设备对应的引擎和配套文件。'
  if (action === 'remove') text = '移除 ' + item.name + ' 的当前版和回退版本？已下载的模型会保留。'
  if (action === 'rollback') text = '将 ' + item.name + ' 恢复到版本 ' + item.previous?.version + '？'
  if (action === 'setup')
    text =
      '使用系统 WSL 安装专用 Ubuntu 24.04 发行版和 bqtrain 账户？Windows 可能提示管理员授权和重启。已存在的其他发行版保持不变。'
  if (load) text += ' 安装完成后将继续加载所选本机模型。'
  if (!(await confirmAction(text))) return
  return api<ManagedJob>(managedPath, {
    action,
    engine: action === 'setup' ? 'wsl' : item.id,
    confirmed: true,
    current: item.current?.dir,
    version: item.version,
  })
}
export async function ensureRuntime(
  id: string,
  signal: AbortSignal | undefined,
  progress: (job: ManagedJob) => void
) {
  const data = await inventory(signal)
  const item = data.items.find((i) => i.id === id)
  if (!item) throw new Error('未找到推理引擎')
  if (item.ready) return true
  if (!data.local || item.reason || item.custom || (item.wsl && !data.wsl))
    throw new Error(item.reason || item.problem || '请先在本机推理引擎页面完成安装。')
  if (data.job.state === 'running') throw new Error('当前已有安装任务，请等待结束后重试。')
  const submitted = await manageInstall(item, item.current ? 'repair' : 'install', true)
  if (!submitted) return false
  progress(submitted)
  while (!signal?.aborted) {
    await new Promise((resolve) => window.setTimeout(resolve, 1100))
    const { job } = await inventory(signal)
    if (job.id !== submitted.id) throw new Error('安装任务已变更，请检查引擎状态并重试。')
    progress(job)
    if (job.state === 'completed') return true
    if (job.state !== 'running') throw new Error(job.error || '安装已取消')
  }
  return false
}
export interface NPUModel {
  id: string
  tag: string
  name: string
  repo: string
  engine: string
  family: string
  labels: string[]
  size: number
  context: number
  prefill: number
  downloaded: boolean
}
