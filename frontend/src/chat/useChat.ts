import { label as threadLabel, locale } from '../language'
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { remote } from '../web'
import { useTurnAccess, type TurnPermit } from './turnAccess'
import {
  api,
  confirmAction,
  connected,
  engine,
  nativeOwner,
  navigate,
  notify,
  route,
  desktop,
  canManageHost,
} from '../api'
import {
  audioCount,
  branch,
  completionRequest,
  defaults,
  humanError,
  keyOf,
  lastDescendant,
  localProjectTurn,
  modelKey,
  modelRequestID,
  newID,
  restoreSettings,
  restrictProjectMCP,
  textOf,
  threadSettings,
  visibleMessage,
  type Attachment,
  type ChatSettings,
  type Compaction,
  type ComputerGrant,
  type Message,
  type Model,
  type Project,
  type ProjectGrant,
  type Thread,
} from './protocol'
import { emptyLane, pathID, recover, runTurn, saveMessage, stopJob, threadPath, type Lane } from './generation'
import { readAttachment } from './attachments'
import { voiceOptions } from './voiceOptions'
import { prefs } from '../preferences'
import {
  accountPreset,
  applySample,
  chatPreferences,
  sampleKey,
  sampler,
  replyReady,
  type ModelSamples,
} from './conversation'
import { personOptions, refreshOptions } from './personOptions'
import { reviewSkills } from './skills'
import { usePromptQueue, type QueuedPrompt } from './promptQueue'
import { useModels } from './models'
import {
  loadScene,
  nextSpeaker,
  activeLore,
  sceneInstructions,
  sceneInsertions,
  type Cast,
  type Person,
  type Scene,
} from './people'

export type Panel =
  | ''
  | 'history'
  | 'settings'
  | 'choose'
  | 'prompts'
  | 'assistants'
  | 'project'
  | 'export'
  | 'search'
  | 'scene'
  | 'context'
  | 'selectChats'
  | 'rename'
  | 'pickProject'
  | 'collection'
  | 'import'
export interface Knowledge {
  id: string
  name: string
  documentCount: number
  indexedCount: number
}
export interface Mcp {
  builtin_id?: string
  updated_at?: string
  editor_mode?: string
  id: string
  display_name: string
  is_enabled: boolean
}
export type Compression = Pick<ChatSettings, 'autoCompact' | 'compactPercent'>
export type CompressionScope = 'thread' | 'model' | 'inherit'
export interface Preset {
  name: string
  params: Partial<ChatSettings>
}

import { quoteMessage, quoteSize, quoteCount, type Quote } from './quotes'
import { takeChatFile } from './resourceMenu'
export function useChat() {
  const models = reactive(useModels())
  const lanes = ref<Lane[]>([emptyLane()])
  // A cached chat can outlive an engine change, unload or idle eviction.
  watch(
    () => models.local,
    (catalog) => {
      for (const lane of lanes.value) {
        const model = lane.model
        if (!model || model.provider || lane.job) continue
        const updated = catalog.find(
          (m) => (m.id === model.id || m.servedAs === model.id) && (!model.quant || m.quant === model.quant)
        )
        if (updated)
          lane.model = model.isLora
            ? { ...updated, isLora: true }
            : model.dropStamp && !updated.loaded
              ? { ...updated, dropStamp: model.dropStamp }
              : updated
      }
    }
  )
  const primary = computed(() => lanes.value[0])
  const compare = computed(() => lanes.value.length > 1)
  const turns = computed(() => lanes.value.map((l) => branch(l.messages, l.tip).filter(visibleMessage)))
  const hasChat = computed(() => turns.value.some((t) => t.length))
  const threads = ref<Thread[]>([])
  const projects = ref<Project[]>([])
  const projectId = ref('')
  const project = computed(() => projects.value.find((p) => p.id === projectId.value))
  const projectGrant = ref<ProjectGrant>()
  function clearProjectGrant() {
    const grant = projectGrant.value
    projectGrant.value = undefined
    if (grant && nativeOwner())
      void api(
        '/api/chat/projects/' + pathID(grant.projectId) + '/context',
        { token: grant.token },
        'DELETE'
      ).catch(() => {})
  }
  watch(
    [
      projectId,
      () => route.key,
      () => engine.value?.base,
      () => primary.value.model?.id,
      () => primary.value.model?.quant,
      () => primary.value.model?.provider?.id,
    ],
    clearProjectGrant
  )
  const pinned = ref<string[]>([])
  const presets = ref<Preset[]>([])
  const kb = ref<Knowledge[]>([])
  const mcp = ref<Mcp[]>([])
  const preset = ref(defaults())
  const settings = ref(defaults())
  watch(
    [() => route.key, projectId, () => primary.value.model?.id, () => primary.value.model?.provider?.id, compare],
    () => {
      settings.value.trustedFolder = undefined
    }
  )
  const options = ref(chatPreferences())
  const modelParams = ref<ModelSamples>({})
  const modelCompression = ref<Record<string, Compression>>({})
  const temporary = ref(false)
  function initialSettings(model?: Model, inherit = false) {
    if (temporary.value) return { ...defaults(), memoryDisabled: true }
    const selected =
      model && options.value.rememberParamsPerModel ? modelParams.value[sampleKey(model)] : undefined
    const value = applySample(preset.value, selected)
    const pinned = model && !inherit && modelCompression.value[sampleKey(model)]
    if (pinned) Object.assign(value, pinned)
    return value
  }
  function selectPrimary(model?: Model) {
    const old = primary.value.model
    const key = model && sampleKey(model)
    if (
      !temporary.value &&
      options.value.rememberParamsPerModel &&
      !cast.value &&
      !compare.value &&
      model &&
      (!old || sampleKey(old) !== key) &&
      (old || modelParams.value[key!])
    ) {
      Object.assign(settings.value, sampler(initialSettings(model)))
    }
    if (
      !temporary.value &&
      !cast.value &&
      !compare.value &&
      model &&
      key &&
      key !== (old && sampleKey(old)) &&
      (modelCompression.value[key] || (old && modelCompression.value[sampleKey(old)]))
    ) {
      const { autoCompact, compactPercent } = initialSettings(model)
      Object.assign(settings.value, { autoCompact, compactPercent })
    }
    primary.value.model = model
  }
  const compressionDefault = computed(() => {
    const model = primary.value.model
    const { autoCompact, compactPercent } = initialSettings(model, true)
    return { autoCompact, compactPercent, pinned: model && !!modelCompression.value[sampleKey(model)] }
  })
  async function saveContext(scope: CompressionScope, value: Compression, memoryDisabled: boolean) {
    const lane = primary.value
    const model = lane.model
    if (!model || temporary.value || compare.value || !idle.value) return false
    const key = sampleKey(model)
    const change = { autoCompact: value.autoCompact, compactPercent: value.compactPercent, memoryDisabled }
    const thread = lane.thread?.id
    const session = engine.value?.base
    contextBusy.value = true
    try {
      await api('/api/chat/context', { thread, model: key, scope, ...change }, 'PUT')
      if (destroyed || engine.value?.base !== session) return false
      if (scope === 'inherit') delete modelCompression.value[key]
      if (scope === 'model')
        modelCompression.value[key] = { autoCompact: value.autoCompact, compactPercent: value.compactPercent }
      if (primary.value !== lane || lane.thread?.id !== thread || !lane.model || sampleKey(lane.model) !== key)
        return false
      Object.assign(settings.value, change)
      const entry = threads.value.find((t) => t.id === thread)
      if (entry) entry.settings = { ...entry.settings, ...change }
      if (lane.thread) lane.thread.settings = { ...lane.thread.settings, ...change }
      tokenCount.value = undefined
      return true
    } finally {
      contextBusy.value = false
    }
  }
  async function saveParams(value: ChatSettings, global = false) {
    if (temporary.value) return
    const patch: Record<string, unknown> = {}
    const sample = sampler(value)
    if (global)
      Object.assign(patch, {
        inferenceParams: sample,
        autoCompact: sample.autoCompact,
        compactPercent: sample.compactPercent,
      })
    if (options.value.rememberParamsPerModel && primary.value.model && !cast.value && !compare.value)
      patch.editModelParams = { [sampleKey(primary.value.model)]: sample }
    if (!Object.keys(patch).length) return
    const { settings: s } = await api('/api/chat/settings', patch, 'PUT')
    readSettings(s)
  }
  function readSettings(s: any) {
    pinned.value = s?.pinnedChatIds || []
    presets.value = s?.customPresets || []
    options.value = chatPreferences(s)
    modelParams.value = s?.inferenceParamsByModel || {}
    modelCompression.value = s?.compactByModel || {}
    preset.value = accountPreset(options.value, s?.inferenceParams)
  }
  const contextBusy = ref(false)
  const cast = ref<Cast>()
  const assistants = ref<Person[]>([])
  const narration = ref<Message>()
  const draft = ref('')
  const attachments = ref<Attachment[]>([])
  const quotes = ref<Quote[]>([])
  const outgoing = computed(() => quoteMessage(draft.value, quotes.value))
  const sideSelection = ref<{ thread: string; text: string }>()
  function addQuote(text: string) {
    if (preparing.value || !text.trim()) return
    if (quotes.value.length >= quoteCount) {
      notify('每条消息最多添加 12 条引用。', 'info')
      return
    }
    if (text.trim().length > quoteSize) {
      notify('引用不能超过 12000 个字符，请缩小选择范围。', 'info')
      return
    }
    quotes.value.push({ id: newID(), text: text.trim(), comment: '' })
    focus()
  }
  const pendingFiles = ref(0)
  const research = ref(false)
  const computerGrant = ref<ComputerGrant>()
  const turnAccess = useTurnAccess()
  watch(
    [
      () => route.key,
      () => engine.value?.base,
      projectId,
      () => primary.value.model?.id,
      () => primary.value.model?.provider?.id,
      () => primary.value.model?.quant,
      compare,
      cast,
      temporary,
      computerGrant,
      projectGrant,
      research,
      remote,
    ],
    turnAccess.reset
  )
  watch(
    () => settings.value.toolsEnabled,
    (enabled) => {
      if (!enabled) turnAccess.reset()
    }
  )
  const computerActive = ref(false)
  let expiry: number | undefined
  function revokeWindow() {
    const grant = computerGrant.value
    computerGrant.value = undefined
    window.clearTimeout(expiry)
    if (grant && nativeOwner()) void api('/api/computer/grant', { token: grant.token }, 'DELETE').catch(() => {})
  }
  function authorizeWindow(grant: ComputerGrant) {
    revokeWindow()
    computerGrant.value = grant
    expiry = window.setTimeout(revokeWindow, Math.max(0, grant.expiresAt - Date.now()))
  }
  async function emergencyStop() {
    revokeWindow()
    try {
      await api('/api/computer/stop', {})
      notify('已紧急停止。再次使用前需手动解除停止状态。', 'info')
    } catch (e) {
      report(e)
    }
  }
  watch(
    [
      projectGrant,
      projectId,
      () => route.key,
      () => engine.value?.base,
      () => primary.value.model && modelRequestID(primary.value.model),
      () => primary.value.model?.provider?.id,
      () => primary.value.model?.provider?.updated_at,
      () => primary.value.thread?.id,
      cast,
      compare,
      temporary,
      research,
    ],
    revokeWindow
  )
  const initialising = ref(false)
  const preparing = ref(false)
  const opening = ref(false)
  const editing = ref<Message>()
  const panel = ref<Panel>('')
  const rewindFrom = ref('')
  function collection(from = '') {
    rewindFrom.value = from
    show('collection')
  }
  async function bookmark(m: Message) {
    try {
      const result = await api<{ bookmark: number }>(threadPath(m.threadId) + '/bookmark', {
        id: m.id,
        enabled: !m.metadata?.bookmark,
      })
      m.metadata = { ...m.metadata, bookmark: result.bookmark }
      notify(result.bookmark ? '已添加书签' : '已取消书签')
    } catch (e) {
      report(e)
    }
  }
  async function undoRewind() {
    const lane = primary.value
    if (!lane.thread || !lane.undoRewind || !idle.value) return
    contextBusy.value = true
    try {
      const result = await api(threadPath(lane.thread.id) + '/rewind', {
        action: 'undo',
        fingerprint: lane.undoRewind,
      })
      lane.tip = result.tip
      lane.undoRewind = undefined
      notify('已撤销回退')
    } catch (e) {
      report(e)
    } finally {
      contextBusy.value = false
    }
  }
  const settingsTab = ref<'params' | 'tools' | 'extra'>('params')
  const chooser = ref(0)
  const editorProject = ref<Project>()
  const sending = ref(false)
  const sceneRemaining = ref(0)
  const active = computed(() => sending.value || !!lanes.value.some((l) => l.job))
  const busy = computed(
    () => contextBusy.value || active.value || preparing.value || opening.value || !!models.loading
  )
  const idle = computed(() => !busy.value && !pendingFiles.value)
  const online = computed(connected)
  const focusRequest = ref(0)
  const tokenCount = ref<number>()
  const loadError = ref('')
  const drafts = new Map<string, { text: string; files: Attachment[]; quotes: Quote[] }>()
  let sharedDraft = ''
  watch(
    () => prefs.shareDraft,
    () => {
      sharedDraft = ''
    }
  )
  const remoteTurnWarning = new Set<string>()
  let visit = 0
  let entry = 0
  let stopRequested = false
  let destroyed = false
  let initialised = false

  function focus() {
    focusRequest.value++
  }
  function show(which: Panel, tab: 'params' | 'tools' | 'extra' = 'params') {
    if (which === 'settings') settingsTab.value = tab
    if (!online.value) {
      navigate('runtime')
      return
    }
    panel.value = panel.value === which ? '' : which
    if (['selectChats', 'history', 'pickProject'].includes(panel.value)) void refreshHistory().catch(report)
    if (panel.value === 'settings') void resources()
    if (!panel.value) focus()
  }

  function close() {
    panel.value = ''
    focus()
  }
  function choose(index = 0) {
    if (!online.value) {
      navigate('runtime')
      return
    }
    if (busy.value) return
    chooser.value = index
    panel.value = 'choose'
    void models.refresh()
  }
  function select(model: Model) {
    if (busy.value) return
    const target = lanes.value[chooser.value]
    if (chooser.value === 0) selectPrimary(model)
    else if (target) target.model = model
    else lanes.value.push(emptyLane(model))
    close()
  }
  function report(e: unknown) {
    notify(humanError(e), 'error')
  }
  function draftKey() {
    return primary.value.thread?.id || 'draft:' + projectId.value
  }

  function stash() {
    if (temporary.value) {
      editing.value = undefined
      return
    }
    const key = draftKey()
    if (prefs.shareDraft && !editing.value) sharedDraft = draft.value
    if (!editing.value && (draft.value || attachments.value.length || quotes.value.length))
      drafts.set(key, {
        text: prefs.shareDraft ? '' : draft.value,
        files: attachments.value,
        quotes: quotes.value,
      })
    else drafts.delete(key)
    editing.value = undefined
  }
  function restore() {
    clearProjectGrant()
    const item = drafts.get(draftKey())
    draft.value = prefs.shareDraft ? sharedDraft : item?.text || ''
    attachments.value = item?.files || []
    quotes.value = item?.quotes || []
    sideSelection.value = undefined
    research.value = false
    tokenCount.value = undefined
    close()
  }
  function fresh(
    assigned = '',
    keepModels = true,
    ephemeral = options.value.temporaryByDefault && !assigned && !(keepModels && compare.value)
  ) {
    turnAccess.reset()
    if (!idle.value) {
      notify('请在本轮完成或停止后再切换对话。', 'info')
      return
    }
    const atNew = !primary.value.thread && assigned === projectId.value
    stash()
    if (atNew && !temporary.value) drafts.delete(draftKey())
    temporary.value = ephemeral
    lanes.value = keepModels ? lanes.value.map((l) => emptyLane(l.model)) : [emptyLane(primary.value.model)]
    cast.value = undefined
    settings.value = initialSettings(primary.value.model)
    projectId.value = assigned
    restore()
    if (ephemeral) {
      draft.value = ''
      attachments.value = []
      quotes.value = []
    }
  }
  async function newChat(plain = false) {
    if (!idle.value) return
    const id = personOptions.defaultAssistant
    if (!plain && id && !compare.value && assistants.value.some((a) => a.id === id)) {
      await startScene([id])
    } else fresh()
  }
  async function toggleTemporary() {
    if (!idle.value) return
    if (
      temporary.value &&
      hasChat.value &&
      !(await confirmAction('放弃当前临时对话并新建普通对话？如要保留消息，请先保存到历史。'))
    )
      return
    fresh('', false, !temporary.value)
    focus()
  }
  function titleFields(text: string, fallback = '新对话') {
    const titleHint = options.value.autoTitleNewChats ? Array.from(text.trim()).slice(0, 256).join('') : undefined
    return { title: threadLabel(fallback), titleHint }
  }
  async function saveTemporary() {
    const lane = primary.value
    const thread = lane.thread
    if (!idle.value || !temporary.value || !thread?.ephemeral || !lane.messages.length || compare.value) return
    contextBusy.value = true
    try {
      const start = lane.messages.find((m) => m.role === 'user')!
      const titles = titleFields(textOf(start).trim() || start.attachments?.[0]?.name || '')
      const id = newID()
      const messages = lane.messages.map((m) => ({ ...m, threadId: id }))
      const model = lane.model
      lane.thread = await api<Thread>('/api/chat/threads', {
        id,
        ...titles,
        createdAt: start.createdAt,
        updatedAt: Date.now(),
        modelId: thread.modelId,
        modelType: thread.modelType,
        modelGgufVariant: thread.modelGgufVariant || model?.quant || null,
        settings: threadSettings(settings.value),
        initialMessages: messages,
      })
      lane.messages = messages
      temporary.value = false
      editing.value = undefined
      await refreshHistory()
      notify('已保存到历史，记忆仍为关闭状态。')
    } catch (e) {
      report(e)
    } finally {
      contextBusy.value = false
    }
  }
  async function toggleCompare() {
    if (!idle.value) return
    if (temporary.value) return
    if (hasChat.value || cast.value) {
      const add = !compare.value
      if (!(await confirmAction('当前对话已保存在历史中。' + (add ? '新建一组模型对比？' : '回到单模型新对话？'))))
        return
      fresh(projectId.value, false, false)
      if (!add) return
    }
    if (compare.value) {
      lanes.value.splice(1)
      return
    }
    research.value = false
    const other = models.local.find(
      (m) => m.loaded && primary.value.model && modelKey(m) !== modelKey(primary.value.model)
    )
    lanes.value.push(emptyLane(other))
    if (!other) choose(1)
  }
  function editProject(p?: Project) {
    editorProject.value = p
    show('project')
  }

  function switchProject(project: string) {
    if (project === projectId.value) return
    clearProjectGrant()
    projectId.value = project
    Object.assign(settings.value, {
      fileProject: undefined,
      projectFileAccess: 'off',
      projectAttachments: undefined,
      permissionMode: 'ask',
      mcpChatServerIds: [],
      mcpEnabledForChat: false,
    })
    tokenCount.value = undefined
  }
  async function moveThreads(project: string, selected?: Thread[], title?: string) {
    if (!idle.value) return false
    const group = selected || lanes.value.flatMap((l) => (l.thread && !l.thread.ephemeral ? [l.thread] : []))
    if (!selected && temporary.value) return false
    const page = route.key
    contextBusy.value = true
    try {
      if (group.length) {
        const result = await api<{ ids: string[] }>(
          '/api/chat/threads',
          { ids: group.map((t) => t.id), action: 'move', projectId: project || null, title },
          'PATCH'
        )
        if (destroyed || page !== route.key) return false
        if (result.ids.includes(primary.value.thread?.id || '')) switchProject(project)
        await refreshHistory()
        for (const lane of lanes.value) {
          const next = threads.value.find((t) => t.id === lane.thread?.id)
          if (next) lane.thread = next
        }
      } else if (!selected) switchProject(project)
      await resources()
      return page === route.key && !destroyed
    } finally {
      contextBusy.value = false
    }
  }
  async function openFolderProject() {
    if (!idle.value || temporary.value || !canManageHost() || remote.value) return false
    const page = route.key,
      lane = primary.value,
      project = projectId.value
    const valid = () =>
      page === route.key && lane === primary.value && project === projectId.value && !destroyed && idle.value
    const lease = await desktop().PickWorkspaceFolder()
    if (!lease || !valid()) return false
    if (
      !(await confirmAction(
        '使用所选文件夹已关联的项目，或创建新项目。当前对话将移入该项目。文件工具仍需单独启用。',
        '选择工作文件夹'
      )) ||
      !valid()
    )
      return false
    const next = await api<Project>('/api/chat/projects', {
      id: newID(),
      name: lane.thread?.title.slice(0, 100) || threadLabel('对话项目'),
      nativePathLease: lease,
      reuseExisting: true,
      useFolderName: true,
    })
    if (!valid()) return false
    await refreshHistory()
    if (!valid() || !(await moveThreads(next.id))) return false
    notify('对话已移至 ' + next.name)
    return true
  }
  async function refreshHistory() {
    if (!online.value) return
    const [list, groups] = await Promise.all([
      api<{ threads: Thread[] }>('/api/chat/threads'),
      api<{ projects: Project[] }>('/api/chat/projects'),
    ])
    threads.value = list.threads.sort((a, b) => (b.updatedAt || b.createdAt) - (a.updatedAt || a.createdAt))
    projects.value = groups.projects
    if (!temporary.value && primary.value.thread && !busy.value) {
      const current = threads.value.find((t) => t.id === primary.value.thread?.id)
      if (current && projectId.value !== (current.projectId || '')) {
        switchProject(current.projectId || '')
        for (const lane of lanes.value) {
          const next = threads.value.find((t) => t.id === lane.thread?.id)
          if (next) lane.thread = next
        }
      }
    }
  }
  async function resources() {
    if (!online.value) return
    const [sources, services] = await Promise.allSettled([
      api<{ knowledgeBases: Knowledge[] }>('/api/rag/knowledge-bases'),
      api<Mcp[]>('/api/mcp/servers/'),
    ])
    if (sources.status === 'fulfilled') kb.value = sources.value.knowledgeBases
    if (services.status === 'fulfilled') mcp.value = services.value.filter((m) => m.is_enabled)
  }

  function speakAs(p?: Person) {
    if (!cast.value || !p || busy.value) return
    cast.value.speaker = p
    const id = p.model?.id || p.assistant?.preferredModel
    if (id) primary.value.model = models.find(id, p.model?.variant)
  }
  async function reloadScene(scene: Scene) {
    try {
      const changed = await loadScene(scene.threadId)
      if (primary.value.thread?.id !== scene.threadId) return
      cast.value = changed
      if (changed) speakAs(changed.speaker)
      close()
    } catch (e) {
      report(e)
    }
  }
  const visited: string[] = []
  let position = -1
  async function travelChat(delta: number) {
    const next = position + delta
    if (next >= 0 && next < visited.length && idle.value) {
      await openThread(visited[next], true)
      if (primary.value.thread?.id === visited[next]) position = next
    }
  }
  async function openThread(id: string, travel = false) {
    if (!idle.value) {
      notify('请在本轮完成或停止后再切换对话。', 'info')
      return
    }
    opening.value = true
    const current = ++visit
    try {
      const thread = await api<Thread>(threadPath(id))
      let group = [thread]
      if (thread.pairId) {
        const pair = await api<{ threads: Thread[] }>('/api/chat/threads?pair_id=' + pathID(thread.pairId))
        group = pair.threads.sort((a, b) => a.modelType.localeCompare(b.modelType)).slice(0, 2)
        if (!group.length) group = [thread]
      }
      const previous = primary.value.model
      const scene = await loadScene(id)
      const list = await Promise.all(
        group.map(async (t) => {
          const { messages, tip, undoRewind } = await api<{
            messages: Message[]
            tip?: string
            undoRewind?: string
          }>(threadPath(t.id) + '/messages')
          const model = models.find(t.modelId, t.modelGgufVariant, t.modelType === 'lora')
          return {
            ...emptyLane(model),
            thread: t,
            messages,
            tip: tip || undefined,
            undoRewind: undoRewind || undefined,
          }
        })
      )
      if (current !== visit || destroyed) return
      stash()
      temporary.value = false
      lanes.value = list
      const next = list[0].thread.id
      if (!travel && next !== visited[position]) {
        visited.splice(position + 1, visited.length, next)
        if (visited.length > 100) visited.shift()
        position = visited.length - 1
      }
      cast.value = scene
      if (scene && scene.members.length > 1) {
        const previous = turns.value[0].filter((m) => m.metadata?.roleplay?.speakerId).at(-1)
        scene.speaker = nextSpeaker(scene, previous?.metadata?.roleplay?.speakerId)
      }
      if (scene && !thread.modelId) {
        const speaker = scene.speaker
        const preferred = speaker?.model?.id || speaker?.assistant?.preferredModel
        primary.value.model = preferred
          ? models.find(preferred, speaker?.model?.variant)
          : (previous?.provider ? undefined : previous) || models.local.find((m) => m.loaded)
      }
      projectId.value = thread.projectId || ''
      settings.value = restoreSettings(
        scene || group.length > 1 ? preset.value : initialSettings(list[0].model),
        thread.settings
      )
      restore()
      if (scene?.speaker?.assistant) {
        const a = scene.speaker.assistant
        const s = settings.value
        if (!s.mcpChatServerIds.length && a.mcpServers?.length)
          s.mcpChatServerIds = a.mcpServers.filter((id) => mcp.value.some((m) => m.id === id))
        if (!turns.value[0].some((m) => m.role === 'user')) {
          if (a.webSearch) s.webFetchToolsEnabled = true
          if (s.webFetchToolsEnabled || s.codeToolsEnabled || s.mcpEnabledForChat) s.toolsEnabled = true
          if (s.deepResearchEnabled) research.value = true
        }
      }
      if (list.some((l) => !l.model && l.thread.modelId))
        notify('该对话所用的连接不可用，请重新选择模型。', 'info')
      for (const l of lanes.value) {
        if (l.thread?.id) void markRead(l.thread.id).catch(report)
        void recover(l).catch(report)
      }
    } catch (e) {
      report(e)
    } finally {
      if (current === visit) opening.value = false
    }
  }

  async function startScene(ids: string[], personaId?: string) {
    if (!idle.value) return
    try {
      const { threadId } = await api('/api/characters/chats', {
        characterIds: ids,
        personaId,
        projectId: projectId.value || null,
      })
      await refreshHistory()
      await openThread(threadId)
    } catch (e) {
      report(e)
    }
  }

  async function patchThread(id: string, body: unknown) {
    const updated = await api<Thread>(threadPath(id), body, 'PATCH')
    const lane = lanes.value.find((l) => l.thread?.id === id)
    if (lane) lane.thread = updated
    const i = threads.value.findIndex((t) => t.id === id)
    if (i >= 0) threads.value[i] = updated
    return updated
  }

  async function markRead(id: string) {
    await api(threadPath(id) + '/read', {}, 'PUT')
    const t = threads.value.find((t) => t.id === id)
    if (t) t.unread = false
  }
  async function pin(id: string) {
    const next = pinned.value.includes(id) ? pinned.value.filter((n) => n !== id) : [id, ...pinned.value]
    try {
      await api('/api/chat/settings', { pinnedChatIds: next }, 'PUT')
      pinned.value = next
    } catch (e) {
      report(e)
    }
  }

  async function fork(m: Message) {
    const source = lanes.value.find((l) => l.thread?.id === m.threadId)
    if (!idle.value || !source?.thread || source.thread.ephemeral) return
    contextBusy.value = true
    try {
      await patchThread(m.threadId, { settingsPatch: threadSettings(settings.value) })
      if (destroyed || !lanes.value.includes(source)) return
      const result = await api(threadPath(m.threadId) + '/fork', {
        locale: locale.value,
        messageId: m.id,
        newThreadId: newID(),
        createdAt: Date.now(),
      })
      if (result.containerSnapshotWarning) notify(result.containerSnapshotWarning, 'info')
      await refreshHistory()
      contextBusy.value = false
      if (!destroyed && lanes.value.includes(source)) await openThread(result.thread.id)
    } catch (e) {
      report(e)
    } finally {
      contextBusy.value = false
    }
  }
  async function switchBranch(lane: Lane, m: Message) {
    if (!idle.value) return
    const tip = lastDescendant(lane.messages, m.id)
    contextBusy.value = true
    try {
      if (lane.thread && !lane.thread.ephemeral) await api(threadPath(lane.thread.id) + '/branch', { tip }, 'PUT')
      lane.tip = tip
      lane.undoRewind = undefined
      focus()
    } catch (e) {
      report(e)
    } finally {
      contextBusy.value = false
    }
  }

  function edit(m: Message) {
    if (!idle.value || compare.value) return
    if (!editing.value) stash()
    editing.value = m
    quotes.value = []
    draft.value = textOf(m)
    attachments.value = m.attachments?.slice() || []
    close()
  }
  function cancelEdit() {
    editing.value = undefined
    restore()
  }

  async function attach(files: File[]) {
    if (!online.value || !files.length) return
    if (research.value) {
      notify('深入研究支持知识库，请改用知识库添加资料。', 'info')
      return
    }
    pendingFiles.value++
    try {
      for (const file of files) {
        try {
          if (attachments.value.length >= 12) throw new Error('每条消息最多添加 12 个附件。')
          attachments.value.push(
            await readAttachment(
              file,
              !temporary.value && settings.value.toolsEnabled && settings.value.codeToolsEnabled
            )
          )
        } catch (err) {
          report(err)
        }
      }
    } finally {
      pendingFiles.value--
      focus()
    }
  }

  function toggleTool(kind: 'webFetchToolsEnabled' | 'codeToolsEnabled' | 'urlFetchToolsEnabled') {
    const s = settings.value
    s[kind] = !(s.toolsEnabled && s[kind])
    s.toolsEnabled =
      s.urlFetchToolsEnabled ||
      s.webFetchToolsEnabled ||
      s.codeToolsEnabled ||
      s.mcpEnabledForChat ||
      s.ragEnabled ||
      s.fileToolsEnabled ||
      s.askUserEnabled ||
      s.planEnabled ||
      s.browserToolsEnabled ||
      s.projectFileAccess !== 'off'
    close()
  }

  async function documentThread(fallbackTitle = '文档问答') {
    if (temporary.value) throw new Error('临时对话不能保存文档。')
    if (!idle.value || compare.value) return
    const lane = primary.value
    if (!lane.thread) {
      const model = lane.model
      const now = Date.now()
      lane.thread = await api<Thread>('/api/chat/threads', {
        id: newID(),
        ...titleFields(outgoing.value, fallbackTitle),
        modelType: model?.isLora ? 'lora' : 'base',
        modelId: model ? keyOf(model) : '',
        modelGgufVariant: model?.quant || null,
        projectId: projectId.value || null,
        createdAt: now,
        updatedAt: now,
        settings: threadSettings(settings.value),
      })
      await refreshHistory()
    }
    return lane.thread
  }

  async function ensureThread(lane: Lane, index: number, pairId?: string) {
    const m = lane.model!
    const patch = {
      modelId: keyOf(m),
      modelGgufVariant: m.quant || null,
      updatedAt: Date.now(),
      settingsPatch: threadSettings(settings.value),
    }
    if (temporary.value) {
      lane.thread = {
        id: lane.thread?.id || 'temp-' + newID(),
        title: '临时对话',
        modelId: keyOf(m),
        modelType: m.isLora ? 'lora' : 'base',
        modelGgufVariant: m.quant || null,
        ephemeral: true,
        createdAt: lane.thread?.createdAt || Date.now(),
      }
      return
    }
    if (lane.thread) {
      const modelType = lane.thread.pairId ? lane.thread.modelType : m.isLora ? 'lora' : 'base'
      lane.thread = await patchThread(lane.thread.id, { ...patch, modelType })
    } else {
      const { settingsPatch, ...rest } = patch
      const title = draft.value.trim() || quotes.value[0]?.text || attachments.value[0]?.name || ''
      lane.thread = await api<Thread>('/api/chat/threads', {
        ...rest,
        id: newID(),
        ...titleFields(title),
        createdAt: Date.now(),
        modelType: pairId ? (index ? 'model2' : 'model1') : m.isLora ? 'lora' : 'base',
        pairId,
        projectId: projectId.value || null,
        settings: settingsPatch,
      })
    }
  }

  async function checkExternal(l: Lane) {
    const model = l.model!
    if (!model.provider || !l.messages.length || l.thread?.modelId === keyOf(model)) return true
    const id = (l.thread?.id || '') + ':' + model.provider.id
    if (remoteTurnWarning.has(id)) return true
    if (!(await confirmAction('本轮对话历史和附件会发送到“' + model.provider.display_name + '”。确认切换连接？')))
      return false
    remoteTurnWarning.add(id)
    return true
  }

  async function continueScene(count: number) {
    const thread = primary.value.thread?.id
    if (!idle.value || !thread || !cast.value?.speaker || compare.value || sceneRemaining.value) return
    if (!Number.isInteger(count) || count < 1 || count > 16) return
    if (!primary.value.model) {
      choose()
      return
    }
    if (cast.value.members.length < 2 || cast.value.scene.settings?.replyOrder === 'manual') count = 1
    const remote =
      cast.value.members.some((p) =>
        (p.model?.id || p.assistant?.preferredModel || '').startsWith('external::')
      ) || !!primary.value.model.provider
    if (
      (remote || settings.value.toolsEnabled) &&
      !(await confirmAction(
        '将继续生成 ' +
          count +
          ' 条角色回复。' +
          (remote ? '所选外部模型可能接收对话历史并产生费用。' : '') +
          (settings.value.toolsEnabled ? '发言时将沿用对话中的工具权限。' : '') +
          '继续？',
        '继续角色对话'
      ))
    )
      return
    if (!idle.value || primary.value.thread?.id !== thread) return
    stopRequested = false
    sceneRemaining.value = count
    try {
      while (
        sceneRemaining.value > 0 &&
        cast.value?.speaker &&
        !destroyed &&
        !stopRequested &&
        primary.value.thread?.id === thread &&
        route.page === 'chat'
      ) {
        const finished = await send(undefined, true)
        if (!finished || !textOf(primary.value.messages.at(-1)!).trim()) break
        sceneRemaining.value--
      }
    } finally {
      sceneRemaining.value = 0
    }
  }

  async function interrupt() {
    turnAccess.reset()
    stopRequested = true
    await Promise.all([...lanes.value.map((l) => stopJob(l.job)), models.cancelLoad()])
  }
  const promptQueue = usePromptQueue({
    thread: () => (temporary.value ? '' : primary.value.thread?.id || ''),
    available: () =>
      !temporary.value &&
      online.value &&
      !!primary.value.model &&
      !compare.value &&
      !cast.value &&
      !research.value &&
      !projectGrant.value &&
      !computerGrant.value &&
      !computerActive.value &&
      !editing.value &&
      !sceneRemaining.value,
    idle: () => idle.value && !initialising.value && route.page === 'chat',
    active: () => active.value,
    failed: () => !!primary.value.error || stopRequested,
    target: () => {
      const model = primary.value.model
      const s = settings.value
      return JSON.stringify([
        model && modelKey(model),
        model?.provider?.updated_at,
        projectId.value,
        s.toolsEnabled,
        s.trustedFolder,
        s.webFetchToolsEnabled,
        s.urlFetchToolsEnabled,
        s.codeToolsEnabled,
        s.browserToolsEnabled,
        s.askUserEnabled,
        s.planEnabled,
        s.fileToolsEnabled,
        s.fileProject,
        s.projectFileAccess,
        s.mcpEnabledForChat,
        s.mcpChatServerIds,
        s.ragEnabled,
        s.ragSource,
      ])
    },
    dispatch: (item, immediate) => send(undefined, false, item, immediate),
    interrupt,
  })
  function sharedFiles(files: Attachment[]) {
    const shared =
      !!projectId.value &&
      !temporary.value &&
      (settings.value.projectAttachments ?? options.value.projectAttachments)
    return files.map((file) => ({ ...file, sharedProject: shared ? projectId.value : undefined }))
  }
  async function enqueue(steer = false) {
    if (!promptQueue.canAdd || pendingFiles.value) return
    const input = outgoing.value,
      files = attachments.value.slice(),
      text = draft.value,
      selected = quotes.value.slice()
    if (!input.trim() && !files.length) return
    if (await promptQueue.add(input, sharedFiles(files), steer)) {
      if (draft.value === text) draft.value = ''
      quotes.value = quotes.value.filter((q) => !selected.includes(q))
      attachments.value = attachments.value.filter((f) => !files.includes(f))
      tokenCount.value = undefined
      focus()
    }
  }
  async function send(
    retry?: { lane: Lane; user: Message },
    continuation = false,
    queued?: QueuedPrompt,
    immediate = false
  ): Promise<boolean | undefined> {
    const input = queued?.text ?? outgoing.value
    const files = queued ? queued.attachments || [] : attachments.value.slice()
    const text = draft.value,
      selected = quotes.value.slice()
    if (!online.value) {
      navigate('runtime')
      return
    }
    if (
      !idle.value ||
      (!continuation && sceneRemaining.value) ||
      (!continuation && !retry && !input.trim() && !files.length)
    )
      return
    if (
      !retry &&
      !queued &&
      !continuation &&
      !editing.value &&
      !files.length &&
      !settings.value.skillSelection &&
      /^\/(context|compact)$/.test(input.trim())
    ) {
      if (!primary.value.model) {
        notify('请先选择模型。', 'info')
        return
      }
      draft.value = ''
      show('context')
      return
    }
    if (
      continuation &&
      (!cast.value?.speaker ||
        attachments.value.length ||
        outgoing.value.trim() ||
        editing.value ||
        research.value)
    )
      return
    if (
      temporary.value &&
      (projectGrant.value || research.value || settings.value.toolsEnabled || settings.value.ragEnabled)
    ) {
      notify('临时对话不会存储文档、工具或研究记录，请先关闭这些选项。', 'info')
      return
    }
    const access = turnAccess.next.value
    let permit: TurnPermit | undefined
    if (
      access &&
      (!canManageHost() ||
        remote.value ||
        primary.value.model?.provider ||
        compare.value ||
        !settings.value.toolsEnabled ||
        temporary.value ||
        research.value ||
        cast.value ||
        computerGrant.value ||
        projectGrant.value ||
        queued ||
        retry ||
        editing.value ||
        continuation ||
        files.length)
    ) {
      notify('本轮工具授权仅适用于单个本机模型的普通文字提问。请先取消申请或退出其他模式。', 'info')
      return
    }
    const windowGrant = computerGrant.value
    if (windowGrant) {
      if (
        !nativeOwner() ||
        windowGrant.expiresAt <= Date.now() ||
        windowGrant.thread !== primary.value.thread?.id
      ) {
        revokeWindow()
        notify('窗口授权已失效，请重新选择。', 'info')
        return
      }
      if (
        queued ||
        retry ||
        continuation ||
        cast.value ||
        temporary.value ||
        projectGrant.value ||
        compare.value ||
        research.value ||
        files.length ||
        editing.value
      ) {
        notify('窗口操作仅限本轮纯文字提问。可先撤销窗口授权，再使用其他模式。', 'info')
        return
      }
    }
    const targets = retry ? [retry.lane] : lanes.value
    const grant = projectGrant.value
    if (grant) {
      const model = primary.value.model
      if (
        !nativeOwner() ||
        grant.projectId !== projectId.value ||
        !model ||
        model.provider ||
        !models.loaded(model) ||
        modelRequestID(model) !== grant.model ||
        grant.expiresAt <= Date.now() ||
        (grant.threadId && grant.threadId !== primary.value.thread?.id)
      ) {
        clearProjectGrant()
        notify('本轮项目授权已失效，请重新选择资料并确认本机模型。', 'info')
        return
      }
      if (retry || continuation || compare.value || research.value) {
        notify('本轮项目资料仅授权给一个本机模型。请发送普通消息或移除本轮资料。', 'info')
        return
      }
    }
    if (
      cast.value?.scene.settings?.replyOrder !== 'manual' &&
      cast.value &&
      cast.value.members.length > 1 &&
      !retry &&
      !continuation
    ) {
      const mention = cast.value.members.find((m) => draft.value.includes('@' + m.name))
      if (mention) speakAs(mention)
    }
    const missing = targets.find((l) => !l.model)
    if (missing) {
      choose(lanes.value.indexOf(missing))
      return
    }
    const clips = retry
      ? audioCount(retry.user)
      : files.filter((a) => a.content.some((p) => p.type === 'audio')).length
    if (clips && targets.some((l) => l.model?.provider)) {
      notify('外部聊天连接不接受音频。可以先转为文字，或改用支持音频的本地模型。', 'info')
      return
    }
    if (
      clips &&
      settings.value.spokenReply &&
      targets.some((l) => l.model?.capabilities?.speaks) &&
      (clips !== 1 || settings.value.toolsEnabled || settings.value.stop.trim())
    ) {
      notify('语音回复只接受一段音频，请关闭工具并清空停止序列后重试。', 'info')
      return
    }
    if (research.value && (compare.value || files.length || !input.trim())) {
      notify('深入研究仅支持单模型文本提问，可在参数面板中指定知识库。', 'info')
      return
    }
    const pending: { lane: Lane; turns: Message[] }[] = []
    preparing.value = true
    const asResearch = !temporary.value && research.value && !retry
    const previousKey = draftKey()
    const copy = JSON.parse(JSON.stringify(settings.value)) as ChatSettings
    const config = grant
      ? localProjectTurn(copy)
      : nativeOwner()
        ? restrictProjectMCP(copy, project.value?.mcpServerIds)
        : copy
    if (access) {
      turnAccess.next.value = ''
      config.backgroundTools = false
    }
    delete config.computerSession
    if (windowGrant) {
      config.toolsEnabled = true
      config.computerSession = windowGrant.token
      config.ragEnabled = false
      config.fileProject = undefined
      config.projectFileAccess = 'off'
    }
    const context = retry
      ? branch(retry.lane.messages, retry.user.id).map(textOf)
      : [...turns.value[0].slice(-200).map(textOf), input]
    const lore = activeLore(cast.value?.speaker, context)
    const instructions = [project.value?.instructions, sceneInstructions(cast.value, lore)]
      .filter(Boolean)
      .join('\n\n')
    config.insertions = sceneInsertions(cast.value, lore)
    config.groupConversation = !!cast.value && cast.value.members.length > 1
    const speaker = cast.value?.speaker
    const role = speaker ? { speakerId: speaker.id, speakerName: speaker.name } : undefined
    if (speaker?.assistant?.contextMessages) config.contextMessages = speaker.assistant.contextMessages
    try {
      stopRequested = false
      const page = route.key
      for (const l of targets) if (!(await checkExternal(l))) return
      for (const { model } of targets) {
        if (
          model?.provider &&
          (config.ragEnabled || config.toolsEnabled) &&
          !(await confirmAction(
            '对话、检索片段和工具结果可能发送到「' + model.provider.display_name + '」。允许本轮共享？'
          ))
        )
          return
      }
      config.skillSelection = {}
      if (nativeOwner() && !temporary.value && !grant && !windowGrant && !asResearch && !cast.value) {
        const selected = await reviewSkills(
          retry ? textOf(retry.user) : input,
          projectId.value,
          targets.flatMap((l) => (l.model?.provider ? [l.model.provider.display_name] : [])),
          config.toolsEnabled
        )
        if (!selected) return
        config.skillSelection = selected
      }
      if (targets.some((l) => l.model?.provider?.native === false))
        throw new Error('请在设置中重新连接此模型提供商。')
      // An idle timer or an engine exit may have retired a previously loaded model.
      const residentTargets = targets.filter((l) => l.model?.engine && models.loaded(l.model))
      if (residentTargets.length) {
        const status = await api<{ serving?: string[]; serving_quants?: (string | null)[] }>(
          '/api/inference/status'
        )
        if (
          residentTargets.some(
            ({ model }) =>
              !status.serving?.some(
                (id, i) => id === model?.id && (!model.quant || status.serving_quants?.[i] === model.quant)
              )
          )
        )
          await models.refresh()
        if (destroyed || stopRequested || route.key !== page) return
      }
      const first = targets.find((l) => l.model && !l.model.provider && !models.loaded(l.model))
      if (grant && (first || !nativeOwner() || projectGrant.value !== grant))
        throw new Error('本机模型或项目已更改，请重新确认本轮资料。')
      if (first?.model) {
        const firstLocal = targets.find((l) => !l.model?.provider)
        if (first === firstLocal && !(await models.load(first.model))) return
      }
      if (destroyed || stopRequested) return
      for (const target of targets) {
        const m = target.model!
        if (!m.provider && models.loaded(m)) {
          const resident = models.find(m.id, m.quant, m.isLora)
          if (resident) target.model = resident
          const inputs = retry ? retry.user.attachments || [] : files
          if (resident?.capabilities?.vision === false && inputs.some((f) => f.type === 'image')) {
            notify(m.name + ' 不支持图片输入。请选择视觉模型。', 'info')
            return
          }
          if (
            resident?.capabilities?.tools === false &&
            config.toolsEnabled &&
            (config.codeToolsEnabled ||
              config.urlFetchToolsEnabled ||
              config.webFetchToolsEnabled ||
              config.mcpEnabledForChat ||
              config.fileToolsEnabled ||
              config.askUserEnabled ||
              config.planEnabled ||
              config.browserToolsEnabled ||
              config.projectFileAccess !== 'off')
          ) {
            notify(m.name + ' 不支持工具调用。请切换模型或关闭工具。', 'info')
            return
          }
        }
      }
      if (
        windowGrant &&
        (computerGrant.value !== windowGrant ||
          !primary.value.model ||
          primary.value.model.provider?.remote_tools_only ||
          (!primary.value.model.provider &&
            (!primary.value.model.capabilities?.vision || !primary.value.model.capabilities?.tools)))
      )
        throw new Error('请重新选择支持图片和工具调用的模型并授权窗口。')
      if (route.key !== page || destroyed || stopRequested) return
      if (
        !retry &&
        !queued &&
        !continuation &&
        (input !== outgoing.value ||
          files.length !== attachments.value.length ||
          files.some((f, i) => f !== attachments.value[i]))
      ) {
        notify('准备期间消息有改动，已保留草稿。请确认后重新发送。', 'info')
        return
      }
      const saveIncoming = (msg: Message) => (temporary.value ? Promise.resolve(msg) : saveMessage(msg))
      const pairId = compare.value ? primary.value.thread?.pairId || newID() : undefined
      for (const l of targets) {
        await ensureThread(l, lanes.value.indexOf(l), pairId)
        if (destroyed || stopRequested) return
        const previous = branch(l.messages, l.tip)
        if (
          !retry &&
          !continuation &&
          !grant &&
          !windowGrant &&
          config.autoCompact &&
          !temporary.value &&
          !compare.value &&
          previous.length >= 6
        ) {
          const info = await inspectContext(input, files)
          const cutoff = previous.at(-3)
          if (
            cutoff &&
            info.window &&
            info.tokens + info.reserved >= (info.window * config.compactPercent) / 100 &&
            !previous.slice(-3).some((m) => m.metadata?.compaction)
          ) {
            await summarize(cutoff, false, Math.max(128, Math.min(2048, Math.floor(info.window / 8))))
          }
        }
        const incoming: Message = {
          id: newID(),
          threadId: l.thread!.id,
          role: 'user',
          createdAt: Date.now(),
          parentId: editing.value ? editing.value.parentId : previous.at(-1)?.id,
          content:
            continuation && speaker
              ? [{ type: 'text', text: '请以「' + speaker.name + '」的身份承接上文发言，只写这一角色的内容。' }]
              : input.trim()
                ? [{ type: 'text', text: input.trim() }]
                : [],
          metadata: continuation ? { roleplay: { kind: 'turn', ...role } } : undefined,
          attachments: !continuation && files.length ? sharedFiles(files) : null,
        }
        if (access) {
          if (
            !l.model ||
            l.model.provider ||
            !canManageHost() ||
            remote.value ||
            !l.thread ||
            l.thread.ephemeral ||
            route.key !== page ||
            destroyed ||
            stopRequested
          )
            return
          const request = completionRequest(
            l.thread,
            branch([...l.messages, incoming], incoming.id),
            l.model,
            config,
            newID(),
            instructions
          )
          permit = await turnAccess.request(access, request)
          if (!permit || route.key !== page || destroyed || stopRequested) return
          if (
            input !== outgoing.value ||
            attachments.value.length ||
            l !== primary.value ||
            l.model.provider ||
            modelRequestID(l.model) !== request.model ||
            l.thread.id !== request.thread_id
          ) {
            notify('准备期间消息有改动，已保留草稿。请确认后重新发送。', 'info')
            return
          }
        }
        const user =
          retry?.user ||
          (queued
            ? await promptQueue.consume(queued, previous.at(-1)?.id, immediate)
            : await saveIncoming(incoming))
        if (!retry) l.messages.push(user)
        l.tip = user.id
        l.undoRewind = undefined
        pending.push({ lane: l, turns: branch(l.messages, user.id) })
      }
      if (!retry && !continuation && !queued) {
        if (draft.value === text) draft.value = ''
        attachments.value = attachments.value.filter((f) => !files.includes(f))
        quotes.value = quotes.value.filter((q) => !selected.includes(q))
        if (!temporary.value) {
          drafts.delete(previousKey)
          if (prefs.shareDraft) sharedDraft = ''
        }
        editing.value = undefined
        research.value = false
        tokenCount.value = undefined
      }
    } catch (e) {
      report(e)
      return
    } finally {
      preparing.value = false
    }
    close()
    void refreshHistory().catch(report)
    if (destroyed || stopRequested) return
    sending.value = true
    if (grant) projectGrant.value = undefined
    if (windowGrant) {
      window.clearTimeout(expiry)
      computerGrant.value = undefined
      computerActive.value = true
    }
    try {
      // Different local checkpoints may require a swap. Run those serially; independent providers stream together.
      if (
        pending.length === 2 &&
        pending.every((x) => !x.lane.model?.provider) &&
        !pending.every((x) => models.loaded(x.lane.model))
      ) {
        for (const [index, item] of pending.entries()) {
          if (destroyed || stopRequested) break
          if (
            index > 0 &&
            item.lane.model &&
            !models.loaded(item.lane.model) &&
            !(await models.load(item.lane.model))
          ) {
            item.lane.error = '模型未就绪，加载后可重试本轮。'
            break
          }
          const local = item.lane.model!
          item.lane.model = models.find(local.id, local.quant, local.isLora) || local
          if (!destroyed && !stopRequested) await runTurn(item.lane, item.turns, config, instructions, false, role)
        }
      } else
        await Promise.all(
          pending.map(({ lane, turns }) =>
            runTurn(lane, turns, config, instructions, asResearch, role, grant, permit)
          )
        )
    } finally {
      if (windowGrant) computerActive.value = false
      sending.value = false
    }
    if (!destroyed) {
      if (
        !stopRequested &&
        !temporary.value &&
        pending.some(({ lane }) => !lane.error && lane.messages.at(-1)?.role === 'assistant')
      )
        replyReady(primary.value.thread?.id || '')
      if (
        (cast.value ? personOptions.autoNarrate : voiceOptions.automatic) &&
        !stopRequested &&
        !primary.value.error &&
        route.page === 'chat' &&
        !document.hidden
      )
        narration.value = primary.value.messages.at(-1)
      if (cast.value && cast.value.members.length > 1 && !stopRequested && !primary.value.error)
        speakAs(nextSpeaker(cast.value, speaker?.id))
      void refreshHistory().catch(report)
      if (!temporary.value && route.page === 'chat' && !document.hidden)
        for (const l of lanes.value) if (l.thread) void markRead(l.thread.id).catch(report)
      void models.refresh()
      focus()
      return !stopRequested && !primary.value.error && primary.value.messages.at(-1)?.role === 'assistant'
    }
  }

  async function inspectContext(input = outgoing.value, files = attachments.value) {
    const lane = primary.value
    const model = lane.model
    if (!model) throw new Error('请先选择模型。')
    const thread = lane.thread || {
      id: newID(),
      title: '',
      modelType: 'base' as const,
      modelId: keyOf(model),
      createdAt: Date.now(),
    }
    const messages = [...turns.value[0]]
    if (input || files.length)
      messages.push({
        id: newID(),
        role: 'user',
        threadId: thread.id,
        createdAt: Date.now(),
        content: input ? [{ type: 'text', text: input }] : [],
        attachments: files,
      })
    const config = nativeOwner() ? restrictProjectMCP(settings.value, project.value?.mcpServerIds) : settings.value
    const request = completionRequest(thread, messages, model, config, newID(), project.value?.instructions || '')
    const result = await api<{
      tokens: number
      reserved: number
      available: number
      window: number
      measured: boolean
      external: boolean
      groups: Record<string, number>
      tools: { name: string; group: string; tokens: number }[]
      deferred: { name: string; connector: string; tokens: number }[]
      prompt: string
      warning: string
      memory: {
        state: string
        mode: string
        local_only: boolean
        omitted: number
        saved_here: number
        entries: {
          kind: string
          scope: string
          key: string
          value: string
          saved_here: boolean
          omitted: boolean
        }[]
      }
    }>('/api/chat/context', {
      request,
      thread: lane.thread?.id,
      project: projectId.value,
      paused: config.memoryDisabled,
      window: model.context || 0,
      temporary: temporary.value,
    })
    if (destroyed || primary.value !== lane || !lane.model || modelKey(lane.model) !== modelKey(model))
      throw new Error('统计期间模型已切换，请重新统计。')
    tokenCount.value = result.tokens
    return result
  }

  async function summarize(through: Message, useModel = false, budget = 1024, undo = false) {
    const model = primary.value.model
    if (temporary.value || contextBusy.value || through.threadId !== primary.value.thread?.id || active.value)
      return
    contextBusy.value = true
    try {
      const summary = await api<Compaction>(threadPath(through.threadId) + '/compact', {
        through: through.id,
        model: model ? modelRequestID(model) : '',
        use_model: useModel,
        budget,
        undo,
      })
      through.metadata = { ...through.metadata, compaction: undo ? undefined : summary }
      tokenCount.value = undefined
    } finally {
      contextBusy.value = false
    }
  }

  function countTokens() {
    show('context')
  }

  async function enter(params: Record<string, string>) {
    const file = params.asset && params.new === '1' ? takeChatFile(params.asset) : undefined
    if (file && !idle.value) {
      notify('请在本轮完成或停止后再切换对话。', 'info')
      return
    }
    if (!online.value || busy.value) return
    const ticket = ++entry
    initialising.value = true
    loadError.value = ''
    try {
      await Promise.all([
        models.refresh(),
        refreshHistory(),
        resources(),
        refreshOptions(),
        api<{ characters: Person[] }>('/api/characters').then(
          ({ characters }) =>
            (assistants.value = characters
              .filter((p) => p.assistant)
              .sort(
                (a, b) => Number(!!b.favorite) - Number(!!a.favorite) || (b.lastChatAt || 0) - (a.lastChatAt || 0)
              ))
        ),
        api('/api/chat/settings').then(({ settings: s }) => {
          readSettings(s)
        }),
      ])
      if (ticket !== entry || destroyed || !online.value || route.page !== 'chat') return
      if (!initialised) {
        initialised = true
        fresh(
          '',
          false,
          options.value.temporaryByDefault &&
            !params.kb &&
            !params.compare &&
            !params.project &&
            !params.assistant &&
            !params.character &&
            !params.thread
        )
      } else if (
        primary.value.thread &&
        !temporary.value &&
        !threads.value.some((t) => t.id === primary.value.thread?.id)
      ) {
        drafts.delete(primary.value.thread.id)
        draft.value = ''
        attachments.value = []
        quotes.value = []
        fresh('', false)
      }
      if (file) {
        if (!idle.value) {
          notify('请在本轮完成或停止后再切换对话。', 'info')
          return
        }
        if ((temporary.value && (hasChat.value || outgoing.value || attachments.value.length)) || editing.value) {
          if (!(await confirmAction('新建对话并添加附件将离开当前临时对话或放弃正在编辑的内容。继续吗？'))) return
          if (ticket !== entry || destroyed || !idle.value) return
        }
        if (
          !primary.value.thread &&
          !projectId.value &&
          !compare.value &&
          !cast.value &&
          !temporary.value &&
          !editing.value
        ) {
          close()
          research.value = false
        } else fresh('', false)
        await attach([file])
        return
      }
      if (params.temporary === '1') fresh('', false, true)
      else if (params.standalone === '1') fresh('', false, false)
      else if (params.thread) await openThread(params.thread)
      else if (params.assistant || params.character) await startScene([params.assistant || params.character])
      else if (params.new === '1' && !params.compare && !params.project && !params.model && !params.prompt)
        await newChat()
      else if (params.new === '1' || params.compare || params.project || (temporary.value && params.kb))
        fresh(
          params.project || '',
          false,
          options.value.temporaryByDefault && !params.project && !params.compare && !params.kb
        )
      if (ticket !== entry || destroyed) return
      if (params.model)
        selectPrimary(
          models.find(params.model, params.gguf_variant || params.variant, params.is_lora === '1', params.provider)
        )
      else if (!primary.value.model && !primary.value.thread) selectPrimary(models.local.find((m) => m.loaded))
      if (params.compare) lanes.value[1] = emptyLane(models.find(params.compare, params.compareVariant))
      if (params.import === '1') show('import')
      else if (params.history === '1') show('history')
      if (params.prompt) draft.value = params.prompt
      if (params.kb)
        Object.assign(settings.value, { ragEnabled: true, ragSource: { type: 'kb', kbId: params.kb } })
      focus()
    } catch (e) {
      if (ticket === entry) loadError.value = humanError(e)
    } finally {
      if (ticket === entry) initialising.value = false
    }
  }
  watch(
    [() => route.page, () => route.key, () => engine.value?.phase],
    () => {
      if (route.page === 'chat' && online.value) void enter({ ...route.params })
      else {
        entry++
        panel.value = ''
        initialising.value = false
      }
    },
    { immediate: true }
  )
  watch([outgoing, () => attachments.value.map((f) => f.id).join(',')], () => {
    tokenCount.value = undefined
  })
  onBeforeUnmount(() => {
    turnAccess.reset()
    clearProjectGrant()
    revokeWindow()
    if (computerActive.value) void emergencyStop()
    destroyed = true
    visit++
    for (const lane of lanes.value) lane.job?.controller.abort()
  })

  return reactive({
    models,
    lanes,
    primary,
    cast,
    assistants,
    newChat,
    narration,
    sceneRemaining,
    continueScene,
    startScene,
    speakAs,
    reloadScene,
    compare,
    turns,
    threads,
    projects,
    projectId,
    project,
    projectGrant,
    clearProjectGrant,
    pinned,
    presets,
    kb,
    mcp,
    preset,
    settings,
    draft,
    quotes,
    outgoing,
    addQuote,
    sideSelection,
    attachments,
    pendingFiles,
    research,
    initialising,
    preparing,
    opening,
    editing,
    panel,
    settingsTab,
    chooser,
    editorProject,
    active,
    busy,
    idle,
    online,
    focusRequest,
    tokenCount,
    loadError,
    hasChat,
    focus,
    show,
    close,
    choose,
    select,
    report,
    fresh,
    toggleCompare,
    editProject,
    moveThreads,
    openFolderProject,
    refreshHistory,
    resources,
    openThread,
    travelChat,
    patchThread,
    documentThread,
    turnAccess,
    authorizeWindow,
    revokeWindow,
    computerGrant,
    computerActive,
    emergencyStop,
    pin,
    fork,
    switchBranch,
    edit,
    cancelEdit,
    attach,
    toggleTool,
    send,
    enqueue,
    promptQueue,
    countTokens,
    options,
    saveParams,
    saveContext,
    compressionDefault,
    temporary,
    toggleTemporary,
    saveTemporary,
    inspectContext,
    summarize,
    contextBusy,
    collection,
    rewindFrom,
    bookmark,
    undoRewind,
    enter,
    stop: async () => {
      await Promise.all([promptQueue.pause(), interrupt()])
    },
  })
}
export type Chat = ReturnType<typeof useChat>
