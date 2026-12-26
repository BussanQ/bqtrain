import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { api, confirmAction, connected, engine, nativeOwner, navigate, notify, route } from '../api'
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
  type Message,
  type Model,
  type Project,
  type ProjectGrant,
  type Thread,
} from './protocol'
import { emptyLane, pathID, recover, runTurn, saveMessage, stopJob, threadPath, type Lane } from './generation'
import { readAttachment } from './attachments'
import { ensureModelStudio, useModels } from './models'
import {
  loadScene,
  nextSpeaker,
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
  | 'import'
export interface Knowledge {
  id: string
  name: string
  documentCount: number
  indexedCount: number
}
export interface Mcp {
  id: string
  display_name: string
  is_enabled: boolean
}
export interface Preset {
  name: string
  params: Partial<ChatSettings>
}

export function useChat() {
  const models = reactive(useModels())
  const lanes = ref<Lane[]>([emptyLane()])
  // A cached chat can outlive an engine change, unload or idle eviction.
  watch(() => models.local, catalog => {
    for (const lane of lanes.value) {
      const model = lane.model
      if (!model || model.provider || lane.job) continue
      const updated = catalog.find(m => (m.id === model.id || m.servedAs === model.id) && (!model.quant || m.quant === model.quant))
      if (updated) lane.model = model.isLora ? { ...updated, isLora: true } : updated
    }
  })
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
      void api('/api/chat/projects/' + pathID(grant.projectId) + '/context', { token: grant.token }, 'DELETE').catch(() => {})
  }
  watch([projectId, () => route.key, () => engine.value?.base, () => primary.value.model?.id,
    () => primary.value.model?.quant, () => primary.value.model?.provider?.id], clearProjectGrant)
  const pinned = ref<string[]>([])
  const presets = ref<Preset[]>([])
  const kb = ref<Knowledge[]>([])
  const mcp = ref<Mcp[]>([])
  const preset = ref(defaults())
  const settings = ref(defaults())
  const cast = ref<Cast>()
  const draft = ref('')
  const attachments = ref<Attachment[]>([])
  const pendingFiles = ref(0)
  const research = ref(false)
  const initialising = ref(false)
  const preparing = ref(false)
  const opening = ref(false)
  const editing = ref<Message>()
  const panel = ref<Panel>('')
  const settingsTab = ref<'params' | 'tools' | 'extra'>('params')
  const chooser = ref(0)
  const editorProject = ref<Project>()
  const sending = ref(false)
  const sceneRemaining = ref(0)
  const active = computed(() => sending.value || !!lanes.value.some((l) => l.job))
  const busy = computed(() => active.value || preparing.value || opening.value || !!models.loading)
  const idle = computed(() => !busy.value && !pendingFiles.value)
  const online = computed(connected)
  const focusRequest = ref(0)
  const tokenCount = ref<number>()
  const loadError = ref('')
  const drafts = new Map<string, { text: string; files: Attachment[] }>()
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
    if (panel.value === 'history') void refreshHistory().catch(report)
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
    if (target) target.model = model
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
    const key = draftKey()
    if (!editing.value && (draft.value || attachments.value.length))
      drafts.set(key, { text: draft.value, files: attachments.value })
    else drafts.delete(key)
    editing.value = undefined
  }
  function restore() {
    clearProjectGrant()
    const item = drafts.get(draftKey())
    draft.value = item?.text || ''
    attachments.value = item?.files || []
    research.value = false
    tokenCount.value = undefined
    close()
  }
  function fresh(assigned = '', keepModels = true) {
    if (!idle.value) {
      notify('请在本轮完成或停止后再切换对话。', 'info')
      return
    }
    const atNew = !primary.value.thread && assigned === projectId.value
    stash()
    if (atNew) drafts.delete(draftKey())
    lanes.value = keepModels ? lanes.value.map((l) => emptyLane(l.model)) : [emptyLane(primary.value.model)]
    cast.value = undefined
    settings.value = { ...preset.value }
    projectId.value = assigned
    restore()
  }
  async function toggleCompare() {
    if (!idle.value) return
    if (hasChat.value || cast.value) {
      const add = !compare.value
      if (!(await confirmAction('当前对话已保存在历史中。' + (add ? '新建一组模型对比？' : '回到单模型新对话？'))))
        return
      fresh(projectId.value, false)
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

  async function refreshHistory() {
    if (!online.value) return
    const [list, groups] = await Promise.all([
      api<{ threads: Thread[] }>('/api/chat/threads'),
      api<{ projects: Project[] }>('/api/chat/projects'),
    ])
    threads.value = list.threads.sort((a, b) => (b.updatedAt || b.createdAt) - (a.updatedAt || a.createdAt))
    projects.value = groups.projects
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
  async function openThread(id: string) {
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
          const { messages } = await api<{ messages: Message[] }>(threadPath(t.id) + '/messages')
          const model = models.find(t.modelId, t.modelGgufVariant, t.modelType === 'lora')
          return { ...emptyLane(model), thread: t, messages }
        })
      )
      if (current !== visit || destroyed) return
      stash()
      lanes.value = list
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
      settings.value = restoreSettings(preset.value, thread.settings)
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
      for (const l of lanes.value) void recover(l).catch(report)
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
    if (!idle.value) return
    try {
      const result = await api(threadPath(m.threadId) + '/fork', {
        messageId: m.id,
        newThreadId: newID(),
        createdAt: Date.now(),
      })
      if (result.containerSnapshotWarning) notify(result.containerSnapshotWarning, 'info')
      await refreshHistory()
      await openThread(result.thread.id)
    } catch (e) {
      report(e)
    }
  }
  function switchBranch(lane: Lane, m: Message) {
    if (idle.value) {
      lane.tip = lastDescendant(lane.messages, m.id)
      focus()
    }
  }

  function edit(m: Message) {
    if (!idle.value || compare.value) return
    if (!editing.value) stash()
    editing.value = m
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
            await readAttachment(file, settings.value.toolsEnabled && settings.value.codeToolsEnabled)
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

  function toggleTool(kind: 'webFetchToolsEnabled' | 'codeToolsEnabled') {
    const s = settings.value
    s[kind] = !(s.toolsEnabled && s[kind])
    s.toolsEnabled = s[kind] || s.webFetchToolsEnabled || s.codeToolsEnabled || s.mcpEnabledForChat || s.ragEnabled
    close()
  }

  async function documentThread() {
    if (!idle.value || compare.value) return
    const lane = primary.value
    if (!lane.thread) {
      const model = lane.model
      const now = Date.now()
      lane.thread = await api<Thread>('/api/chat/threads', {
        id: newID(),
        title: Array.from(draft.value.trim()).slice(0, 52).join('') || '文档问答',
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
    if (lane.thread) {
      const modelType = lane.thread.pairId ? lane.thread.modelType : m.isLora ? 'lora' : 'base'
      lane.thread = await patchThread(lane.thread.id, { ...patch, modelType })
    } else {
      const { settingsPatch, ...rest } = patch
      const title = (draft.value.trim() || attachments.value[0]?.name || '新对话').replace(/\s+/g, ' ')
      lane.thread = await api<Thread>('/api/chat/threads', {
        ...rest,
        id: newID(),
        title: Array.from(title).slice(0, 52).join(''),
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

  async function send(retry?: { lane: Lane; user: Message }, continuation = false) {
    if (!online.value) {
      navigate('runtime')
      return
    }
    if (
      !idle.value ||
      (!continuation && sceneRemaining.value) ||
      (!continuation && !retry && !draft.value.trim() && !attachments.value.length)
    )
      return
    if (
      continuation &&
      (!cast.value?.speaker || attachments.value.length || draft.value.trim() || editing.value || research.value)
    )
      return
    const targets = retry ? [retry.lane] : lanes.value
    const grant = projectGrant.value
    if (grant) {
      const model = primary.value.model
      if (!nativeOwner() || grant.projectId !== projectId.value || !model || model.provider ||
        !models.loaded(model) || modelRequestID(model) !== grant.model || grant.expiresAt <= Date.now() ||
        (grant.threadId && grant.threadId !== primary.value.thread?.id)) {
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
      : attachments.value.filter((a) => a.content.some((p) => p.type === 'audio')).length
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
    if (research.value && (compare.value || attachments.value.length || !draft.value.trim())) {
      notify('深入研究仅支持单模型文本提问，可在参数面板中指定知识库。', 'info')
      return
    }
    const pending: { lane: Lane; turns: Message[] }[] = []
    preparing.value = true
    const asResearch = research.value && !retry
    const previousKey = draftKey()
    const copy = JSON.parse(JSON.stringify(settings.value)) as ChatSettings
    const config = grant ? localProjectTurn(copy) : nativeOwner() ? restrictProjectMCP(copy, project.value?.mcpServerIds) : copy
    const context = [...turns.value[0].slice(-12).map(textOf), draft.value].join('\n')
    const instructions = [project.value?.instructions, sceneInstructions(cast.value, context)]
      .filter(Boolean)
      .join('\n\n')
    config.insertions = sceneInsertions(cast.value)
    config.groupConversation = !!cast.value && cast.value.members.length > 1
    const speaker = cast.value?.speaker
    const role = speaker ? { speakerId: speaker.id, speakerName: speaker.name } : undefined
    if (speaker?.assistant?.contextMessages) config.contextMessages = speaker.assistant.contextMessages
    try {
      stopRequested = false
      const page = route.key
      for (const l of targets) if (!(await checkExternal(l))) return
      for (const { model } of targets) {
        if (model?.provider && (config.ragEnabled || config.toolsEnabled) &&
            !(await confirmAction('对话、检索片段和工具结果可能发送到「' + model.provider.display_name + '」。允许本轮共享？'))) return
      }
      // Check once for both lanes, before creating threads or consuming the draft.
      const studioProvider = targets.some((l) => l.model?.provider?.native === false)
      if (studioProvider || asResearch) {
        const current = () => !destroyed && !stopRequested && route.key === page
        if (!(await ensureModelStudio(studioProvider ? '使用此提供商' : '深入研究', current))) return
      }
      // An idle timer or an engine exit may have retired a previously loaded model.
      const residentTargets = targets.filter(l => l.model?.engine && models.loaded(l.model))
      if (residentTargets.length) {
        const status = await api<{ serving?: string[]; serving_quants?: (string | null)[] }>('/api/inference/status')
        if (residentTargets.some(({ model }) => !status.serving?.some((id, i) =>
          id === model?.id && (!model.quant || status.serving_quants?.[i] === model.quant)
        ))) await models.refresh()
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
          const inputs = retry ? retry.user.attachments || [] : attachments.value
          if (resident?.capabilities?.vision === false && inputs.some((f) => f.type === 'image')) {
            notify(m.name + ' 不支持图片输入。请选择视觉模型。', 'info')
            return
          }
          if (
            resident?.capabilities?.tools === false &&
            config.toolsEnabled &&
            (config.codeToolsEnabled || config.webFetchToolsEnabled || config.mcpEnabledForChat)
          ) {
            notify(m.name + ' 不支持工具调用。请切换模型或关闭工具。', 'info')
            return
          }
        }
      }
      const pairId = compare.value ? primary.value.thread?.pairId || newID() : undefined
      for (const l of targets) {
        await ensureThread(l, lanes.value.indexOf(l), pairId)
        if (destroyed || stopRequested) return
        const previous = branch(l.messages, l.tip)
        const user =
          retry?.user ||
          (await saveMessage({
            id: newID(),
            threadId: l.thread!.id,
            role: 'user',
            createdAt: Date.now(),
            parentId: editing.value ? editing.value.parentId : previous.at(-1)?.id,
            content:
              continuation && speaker
                ? [{ type: 'text', text: '请以「' + speaker.name + '」的身份承接上文发言，只写这一角色的内容。' }]
                : draft.value.trim()
                  ? [{ type: 'text', text: draft.value.trim() }]
                  : [],
            metadata: continuation ? { roleplay: { kind: 'turn', ...role } } : undefined,
            attachments: !continuation && attachments.value.length ? attachments.value.slice() : null,
          }))
        if (!retry) l.messages.push(user)
        l.tip = user.id
        pending.push({ lane: l, turns: branch(l.messages, user.id) })
      }
      if (!retry && !continuation) {
        draft.value = ''
        attachments.value = []
        drafts.delete(previousKey)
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
          pending.map(({ lane, turns }) => runTurn(lane, turns, config, instructions, asResearch, role, grant))
        )
    } finally {
      sending.value = false
    }
    if (!destroyed) {
      if (cast.value && cast.value.members.length > 1 && !stopRequested && !primary.value.error)
        speakAs(nextSpeaker(cast.value, speaker?.id))
      void refreshHistory().catch(report)
      void models.refresh()
      focus()
      return !stopRequested && !primary.value.error && primary.value.messages.at(-1)?.role === 'assistant'
    }
  }

  async function countTokens() {
    const l = primary.value
    if (!l.model || l.model.provider || !models.loaded(l.model)) {
      notify('请先加载本地模型再计算上下文长度。', 'info')
      return
    }
    const t =
      l.thread ||
      ({ id: newID(), title: '', modelType: 'base', modelId: l.model.id, createdAt: Date.now() } as Thread)
    const messages = [...turns.value[0]]
    if (draft.value)
      messages.push({
        id: newID(),
        role: 'user',
        content: [{ type: 'text', text: draft.value }],
        threadId: t.id,
        createdAt: Date.now(),
      })
    if (!messages.length) return
    try {
      const req = completionRequest(
        t,
        messages,
        l.model,
        nativeOwner() ? restrictProjectMCP(settings.value, project.value?.mcpServerIds) : settings.value,
        newID(),
        project.value?.instructions || ''
      )
      const response = await api('/api/inference/chat/count_tokens', { ...req, stream: false })
      tokenCount.value = response.input_tokens ?? response.prompt_tokens ?? response.tokens
      if (tokenCount.value == null) notify('该模型未返回分词数。', 'info')
    } catch (e) {
      report(e)
    }
  }

  async function enter(params: Record<string, string>) {
    if (!online.value || busy.value) return
    const ticket = ++entry
    initialising.value = true
    loadError.value = ''
    try {
      await Promise.all([
        models.refresh(),
        refreshHistory(),
        resources(),
        api('/api/chat/settings').then(({ settings: s }) => {
          pinned.value = s?.pinnedChatIds || []
          presets.value = s?.customPresets || []
          preset.value = restoreSettings(defaults(), s?.inferenceParams)
          if (s?.inferenceParams?.maxTokens > 0) preset.value.maxTokens = s.inferenceParams.maxTokens
        }),
      ])
      if (ticket !== entry || destroyed || !online.value || route.page !== 'chat') return
      if (!initialised) {
        settings.value = { ...preset.value }
        initialised = true
      }
      if (params.thread) await openThread(params.thread)
      else if (params.assistant || params.character) await startScene([params.assistant || params.character])
      else if (params.new === '1' || params.compare || params.project) fresh(params.project || '', false)
      if (ticket !== entry || destroyed) return
      if (params.model)
        primary.value.model = models.find(
          params.model,
          params.gguf_variant || params.variant,
          params.is_lora === '1',
          params.provider
        )
      else if (!primary.value.model && !primary.value.thread)
        primary.value.model = models.local.find((m) => m.loaded)
      if (params.compare) lanes.value[1] = emptyLane(models.find(params.compare, params.compareVariant))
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
  watch(draft, () => {
    tokenCount.value = undefined
  })
  onBeforeUnmount(() => {
    clearProjectGrant()
    destroyed = true
    visit++
    for (const lane of lanes.value) lane.job?.controller.abort()
  })

  return reactive({
    models,
    lanes,
    primary,
    cast,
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
    refreshHistory,
    resources,
    openThread,
    patchThread,
    documentThread,
    pin,
    fork,
    switchBranch,
    edit,
    cancelEdit,
    attach,
    toggleTool,
    send,
    countTokens,
    enter,
    stop: async () => {
      stopRequested = true
      await Promise.all([...lanes.value.map((l) => stopJob(l.job)), models.cancelLoad()])
    },
  })
}
export type Chat = ReturnType<typeof useChat>
