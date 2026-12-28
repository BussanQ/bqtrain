import { ref, shallowRef } from 'vue'
import { api } from '../api'
import { browserMode } from '../web'
import type { completionRequest } from './protocol'

export type TurnLevel = 'automatic' | 'software' | 'full'
export type TurnPermit = {
  request: ReturnType<typeof completionRequest>
  token: string
  mode: TurnLevel
}

export function useTurnAccess() {
  const next = ref<TurnLevel | ''>('')
  const review = shallowRef<{ mode: TurnLevel; model: string; tools: string[]; connections: number }>()
  let decide: ((password?: string) => void) | undefined
  let cancel: AbortController | undefined
  function answer(password?: string) {
    const resolve = decide
    decide = undefined
    review.value = undefined
    resolve?.(password)
  }
  function reset() {
    next.value = ''
    answer()
    cancel?.abort()
  }
  async function request(mode: TurnLevel, payload: TurnPermit['request']): Promise<TurnPermit | undefined> {
    if (!payload.enable_tools || !payload.model || 'provider_id' in payload || payload.background_tool_calls)
      throw new Error('请为本轮选择本机模型并至少启用一个工具。')
    const password = await new Promise<string | undefined>((resolve) => {
      decide = resolve
      review.value = {
        mode,
        model: payload.model,
        tools: payload.enabled_tools,
        connections: payload.mcp_server_ids?.length || 0,
      }
    })
    if (password === undefined || (browserMode && !password)) return
    const abort = new AbortController()
    cancel = abort
    try {
      const result = await api<{ token: string }>(
        '/api/access/tool-permit',
        { mode, confirmed: true, password: browserMode ? password : undefined, request: payload },
        'POST',
        {},
        abort.signal
      )
      if (abort.signal.aborted) return
      if (!result.token) throw new Error('本轮工具授权无效。')
      return { mode, token: result.token, request: payload }
    } catch (e) {
      if (!abort.signal.aborted) throw e
    } finally {
      if (cancel === abort) cancel = undefined
    }
  }
  return { next, review, answer, reset, request }
}
