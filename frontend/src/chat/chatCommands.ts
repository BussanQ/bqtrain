import { label } from '../words'
import { api, copy, confirmAction, canManageHost, notify } from '../api'
import { restricted } from '../web'
import { useCommands } from '../shortcuts'
import { textOf, type Thread } from './protocol'
import type { Chat } from './useChat'
import type { Surface, useSurfaces } from './ChatSurfaces'
import { voiceOptions, refreshVoice } from './voiceOptions'
import { personOptions, refreshOptions } from './personOptions'

export const chatKey = (thread: Thread) => thread.pairId || thread.id
export async function batchChat(chat: Chat, action: string, threads: Thread[], title = '', batch = false) {
  if (!chat.idle || (!threads.length && action !== 'read_all')) return
  const files = action === 'delete' && canManageHost() && chat.options.alwaysDeleteFiles
  if (
    action === 'delete' &&
    (chat.options.confirmBeforeDeleting || batch || threads.length > 1 || chat.panel === 'selectChats')
  ) {
    const text = files
      ? label('将永久删除所选对话、关联的对话资料和各自的沙盒文件。项目工作区中的文件会保留。')
      : label('将删除所选对话和关联的对话资料，保留工具已写入的文件。')
    if (!(await confirmAction(text, label('确认删除？') + ' (' + threads.length + ')'))) return false
  }
  const result = await api<{ ids?: string[]; pinned?: string[]; cleanup_failed?: number }>(
    '/api/chat/threads',
    {
      ids: threads.map((t) => t.id),
      action,
      confirmed: action === 'delete',
      delete_sandbox: files,
      confirm_sandbox: files,
      title,
    },
    'PATCH'
  )
  if (result.cleanup_failed) notify('对话已删除，部分沙盒文件未能清理。', 'error')
  else if (action === 'delete') notify('对话已删除')
  if (result.pinned) chat.pinned = result.pinned
  if (action === 'delete' && chat.primary.thread && result.ids?.includes(chat.primary.thread.id))
    chat.fresh('', false)
  await chat.refreshHistory()
  for (const lane of chat.lanes) {
    const t = chat.threads.find((t) => t.id === lane.thread?.id)
    if (t) lane.thread = t
  }
  return true
}
export function bulkCommand(chat: Chat, id: string, threads: Thread[]) {
  if (!threads.length && id !== 'clearAllUnreads') return ''
  switch (id) {
    case 'togglePinChat':
      return threads.every((t) => chat.pinned.includes(chatKey(t))) ? 'unpin' : 'pin'
    case 'markChatUnread':
      return 'unread'
    case 'archiveChat':
      return threads.every((t) => t.archived) ? 'restore' : 'archive'
    case 'clearAllUnreads':
      return 'read_all'
    case 'deleteSelectedChats':
      return 'delete'
    default:
      return ''
  }
}
const tabs: Record<string, Surface> = {
  openSidePanelPlan: 'plan',
  openSidePanelActivity: 'activity',
  openSidePanelFiles: 'files',
  openSidePanelChanges: 'edits',
  openSidePanelSideChat: 'side',
  openSidePanelResearch: 'research',
  openSidePanelSettings: 'settings',
}
function move(chat: Chat, id: string) {
  if (!chat.idle) return
  const visible = chat.threads.filter(
    (t) => !t.archived && t.modelType !== 'model2' && (!t.sleepUntil || t.sleepUntil <= Date.now())
  )
  if (!visible.length) return
  const current = visible.findIndex((t) => t.id === chat.primary.thread?.id)
  let target: Thread | undefined
  if (id.startsWith('goToRecentChat')) target = visible[Number(id.slice(-1)) - 1]
  else if (id === 'nextChatNeedingAttention') {
    const keys = new Set(chat.threads.filter((t) => t.unread || t.pending).map(chatKey))
    target = [...visible.slice(current + 1), ...visible.slice(0, Math.max(0, current))].find((t) =>
      keys.has(chatKey(t))
    )
  } else {
    const delta = id === 'nextChat' ? 1 : -1
    target = visible[((current < 0 && delta < 0 ? 0 : current) + delta + visible.length) % visible.length]
  }
  if (target) void chat.openThread(target.id)
  else notify('没有可切换的对话。', 'info')
}
function adjust(chat: Chat, id: string) {
  const values = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']
  const index = chat.settings.reasoningEnabled
    ? Math.max(0, values.indexOf(chat.settings.reasoningEffort || 'medium'))
    : 0
  const next =
    id === 'cycleReasoningEffort'
      ? (index + 1) % values.length
      : Math.min(values.length - 1, Math.max(0, index + (id === 'increaseReasoningEffort' ? 1 : -1)))
  chat.settings.reasoningEnabled = next !== 0
  chat.settings.reasoningEffort = values[next]
  notify('推理强度 · ' + (next ? values[next] : '关闭'))
}
function approval(id: string, e: KeyboardEvent) {
  if (!e.isTrusted || document.hidden || !document.hasFocus()) return false
  const buttons = Array.from(
    document.querySelectorAll<HTMLButtonElement>(
      '.chat article details[open] .approval button.' +
        (id === 'approveToolRequest' ? 'primary' : 'secondary') +
        ':not(:disabled)'
    )
  ).filter((button) => {
    const r = button.getBoundingClientRect()
    return (
      r.width > 0 &&
      r.height > 0 &&
      document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)?.closest('button') === button
    )
  })
  if (buttons.length !== 1) {
    notify('请展开工具详情，并让一个待确认请求出现在视野内。', 'info')
    return true
  }
  buttons[0].click()
  return true
}

export function useChatCommands(chat: Chat, panel: ReturnType<typeof useSurfaces>, preview: () => void) {
  useCommands((id, e) => {
    if (chat.panel || !chat.online) return false
    const thread = chat.primary.thread
    const last = chat.turns[0]?.at(-1)
    if (id in tabs) {
      panel.open(tabs[id])
      return true
    }
    if (id.startsWith('goToRecentChat') || ['nextChat', 'previousChat', 'nextChatNeedingAttention'].includes(id)) {
      if (id === 'nextChatNeedingAttention')
        void chat
          .refreshHistory()
          .then(() => move(chat, id))
          .catch(chat.report)
      else move(chat, id)
      return true
    }
    switch (id) {
      case 'openSidePanel':
        panel.open()
        break
      case 'toggleSidePanel':
        panel.toggle()
        break
      case 'toggleEditorPreview':
        preview()
        break
      case 'newChat':
        void chat.newChat()
        break
      case 'newStandaloneChat':
        chat.fresh('', false, false)
        break
      case 'newTemporaryChat':
        chat.fresh('', false, true)
        break
      case 'searchChats':
        chat.show('history')
        break
      case 'openModelPicker':
        chat.choose()
        break
      case 'openProjectPicker':
        if (!chat.temporary) chat.show('pickProject')
        break
      case 'openMcpServers':
        if (!chat.temporary) chat.show('settings', 'tools')
        break
      case 'openChatFiles':
        if (!chat.temporary) chat.collection()
        break
      case 'findInPage':
        if (!chat.hasChat) return false
        chat.show('search')
        break
      case 'stopGeneration':
        if (!chat.active) return false
        void chat.stop().catch(chat.report)
        break
      case 'previousRecentlyViewedChat':
        void chat.travelChat(-1)
        break
      case 'nextRecentlyViewedChat':
        void chat.travelChat(1)
        break
      case 'approveToolRequest':
      case 'declineToolRequest':
        return approval(id, e)
      case 'toggleAutoReadAloud':
        if (restricted.value) return false
        if (chat.cast)
          void refreshOptions({ autoNarrate: !personOptions.autoNarrate })
            .then(() => notify(personOptions.autoNarrate ? '自动朗读已开启' : '自动朗读已关闭'))
            .catch(chat.report)
        else
          void refreshVoice({ ...voiceOptions, automatic: !voiceOptions.automatic })
            .then(() => notify(voiceOptions.automatic ? '自动朗读已开启' : '自动朗读已关闭'))
            .catch(chat.report)
        break
      case 'cycleReasoningEffort':
      case 'increaseReasoningEffort':
      case 'decreaseReasoningEffort':
        adjust(chat, id)
        break
      case 'renameChat':
        if (thread && !chat.temporary) chat.show('rename')
        break
      case 'forkChat':
        if (last && !chat.temporary) void chat.fork(last)
        break
      case 'copySessionId':
        if (thread) void copy(thread.projectId || thread.id)
        break
      case 'copyChatAsMarkdown':
        if (last)
          void copy(
            '# ' +
              (thread?.title || '对话') +
              '\n\n' +
              chat.turns
                .map((messages) =>
                  messages
                    .map((m) => '## ' + (m.role === 'assistant' ? '助手' : '用户') + '\n\n' + textOf(m))
                    .join('\n\n')
                )
                .join('\n\n---\n\n')
          )
        break
      case 'selectAllChats':
        if (chat.idle) chat.show('selectChats')
        break
      case 'deleteSelectedChats':
        return false
      default: {
        const rows = thread && !chat.temporary ? [thread] : []
        const action = bulkCommand(chat, id, rows)
        if (!action) return false
        void batchChat(chat, action, rows).catch(chat.report)
      }
    }
    return true
  })
}
