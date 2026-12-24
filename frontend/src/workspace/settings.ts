import { reactive } from 'vue'
import { api, notify } from '../api'
import { errorText, useLoad, useAction } from './common'
export const settingsBase = '/api/settings/'
/** Settings are scoped individually: a member may have a mix of account and
 * read-only owner settings on the same screen. */
export function useSettings(keys: string[] | (() => string[])) {
  const state = reactive<Record<string, any>>({})
  const errors = reactive<Record<string, string>>({})
  const action = useAction()
  async function fetchSetting(key: string) {
    try {
      const data = await api(settingsBase + key)
      if (key === 'hugging-face-token') delete data.token
      state[key] = data
      delete errors[key]
    } catch (e) {
      errors[key] = errorText(e)
    }
  }
  const load = useLoad(async () => {
    await Promise.all((typeof keys === 'function' ? keys() : keys).map(fetchSetting))
  })
  function commit(key: string, body: unknown, method = 'PUT', after?: () => void) {
    return action.perform(async () => {
      const result = await api(settingsBase + key, body, method)
      if (result && typeof result === 'object' && key !== 'hugging-face-token') state[key] = result
      else await fetchSetting(key)
      after?.()
      notify('设置已保存')
    })
  }
  return { ...load, ...action, state, errors, commit, fetchSetting }
}
