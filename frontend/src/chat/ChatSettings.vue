<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Check, Database, ListRestart, Plus, Trash2 } from 'lucide-vue-next'
import { api, confirmAction, navigate, notify, canManageHost } from '../api'
import { defaults, threadSettings, type ChatSettings } from './protocol'
import { applySample, sampler } from './conversation'
import { label } from '../language'
import { remote } from '../web'
import { browserEnabled, openPanel } from './browser'
import ChatSources from './ChatSources.vue'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'

const { chat, embedded } = defineProps<{ chat: Chat; embedded?: boolean }>()
const emit = defineEmits<{ done: [] }>()
const s = ref<ChatSettings>(JSON.parse(JSON.stringify(chat.settings)))
const tab = ref<'params' | 'tools' | 'extra'>(chat.settingsTab)
if (s.value.fileProject !== chat.projectId || !chat.project?.sandboxWorkingFolder)
  s.value.projectFileAccess = 'off'
const access = ref(chat.turnAccess.next)
const canRequest = computed(
  () =>
    s.value.toolsEnabled &&
    canManageHost() &&
    !remote.value &&
    !chat.primary.model?.provider &&
    !chat.compare &&
    !chat.cast &&
    !chat.temporary &&
    !chat.projectGrant &&
    !chat.computerGrant &&
    !chat.research
)
const hostTools = ref(false)
watch(
  () => canRequest.value && s.value.codeToolsEnabled && tab.value === 'tools',
  async (ok, _, cleanup) => {
    if (!ok) return
    const controller = new AbortController()
    cleanup(() => controller.abort())
    try {
      const result = await api('/api/settings/sandbox', undefined, 'GET', undefined, controller.signal)
      if (!controller.signal.aborted) hostTools.value = result.hostTools === true
    } catch (e) {
      if (!controller.signal.aborted) chat.report(e)
    }
  },
  { immediate: true }
)
const trusted = ref<{ id: string; name: string; path: string; available: boolean }[]>([])
watch(
  () =>
    s.value.codeToolsEnabled &&
    tab.value === 'tools' &&
    s.value.toolsEnabled &&
    !remote.value &&
    canManageHost() &&
    !chat.primary.model?.provider &&
    !chat.compare,
  async (ready, _, cleanup) => {
    const controller = new AbortController()
    cleanup(() => controller.abort())
    if (!ready) {
      trusted.value = []
      return
    }
    try {
      const result = await api('/api/settings/sandbox/trusted', undefined, 'GET', undefined, controller.signal)
      if (controller.signal.aborted) return
      trusted.value = result.folders
      if (!trusted.value.some((t) => t.id === s.value.trustedFolder && t.available))
        s.value.trustedFolder = undefined
    } catch (e) {
      if (!controller.signal.aborted) chat.report(e)
    }
  },
  { immediate: true }
)
const working = ref(false)
const presetName = ref('')
const addPreset = ref(false)
const chatDefaults = ref(false)
const ragId = computed({
  get: () => (s.value.ragSource.type === 'kb' ? s.value.ragSource.kbId : ''),
  set: (id: string) => {
    s.value.ragSource = id ? { type: 'kb', kbId: id } : { type: 'thread' }
  },
})
const sliders = [
  { key: 'temperature', name: '温度', min: 0, max: 2, step: 0.01 },
  { key: 'topP', name: 'Top P', min: 0, max: 1, step: 0.01 },
  { key: 'topK', name: 'Top K', min: -1, max: 100, step: 1 },
  { key: 'minP', name: 'Min P', min: 0, max: 1, step: 0.01 },
  { key: 'repetitionPenalty', name: '重复惩罚', min: 1, max: 2, step: 0.01 },
  { key: 'presencePenalty', name: '存在惩罚', min: 0, max: 2, step: 0.01 },
] as const
const visible = computed(() =>
  sliders.filter(
    (k) =>
      !chat.lanes.every((l) => l.model?.provider) || ['temperature', 'topP', 'presencePenalty'].includes(k.key)
  )
)

function sample() {
  return sampler(s.value)
}
async function writePreset(name: string, remove = false) {
  if (!name.trim() || working.value) return
  name = name.trim()
  if (
    (remove || chat.presets.some((p) => p.name === name)) &&
    !(await confirmAction((remove ? '删除' : '覆盖') + '预设“' + name + '”？'))
  )
    return
  working.value = true
  try {
    const result = await api(
      '/api/chat/settings',
      { editCustomPresets: { [name]: remove ? null : { name, params: sample() } } },
      'PUT'
    )
    chat.presets = result.settings?.customPresets || []
    presetName.value = ''
    addPreset.value = false
    notify(remove ? '预设已删除' : '预设已保存')
  } catch (e) {
    chat.report(e)
  } finally {
    working.value = false
  }
}
function applyPreset(params: Partial<ChatSettings>) {
  s.value = applySample(s.value, params)
}
async function save() {
  const value = s.value
  const bad = sliders.find((k) => !Number.isFinite(value[k.key]) || value[k.key] < k.min || value[k.key] > k.max)
  if (bad) {
    tab.value = 'params'
    notify('请检查' + bad.name + '的取值范围。', 'error')
    return
  }
  if (
    !value.toolsEnabled ||
    !value.codeToolsEnabled ||
    chat.primary.model?.provider ||
    chat.compare ||
    remote.value
  )
    value.trustedFolder = undefined
  if (
    value.toolsEnabled &&
    ((!value.unlimitedTools && (!Number.isSafeInteger(value.toolLimit) || value.toolLimit < 0)) ||
      (!value.waitForTools &&
        (!Number.isInteger(value.toolTimeout) || value.toolTimeout < 1 || value.toolTimeout > 86400)))
  ) {
    tab.value = 'tools'
    notify('请检查工具调用次数和超时时间。', 'error')
    return
  }
  if (value.toolsEnabled && value.mcpEnabledForChat && !value.mcpChatServerIds.length) {
    tab.value = 'tools'
    notify('请至少选择一个 MCP 服务。', 'error')
    return
  }
  if (value.seed !== null && !Number.isSafeInteger(value.seed)) {
    tab.value = 'params'
    notify('随机种子须为整数。', 'error')
    return
  }
  if (value.ragEnabled && !ragId.value && !chat.primary.thread && !chat.projectId) {
    tab.value = 'tools'
    notify('请选择一个知识库，或在创建对话后添加文档。', 'info')
    return
  }
  working.value = true
  try {
    if (chat.temporary) {
      value.memoryDisabled = true
      value.autoCompact = false
    } else await chat.saveParams(value, chatDefaults.value)
    for (const lane of chat.lanes) {
      if (lane.thread && !lane.thread.ephemeral)
        await chat.patchThread(lane.thread.id, { settingsPatch: threadSettings(value) })
    }
    chat.settings = value
    chat.turnAccess.next =
      canRequest.value && (access.value === 'automatic' || value.codeToolsEnabled) ? access.value : ''
    dismiss()
  } catch (e) {
    chat.report(e)
  } finally {
    working.value = false
  }
}
function dismiss() {
  if (embedded) emit('done')
  else chat.close()
}
function go(page: string) {
  dismiss()
  navigate(page)
}
</script>
<template>
  <Dialog :embedded="embedded" title="推理参数" :width="442" drawer @close="chat.close">
    <div class="tabs row">
      <button :disabled="working" :class="{ selected: tab === 'params' }" @click="tab = 'params'">生成</button>
      <button
        v-if="!chat.temporary"
        :disabled="working"
        :class="{ selected: tab === 'tools' }"
        @click="tab = 'tools'"
      >
        工具与检索
      </button>
      <button :disabled="working" :class="{ selected: tab === 'extra' }" @click="tab = 'extra'">高级</button>
    </div>
    <form :id="embedded ? 'chat-settings-panel' : 'chat-settings'" class="form stack" @submit.prevent="save">
      <template v-if="tab === 'params'">
        <section>
          <div class="between">
            <h3>预设</h3>
            <button v-if="!chat.temporary" type="button" @click="addPreset = !addPreset">
              <Plus :size="14" />
              保存当前参数
            </button>
          </div>
          <div class="options row">
            <button type="button" @click="s = defaults()">默认值</button>
            <button type="button" @click="applyPreset({ temperature: 0.15, topP: 0.85, topK: 10, minP: 0.05 })">
              精确
            </button>
            <button type="button" @click="applyPreset({ temperature: 1.1, topP: 0.98, topK: 60, minP: 0.01 })">
              创意
            </button>
            <div v-for="p in chat.presets" :key="p.name" class="preset">
              <button type="button" @click="applyPreset(p.params)">{{ p.name }}</button>
              <button class="icon" type="button" title="删除预设" @click="writePreset(p.name, true)">
                <Trash2 :size="13" />
              </button>
            </div>
          </div>
          <div v-if="addPreset" class="row save-as">
            <input
              v-model="presetName"
              placeholder="预设名称"
              maxlength="120"
              @keydown.enter.prevent="writePreset(presetName)"
            />
            <button
              class="secondary"
              type="button"
              :disabled="!presetName.trim() || working"
              @click="writePreset(presetName)"
            >
              保存
            </button>
          </div>
        </section>
        <label class="block">
          系统提示词
          <textarea v-model="s.systemPrompt" rows="5" placeholder="设定回答风格、任务和约束"></textarea>
        </label>
        <div v-if="chat.project?.instructions" class="hint">另有项目指令会自动加入上下文。</div>
        <label class="between">
          思考模式
          <select v-model="s.reasoningEnabled">
            <option :value="undefined">由模型决定</option>
            <option :value="true">开启</option>
            <option :value="false">关闭</option>
          </select>
        </label>
        <label v-if="s.reasoningEnabled" class="between">
          思考强度
          <select v-model="s.reasoningEffort">
            <option :value="undefined">默认</option>
            <option v-for="k in ['minimal', 'low', 'medium', 'high', 'xhigh', 'max']" :key="k">{{ k }}</option>
          </select>
        </label>
        <hr />
        <label v-for="item in visible" :key="item.key" class="slider">
          <span>{{ label(item.name) }}</span>
          <input v-model.number="s[item.key]" type="range" :min="item.min" :max="item.max" :step="item.step" />
          <input
            v-model.number="s[item.key]"
            type="number"
            required
            :min="item.min"
            :max="item.max"
            :step="item.step"
          />
        </label>
        <label class="between">
          输出上限
          <small>0 为自动</small>
          <input v-model.number="s.maxTokens" type="number" required min="0" step="1" />
        </label>
        <label class="between">
          随机种子
          <input
            :value="s.seed ?? ''"
            type="number"
            min="-2147483648"
            max="2147483647"
            step="1"
            placeholder="随机"
            @input="
              s.seed =
                ($event.target as HTMLInputElement).value === ''
                  ? null
                  : ($event.target as HTMLInputElement).valueAsNumber
            "
          />
        </label>
        <p
          v-if="
            chat.options.rememberParamsPerModel &&
            !chat.temporary &&
            !chat.cast &&
            !chat.compare &&
            chat.primary.model
          "
          class="hint"
        >
          应用后会为当前模型记住提示词与采样参数，不包含工具或权限。
        </p>
        <label v-if="!chat.temporary" class="row">
          <input v-model="chatDefaults" type="checkbox" />
          将提示词与采样参数用于后续新对话
        </label>
      </template>
      <template v-else-if="tab === 'tools'">
        <label class="row">
          <input v-model="s.toolsEnabled" type="checkbox" />
          允许模型使用工具
        </label>
        <section v-if="s.toolsEnabled" class="stack">
          <label class="row">
            <input v-model="s.webFetchToolsEnabled" type="checkbox" />
            联网搜索（需在连接器设置 SearXNG）
          </label>
          <label v-if="!chat.primary.model?.provider?.remote_tools_only" class="row">
            <input v-model="s.urlFetchToolsEnabled" type="checkbox" />
            读取公网网页（逐次确认，无需搜索服务）
          </label>
          <label class="row">
            <input v-model="s.codeToolsEnabled" type="checkbox" />
            代码与文件工具（逐次确认）
          </label>
          <template v-if="s.codeToolsEnabled && trusted.length">
            <label class="block">
              受信任的文件夹
              <select v-model="s.trustedFolder" aria-label="受信任的文件夹">
                <option :value="undefined">不使用</option>
                <option v-for="f in trusted" :disabled="!f.available" :key="f.id" :value="f.id">
                  {{ f.path }}
                </option>
              </select>
            </label>
            <p v-if="s.trustedFolder" class="hint">
              仅本次对话使用。选择高风险时询问后，模型可读取该目录的文本并运行版本一致的独立脚本。写入需确认。
            </p>
          </template>
          <label class="row">
            <input type="checkbox" v-model="s.askUserEnabled" />
            允许模型提问并等待我回答
          </label>
          <label class="row">
            <input type="checkbox" v-model="s.planEnabled" />
            允许助手提议更新对话待办，逐次确认
          </label>
          <label class="row">
            <input type="checkbox" v-model="s.fileToolsEnabled" />
            查看对话目录和读取文本（逐次确认）
          </label>
          <label class="between" v-if="chat.project?.sandboxWorkingFolder">
            项目文件 · {{ chat.project.name }}
            <select v-model="s.projectFileAccess" @change="s.fileProject = chat.projectId">
              <option value="off">关闭</option>
              <option value="read">只读</option>
              <option value="write">允许读写</option>
            </select>
          </label>
          <p v-if="chat.projectId" class="hint">
            {{
              chat.project?.sandboxWorkingFolder
                ? '项目文件操作逐次确认，写入会直接修改项目。命令只能在独立对话目录中执行。'
                : '可在项目的高级设置里启用项目文件工具。'
            }}
          </p>
          <button
            v-if="s.codeToolsEnabled"
            type="button"
            class="secondary"
            @click="
              () => {
                dismiss()
                navigate('settings', { tab: 'sandbox' })
              }
            "
          >
            检查沙盒
          </button>
          <label v-if="browserEnabled" class="row">
            <input type="checkbox" v-model="s.browserToolsEnabled" />
            浏览器工具（逐次确认）
          </label>
          <button
            v-if="s.browserToolsEnabled"
            type="button"
            class="secondary"
            @click="
              () => {
                dismiss()
                openPanel()
              }
            "
          >
            在浏览器设置中允许调用
          </button>
          <label class="between">
            调用前确认
            <select v-model="s.permissionMode">
              <option value="ask">逐次询问</option>
              <option value="auto">高风险时询问</option>
            </select>
          </label>
          <p class="hint">
            本机工具需支持函数调用的 GGUF 或兼容的外部模型。搜索和检索逐次询问。仅在选择高风险时询问且 MCP
            工具已设为始终允许时跳过确认。
          </p>
          <template v-if="canRequest">
            <label class="between">
              下一条消息的工具权限
              <select v-model="access" aria-label="下一条消息的工具权限">
                <option value="">按上方设置</option>
                <option value="automatic">自动运行 · 系统沙盒</option>
                <option value="software" :disabled="!s.codeToolsEnabled || !hostTools">低 · 仅软件防护</option>
                <option value="full" :disabled="!s.codeToolsEnabled || !hostTools">完全访问 · 无系统沙盒</option>
              </select>
            </label>
            <p v-if="access === 'automatic'" class="hint">
              自动执行所选工具。代码保留系统隔离，带有明确审批要求的操作仍需确认。
            </p>
            <p v-if="access === 'software'" class="hint">
              仅软件防护。Python 和终端可以访问本机账号的文件和网络，每条命令都要确认。
            </p>
            <p v-if="access === 'full'" class="danger">
              本轮允许模型以当前账号自动执行主机命令，可能导致文件丢失或数据外泄。
            </p>
            <p v-if="s.codeToolsEnabled && !hostTools" class="hint">
              主机命令默认关闭。如需仅软件防护或完全访问，请在服务启动前设置 BQTRAIN_HOST_TOOLS=1。
            </p>
            <p v-if="access" class="hint">发送前再次确认，仅限普通文字消息，本轮不转后台，不保存授权。</p>
          </template>
          <label class="row">
            <input
              v-model="s.mcpEnabledForChat"
              type="checkbox"
              @change="s.unlimitedTools = s.mcpEnabledForChat"
            />
            使用 MCP 连接器
          </label>
          <div v-if="s.mcpEnabledForChat" class="services stack">
            <label class="between">
              MCP 工具定义
              <select v-model="s.mcpLoadMode" aria-label="MCP 工具定义">
                <option value="auto">自动</option>
                <option value="defer">按需查找</option>
                <option value="all">全部加载</option>
              </select>
            </label>
            <p class="hint">
              自动模式会在工具较多或占用上下文较大时延后加载。模型查找后可使用匹配的工具，调用权限保持不变。
            </p>
            <label v-for="svc in chat.mcp" :key="svc.id" class="row">
              <input v-model="s.mcpChatServerIds" type="checkbox" :value="svc.id" />
              {{ svc.display_name }}
            </label>
            <button type="button" class="secondary" @click="go('connectors')">管理连接器</button>
          </div>
          <label class="row">
            <input v-model="s.unlimitedTools" type="checkbox" />
            不限每条消息的工具调用次数
          </label>
          <label v-if="!s.unlimitedTools" class="between">
            工具调用上限
            <input v-model.number="s.toolLimit" type="number" required min="0" step="1" />
          </label>
          <p class="hint">
            {{
              s.unlimitedTools
                ? '工具可多次调用，直到回复结束或手动停止。外部模型可能按次计费。'
                : '每条消息单独计数。设为 0 时不向模型提供工具。'
            }}
          </p>
          <label class="row">
            <input v-model="s.waitForTools" type="checkbox" />
            等待工具完成，不额外限制单次调用时间
          </label>
          <label v-if="!s.waitForTools" class="between">
            超时时间（秒）
            <input v-model.number="s.toolTimeout" type="number" required min="1" max="86400" step="1" />
          </label>
          <template
            v-if="
              s.codeToolsEnabled && !s.waitForTools && !remote && !chat.primary.model?.provider?.remote_tools_only
            "
          >
            <label class="row">
              <input v-model="s.backgroundTools" type="checkbox" />
              前台等待超时后，允许已批准的 Python 和终端调用转到后台
            </label>
            <p v-if="s.backgroundTools" class="hint">
              可在对话活动中查看和停止任务。模型也可请求查看或停止本对话的任务。沙盒时间上限需要长于前台等待时间。
            </p>
          </template>
          <p class="hint">沙盒资源限制和连接器自己的超时设置仍会生效。</p>
          <label class="row">
            <input v-model="s.healTools" type="checkbox" />
            修复工具参数格式
          </label>
          <label class="row">
            <input v-model="s.nudgeTools" type="checkbox" />
            参数校验失败时，让模型重试一次
          </label>
          <label class="row">
            <input v-model="s.dedupTools" type="checkbox" />
            跳过本次回复中已成功的相同调用
          </label>
          <p class="hint">修复后仍会验证参数和权限。需要反复读取同一文件的任务可关闭去重。</p>
        </section>
        <hr />
        <div class="between">
          <label class="row">
            <input v-model="s.ragEnabled" type="checkbox" />
            检索文档
          </label>
          <button type="button" @click="go('knowledge')">
            <Database :size="14" />
            知识库
          </button>
        </div>
        <section v-if="s.ragEnabled" class="stack">
          <label class="block">
            检索来源
            <select v-model="ragId">
              <option value="">本对话和所属项目</option>
              <option v-for="b in chat.kb" :key="b.id" :value="b.id">
                {{ b.name }} · {{ b.indexedCount }} 份已索引
              </option>
            </select>
          </label>
          <label class="between">
            检索策略
            <select v-model="s.ragMode">
              <option value="hybrid">混合</option>
              <option value="lexical">关键词</option>
              <option value="dense">语义</option>
            </select>
          </label>
          <label class="between">
            返回片段数
            <input v-model.number="s.ragTopK" type="number" min="1" max="50" step="1" required />
          </label>
          <label class="between">
            最低相关度
            <input v-model.number="s.ragAutoInjectMinScore" type="number" min="0" max="1" step=".001" required />
          </label>
          <ChatSources :chat="chat" :settings="s" @busy="working = $event" />
          <p class="hint">相关片段会加入模型上下文。若使用外部服务，片段也会随本轮请求发出。</p>
        </section>
      </template>
      <template v-else>
        <label class="between">
          超出上下文时
          <select v-model="s.contextPolicy">
            <option value="rolling">滚动移除旧消息</option>
            <option value="checkpoint">保留最新一轮</option>
            <option value="error">报错并停止</option>
          </select>
        </label>
        <label v-if="!chat.temporary" class="between">
          自动压缩较早的对话
          <input type="checkbox" v-model="s.autoCompact" />
        </label>
        <label v-if="!chat.temporary && s.autoCompact" class="between">
          压缩阈值（含回复空间，%）
          <input v-model.number="s.compactPercent" type="number" min="40" max="98" required />
        </label>
        <label v-if="!chat.temporary" class="between">
          此对话暂停读取和写入记忆
          <input type="checkbox" v-model="s.memoryDisabled" />
        </label>
        <label class="between">
          保留最近消息数
          <small>0 为全部</small>
          <input v-model.number="s.contextMessages" type="number" min="0" step="1" required />
        </label>
        <label class="row">
          <input v-model="s.json" type="checkbox" />
          要求返回 JSON 对象
        </label>
        <label class="block">
          停止序列
          <textarea v-model="s.stop" rows="3" placeholder="每行一个停止序列"></textarea>
        </label>
        <hr />
        <h3>深入研究</h3>
        <label class="between">
          最大步骤数
          <input v-model.number="s.researchSteps" type="number" min="1" max="30" required />
        </label>
        <label class="between">
          最多参考资料
          <input v-model.number="s.researchSources" type="number" min="1" max="100" required />
        </label>
        <p class="hint">高级配置仅在当前会话期间生效，具体取决于推理引擎与模型能力。</p>
      </template>
    </form>
    <template #footer>
      <button class="reset" @click="s = defaults()">
        <ListRestart :size="15" />
        重置
      </button>
      <button class="secondary" @click="dismiss()">取消</button>
      <button
        class="primary"
        :form="embedded ? 'chat-settings-panel' : 'chat-settings'"
        :disabled="working || chat.busy"
      >
        <Check :size="15" />
        应用
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.tabs {
  padding: 4px;
  border-radius: 11px;
  background: var(--soft);
  gap: 3px;
  margin-bottom: 20px;
}
.tabs button {
  flex: 1;
  color: var(--muted);
  font-size: 13px;
}
.tabs .selected {
  color: var(--text);
  background: var(--surface);
  box-shadow: 0 1px 3px #0001;
}
.form {
  font-size: 13px;
  gap: 17px;
}
.form button {
  font-size: 12px;
}
h3 {
  font-size: 13px;
}
.hint,
small {
  font-size: 12px;
  color: var(--muted);
  line-height: 1.7;
}
.block {
  display: grid;
  gap: 8px;
}
.block textarea {
  min-height: 70px;
}
.between small {
  margin-right: auto;
}
.between input,
.between select {
  width: 42%;
  flex: none;
}
.slider {
  display: grid;
  grid-template-columns: 72px minmax(0, 1fr) 76px;
  align-items: center;
  gap: 14px;
}
.slider input[type='range'] {
  width: 100%;
  min-width: 0;
  margin: 0;
}
.slider input[type='number'],
.between input {
  padding: 6px 8px;
  font-variant-numeric: tabular-nums;
  text-align: right;
}
.options {
  flex-wrap: wrap;
  gap: 7px;
  margin-top: 7px;
}
.options button {
  padding: 5px 10px;
  border-radius: 8px;
  background: var(--soft);
}
.preset {
  display: flex;
  align-items: center;
  max-width: 100%;
  background: var(--soft);
  border-radius: 8px;
}
.preset button:first-child {
  overflow-wrap: anywhere;
  white-space: normal;
}
.preset .icon {
  width: 26px;
  height: 26px;
}
.save-as {
  margin-top: 9px;
}
.services {
  padding: 12px;
  border-radius: 10px;
  background: var(--soft);
  gap: 10px;
}
.reset {
  margin-right: auto;
}
</style>
