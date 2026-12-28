import { shallowRef } from 'vue'
import { label, diagnostic } from './words'
import { api, request, type Desktop, type Engine } from './api'

export type User = { id: string; alias: string; name: string; owner: boolean; models: string[] }
export const user = shallowRef<User>()
export const restricted = shallowRef(false)
export const remote = shallowRef(false)
export const browserMode = !window.go?.main.App
export function accountKey(key: string) {
  return browserMode ? 'web.' + user.value?.id + '.' + key : key
}

export async function session<T>(path: string, data?: unknown): Promise<T> {
  const res = await fetch('/api/session' + path, {
    method: data === undefined ? 'GET' : 'POST',
    body: data === undefined ? undefined : JSON.stringify(data),
    headers: { 'Content-Type': 'application/json' },
    redirect: 'error',
    credentials: 'same-origin',
    cache: 'no-store',
    referrerPolicy: 'same-origin',
  })
  const value = await res.json()
  if (!res.ok) {
    if (res.status === 401 && path === '/state') expire()
    throw new Error(diagnostic(String(value.detail || '登录失败')))
  }
  return value
}
let expired = false
export function expire() {
  if (expired || !browserMode) return
  expired = true
  location.replace('/login')
}
export async function signOut() {
  await session('/logout', {})
  expire()
}
function saveBlob(name: string, data: Blob) {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(data)
  link.download = name.split(/[\\/]/).pop() || 'download'
  document.body.append(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(link.href), 60000)
  return true
}

async function serverManaged(): Promise<never> {
  throw new Error('网页服务由启动 bqtraind 的主机管理')
}
export const folderRequest = shallowRef<{ title: string; finish: (value: string) => void }>()
function selectFolder(title: string) {
  if (!user.value?.owner || restricted.value) throw new Error(label('仅完整权限的管理员可以浏览服务端目录'))
  if (folderRequest.value) return Promise.resolve('')
  return new Promise<string>((resolve) => {
    const finish = (value: string) => {
      if (folderRequest.value?.finish === finish) folderRequest.value = undefined
      resolve(value)
    }
    folderRequest.value = { title, finish }
  })
}

const web: Desktop = {
  async NavigationReady() {},
  async SetMenuBar() {},
  async NotificationCount(n) {
    document.title = n ? '(' + n + ') BQTrain' : 'BQTrain'
  },
  async State() {
    return { ...(await session<Engine>('/state')), base: location.origin }
  },
  ValidateConfig: serverManaged,
  Configure: serverManaged,
  Start: serverManaged,
  Stop: serverManaged,
  Install: serverManaged,
  async Logs() {
    return (await api('/api/access/logs')).lines
  },
  async PickWorkspaceFolder() {
    const path = await selectFolder(label('关联服务端文件夹'))
    if (!path || !window.confirm(label('确认授权 BQTrain 访问此服务端目录中的文件？') + '\n' + path)) return ''
    return (await api('/api/access/folder', { path })).lease
  },
  async Pick(kind, title) {
    if (kind === 'directory' && user.value?.owner && !restricted.value)
      return selectFolder(title || label('选择服务端目录'))
    if (kind === 'dataset') {
      const file = await new Promise<File | undefined>((resolve) => {
        const picker = document.createElement('input')
        picker.type = 'file'
        picker.accept = '.json,.jsonl,.csv,.tsv,.txt,.parquet,.arrow'
        picker.onchange = () => resolve(picker.files?.[0])
        picker.oncancel = () => resolve(undefined)
        picker.click()
      })
      if (!file) return ''
      const data = new FormData()
      data.set('file', file)
      return (await api('/api/datasets/upload', data)).stored_path
    }
    return window.prompt((title || label('选择路径')) + label('，请输入服务端完整路径'))?.trim() || ''
  },
  async External(url) {
    const checked = new URL(url)
    if (!['https:', 'http:'].includes(checked.protocol) || checked.username || checked.password)
      throw new Error('链接无效')
    window.open(checked.href, '_blank', 'noopener,noreferrer')
  },
  async OpenHome() {
    const state = await web.State()
    window.alert(label('服务端工作目录') + '\n' + state.home)
  },
  async SavePNG(name, value) {
    return saveBlob(name, new Blob([Uint8Array.from(atob(value), (v) => v.charCodeAt(0))], { type: 'image/png' }))
  },
  async SaveText(name, value) {
    return saveBlob(name, new Blob([value], { type: 'text/plain;charset=utf-8' }))
  },
  async Download(path, name, body) {
    // Large, read-only downloads can go straight to the browser download manager.
    if (!body && /^\/(api|v1)\//.test(path)) {
      const link = document.createElement('a')
      link.href = path
      link.download = name
      document.body.append(link)
      link.click()
      link.remove()
      return true
    }
    return saveBlob(name, await (await request(path, body ? JSON.parse(body) : undefined)).blob())
  },
  async EncryptCredential(value) {
    return (await api('/api/credentials/seal', { value })).sealed
  },
  async Confirm(message, title) {
    return window.confirm(title + '\n\n' + message)
  },
}
export default web
