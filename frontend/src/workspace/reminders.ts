import type { ManagedJob } from '../models/managed'
import { watch, shallowRef } from 'vue'
import { api, canManageHost, engine, notify } from '../api'
import { label } from '../language'
import { remote, user } from '../web'

export const reminderEndpoint = '/api/settings/engine-reminders'
export type EngineUpdate = {
  installed_tag: string
  latest_tag: string
  source: string
  size?: number
  from?: string
  backend?: string
  notes?: string
  url?: string
}
export const availableUpdates = shallowRef<Record<string, string>>({})
export type EngineReminders = {
  llama: string
  audio: string
  llama_checked?: number
  audio_checked?: number
  llama_updates?: Record<string, string>
  audio_updates?: Record<string, string>
  llama_details?: Record<string, EngineUpdate>
  audio_details?: Record<string, EngineUpdate>
  skipped?: Record<string, string>
  hidden?: Record<string, string>
  job?: ManagedJob
  pending?: Record<string, string>
  check_error?: boolean
}
export function setVisibleUpdates(value: EngineReminders) {
  const all = { ...value.llama_updates, ...value.audio_updates }
  availableUpdates.value = Object.fromEntries(
    Object.entries(all).filter(([name, tag]) => tag !== value.skipped?.[name] && tag !== value.hidden?.[name])
  )
}
export function showEngineUpdates(value: EngineReminders) {
  setVisibleUpdates(value)
  const list = Object.entries(value.pending || {}).map(([name, version]) => name + ' ' + version)
  if (list.length) notify(label('推理引擎有更新') + ' · ' + list.join(' · '), 'info')
  return list.length
}
export function useEngineReminders() {
  watch(
    [() => (canManageHost() && !remote.value ? engine.value?.base || 'local' : ''), () => user.value?.id],
    ([base], _, cleanup) => {
      availableUpdates.value = {}
      if (!base) return
      let active = true
      async function check() {
        try {
          const data = await api<EngineReminders>(reminderEndpoint, { action: 'due' }, 'POST')
          if (active) showEngineUpdates(data)
        } catch {}
      }
      void check()
      const timer = window.setInterval(check, 60 * 60 * 1000)
      cleanup(() => {
        active = false
        window.clearInterval(timer)
      })
    },
    { immediate: true }
  )
}
