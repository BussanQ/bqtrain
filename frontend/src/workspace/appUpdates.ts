import { shallowRef, watch } from 'vue'
import { api, canManageHost, engine, notify } from '../api'
import { remote, user } from '../web'
import { label } from '../words'

export const releasePath = '/api/access/application'
export type AppUpdate = {
  managed_by_desktop?: boolean
  desktop: boolean
  version: string
  preferences: { interval: 'off' | 'daily' | 'weekly'; checked: number; ignored: string; later: number }
  release?: { tag: string; newer: boolean; url: string; published?: string; notes?: string }
  package?: { name: string; tag: string; size: number; sha256: string }
  ready?: { directory: string; tag: string; executable: string }
  phase: string
  checking: boolean
  running: boolean
  switchable: boolean
  error?: string
  total: number
  done: number
}
export const availableVersion = shallowRef('')
export function appNotice(data: AppUpdate, announce = false) {
  const release = data.release,
    prefs = data.preferences
  const next =
    !data.managed_by_desktop && release?.newer && prefs.ignored !== release.tag && prefs.later <= Date.now()
      ? release.tag
      : ''
  if (announce && next && next !== availableVersion.value) notify(label('BQTrain 有新版本') + ' · ' + next, 'info')
  availableVersion.value = next
}
export function useAppUpdates() {
  watch(
    [() => (canManageHost() && !remote.value ? engine.value?.base || 'local' : ''), () => user.value?.id],
    ([base], _, cleanup) => {
      availableVersion.value = ''
      if (!base) return
      const guard = new AbortController()
      async function check() {
        try {
          const current = await api<AppUpdate>(releasePath, undefined, 'GET', {}, guard.signal)
          if (guard.signal.aborted || current.managed_by_desktop) return
          const data =
            current.preferences.interval !== 'off' && !current.running && !current.checking
              ? await api<AppUpdate>(releasePath, { action: 'due' }, 'POST', {}, guard.signal)
              : current
          if (!guard.signal.aborted) appNotice(data, true)
        } catch {
          /* The manual check shows network and release diagnostics. */
        }
      }
      void check()
      const timer = window.setInterval(check, 60 * 60 * 1000)
      cleanup(() => {
        guard.abort()
        window.clearInterval(timer)
      })
    },
    { immediate: true }
  )
}
