<script setup lang="ts">
import { computed, ref } from 'vue'
import { Check, Database, ListRestart, Plus, Trash2 } from 'lucide-vue-next'
import { studioConnected, api, confirmAction, navigate, notify } from '../api'
import { defaults, restoreSettings, threadSettings, type ChatSettings } from './protocol'
import ChatSources from './ChatSources.vue'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'

const { chat } = defineProps<{ chat: Chat }>()
const s = ref<ChatSettings>(JSON.parse(JSON.stringify(chat.settings)))
const tab = ref<'params' | 'tools' | 'extra'>(chat.settingsTab)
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
  const { temperature, topP, topK, minP, repetitionPenalty, presencePenalty, maxTokens, systemPrompt, seed } =
    s.value
  return { temperature, topP, topK, minP, repetitionPenalty, presencePenalty, maxTokens, systemPrompt, seed }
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
  const merged = restoreSettings(s.value, params)
  if (params.maxTokens != null) merged.maxTokens = params.maxTokens
  s.value = merged
}
async function save() {
  const value = s.value
  const bad = sliders.find((k) => !Number.isFinite(value[k.key]) || value[k.key] < k.min || value[k.key] > k.max)
  if (bad) {
    tab.value = 'params'
    notify('请检查' + bad.name + '的取值范围。', 'error')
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
    if (chatDefaults.value) {
      await api('/api/chat/settings', { inferenceParams: sample() }, 'PUT')
      chat.preset = Object.assign(defaults(), sample())
    }
    for (const lane of chat.lanes) {
      if (lane.thread) await chat.patchThread(lane.thread.id, { settingsPatch: threadSettings(value) })
    }
    chat.settings = value
    chat.close()
  } catch (e) {
    chat.report(e)
  } finally {
    working.value = false
  }
}
function go(page: string) {
  chat.close()
  navigate(page)
}
</script>
<template>
  <Dialog title="推理参数" :width="442" drawer @close="chat.close">
    <div class="tabs row">
      <button :disabled="working" :class="{ selected: tab === 'params' }" @click="tab = 'params'">生成</button>
      <button :disabled="working" :class="{ selected: tab === 'tools' }" @click="tab = 'tools'">工具与检索</button>
      <button :disabled="working" :class="{ selected: tab === 'extra' }" @click="tab = 'extra'">高级</button>
    </div>
    <form id="chat-settings" class="form stack" @submit.prevent="save">
      <template v-if="tab === 'params'">
        <section>
          <div class="between">
            <h3>预设</h3>
            <button type="button" @click="addPreset = !addPreset">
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
              maxlength="128"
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
          <span>{{ item.name }}</span>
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
        <label class="row">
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
            {{ studioConnected() ? '搜索和读取网页' : '联网搜索（需在连接器设置 SearXNG）' }}
          </label>
          <label class="row">
            <input v-model="s.codeToolsEnabled" type="checkbox" />
            Python、终端与文件编辑（需 Studio）
          </label>
          <label class="between">
            调用前确认
            <select v-model="s.permissionMode">
              <option value="ask">逐次询问</option>
              <option value="auto">高风险时询问</option>
            </select>
          </label>
          <p class="hint">{{ studioConnected() ? '工具在运行环境中执行。可用工具和沙箱取决于服务端设置。' : '本机工具需支持函数调用的 GGUF 或兼容的外部模型。搜索和检索逐次询问。仅在选择高风险时询问且 MCP 工具已设为始终允许时跳过确认。' }}</p>
          <label class="row">
            <input v-model="s.mcpEnabledForChat" type="checkbox" />
            使用 MCP 连接器
          </label>
          <div v-if="s.mcpEnabledForChat" class="services stack">
            <label v-for="svc in chat.mcp" :key="svc.id" class="row">
              <input v-model="s.mcpChatServerIds" type="checkbox" :value="svc.id" />
              {{ svc.display_name }}
            </label>
            <button type="button" class="secondary" @click="go('connectors')">管理连接器</button>
          </div>
          <label class="between">
            工具调用上限
            <input v-model.number="s.toolLimit" type="number" required min="0" step="1" />
          </label>
          <label class="between">
            超时时间（秒）
            <input v-model.number="s.toolTimeout" type="number" required min="1" step="1" />
          </label>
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
      <button class="secondary" @click="chat.close()">取消</button>
      <button class="primary" form="chat-settings" :disabled="working || chat.busy">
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
