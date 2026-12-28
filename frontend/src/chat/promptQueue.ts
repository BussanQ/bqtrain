import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { api, alertError, confirmAction, notify } from '../api'
import { threadPath } from './generation'
import type { Attachment, Message } from './protocol'

export interface QueuedPrompt {
  id: string
  text: string
  target: string
  attachments: Attachment[] | null
}
type Queue = { version: number; paused: boolean; items: QueuedPrompt[] }
type Change = { queue: Queue; message?: Message; added?: string }
const empty = (): Queue => ({ version: 0, paused: false, items: [] })

export function usePromptQueue(view: {
  thread: () => string
  available: () => boolean
  idle: () => boolean
  active: () => boolean
  target: () => string
  failed: () => boolean
  dispatch: (prompt: QueuedPrompt, immediate: boolean) => Promise<boolean | undefined>
  interrupt: () => Promise<void>
}) {
  const queue = ref<Queue>(empty())
  const writing = ref(false),
    loading = ref(false),
    armed = ref(false),
    dispatching = ref(false)
  const priority = ref('')
  const paused = computed(() => queue.value.paused || (!armed.value && queue.value.items.length > 0))
  const available = computed(() => !!view.thread() && view.available())
  const canAdd = computed(() => available.value && !writing.value && !loading.value)
  let seq = 0,
    closed = false
  const endpoint = (id: string) => threadPath(id) + '/prompt-queue'

  async function refresh() {
    const id = view.thread(),
      ticket = ++seq
    if (!id) return
    loading.value = true
    try {
      const state = await api<Queue>(endpoint(id))
      if (!closed && ticket === seq && view.thread() === id) queue.value = state
    } catch (e) {
      if (ticket === seq && !closed) alertError(e)
    } finally {
      if (ticket === seq) loading.value = false
    }
  }
  watch(
    view.thread,
    (id) => {
      seq++
      armed.value = loading.value = false
      queue.value = empty()
      priority.value = ''
      if (id) void refresh()
    },
    { immediate: true }
  )
  async function change(action: string, opts: Record<string, unknown> = {}) {
    const id = view.thread()
    if (!id || writing.value || loading.value) throw new Error('请等待队列更新。')
    writing.value = true
    try {
      const data = await api<Change>(endpoint(id), { action, version: queue.value.version, ...opts })
      if (!closed && id === view.thread()) queue.value = data.queue
      return data
    } catch (e) {
      armed.value = false
      priority.value = ''
      if (view.thread() === id) await refresh()
      throw e
    } finally {
      writing.value = false
    }
  }
  async function update(action: string, opts: Record<string, unknown> = {}) {
    try {
      if (action === 'clear' && !(await confirmAction('将移除所有尚未发出的消息和附件。', '清空待发队列？')))
        return
      if (action === 'pause' || action === 'clear') {
        armed.value = false
        priority.value = ''
      }
      const data = await change(action, opts)
      if (action === 'resume') armed.value = true
      if (priority.value && !data.queue.items.some((v) => v.id === priority.value)) priority.value = ''
      return true
    } catch (e) {
      alertError(e)
      return false
    }
  }
  async function add(text: string, attachments: Attachment[], steer: boolean) {
    if (!canAdd.value) return false
    try {
      const keepPaused = paused.value
      const res = await change('add', { text, attachments, target: view.target(), first: steer })
      if (!keepPaused) armed.value = true
      if (steer && res.added) await sendNow(res.added)
      return true
    } catch (e) {
      alertError(e)
      return false
    }
  }
  async function sendNow(id: string) {
    if (!queue.value.items.some((v) => v.id === id) || !available.value) return
    priority.value = id
    if (view.active()) await view.interrupt()
  }
  async function pause() {
    armed.value = false
    priority.value = ''
    if (queue.value.items.length && !queue.value.paused && !writing.value) await update('pause')
  }
  async function consume(item: QueuedPrompt, parentId: string | undefined, immediate: boolean) {
    if (!view.thread() || item.target !== view.target()) throw new Error('发送目标已变更，待发消息已保留。')
    const res = await change('send', { id: item.id, target: view.target(), parentId, immediate })
    if (!res.message) throw new Error('无法确认待发消息状态。')
    return res.message
  }
  async function drain() {
    if (closed || !view.idle() || !canAdd.value || dispatching.value) return
    const now = priority.value
    if (!now && paused.value) return
    const item = now ? queue.value.items.find((v) => v.id === now) : queue.value.items[0]
    if (!item) return
    if (item.target !== view.target() || (!now && view.failed())) {
      await pause()
      notify('发送目标变更或上轮未完成，已暂停待发消息。', 'info')
      return
    }
    priority.value = ''
    dispatching.value = true
    try {
      if (!(await view.dispatch(item, !!now)) && !priority.value) await pause()
    } finally {
      dispatching.value = false
    }
  }
  watch(
    [available, canAdd, view.idle, priority, paused, dispatching, () => queue.value.version],
    () => {
      void drain().catch(alertError)
    },
    { flush: 'post' }
  )
  onBeforeUnmount(() => {
    closed = true
    seq++
  })
  return reactive({
    queue,
    paused,
    canAdd,
    loading,
    writing,
    available,
    priority,
    refresh,
    update,
    add,
    sendNow,
    pause,
    consume,
  })
}
