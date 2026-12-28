<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { RefreshCw, Minimize2 } from 'lucide-vue-next'
import { navigate, notify } from '../api'
import { label, diagnostic } from '../words'
import Dialog from './Dialog.vue'
import type { Chat, CompressionScope } from './useChat'
const { chat } = defineProps<{ chat: Chat }>()
const data = ref<Awaited<ReturnType<Chat['inspectContext']>>>()
const latest = computed(() => chat.turns[0].at(-1))
const working = ref(false),
  error = ref(''),
  modelSummary = ref(false),
  budget = ref(1024)
const auto = ref(chat.settings.autoCompact)
const percent = ref(chat.settings.compactPercent)
const remember = ref(!chat.settings.memoryDisabled)
const scope = ref<CompressionScope>('thread')
const lastStats = computed(
  () =>
    chat.turns[0]
      .slice()
      .reverse()
      .find((m) => m.metadata?.bq?.input)?.metadata?.bq
)
const compactions = computed(() => chat.turns[0].filter((m) => m.metadata?.compaction).length)
const valid = computed(() => Number.isInteger(percent.value) && percent.value >= 40 && percent.value <= 98)
const allowed = computed(() => chat.idle && !working.value && !chat.temporary && !chat.compare)
const threshold = computed(() =>
  data.value?.window && auto.value && valid.value ? Math.ceil((data.value.window * percent.value) / 100) : 0
)
const remaining = computed(() =>
  Math.max(0, threshold.value - (data.value?.tokens || 0) - (data.value?.reserved || 0))
)
const changed = computed(
  () =>
    scope.value !== 'thread' ||
    auto.value !== chat.settings.autoCompact ||
    percent.value !== chat.settings.compactPercent ||
    remember.value === chat.settings.memoryDisabled
)
const groups = [
  ['system', '系统提示与项目指令', '#5495c4'],
  ['memory', '记忆和日期', '#8d75b8'],
  ['skills', '技能', '#b77d49'],
  ['mcp', 'MCP 连接器', '#bb6079'],
  ['tools', '其他工具', '#9c9b58'],
  ['messages', '消息及附件', '#329889'],
]
const total = computed(() =>
  data.value
    ? Math.max(
        1,
        Object.values(data.value.groups).reduce((a, b) => a + b, 0)
      )
    : 1
)
const ready = computed(
  () => !chat.busy && !working.value && !chat.temporary && !chat.compare && chat.turns[0].length >= 2
)
async function refresh() {
  working.value = true
  error.value = ''
  try {
    data.value = await chat.inspectContext()
  } catch (e) {
    error.value = String(e)
  } finally {
    working.value = false
  }
}
function inherit() {
  if (scope.value === 'inherit') {
    auto.value = chat.compressionDefault.autoCompact
    percent.value = chat.compressionDefault.compactPercent
  }
}
async function save() {
  if (!valid.value || !allowed.value || !changed.value) return
  error.value = ''
  try {
    if (
      await chat.saveContext(
        scope.value,
        { autoCompact: auto.value, compactPercent: percent.value },
        !remember.value
      )
    ) {
      scope.value = 'thread'
      notify('已更新上下文设置')
      await refresh()
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}
async function compact() {
  if (!latest.value || !ready.value) return
  try {
    await chat.summarize(latest.value, modelSummary.value, budget.value)
    await refresh()
  } catch (e) {
    error.value = String(e)
  }
}
onMounted(refresh)
</script>
<template>
  <Dialog title="上下文用量与压缩" drawer :width="462" @close="chat.close">
    <div class="inspect">
      <div class="heading">
        <div>
          <strong>{{ data?.tokens.toLocaleString() || '—' }}</strong>
          / {{ data?.window ? data.window.toLocaleString() : '容量未知' }} 词元
        </div>
        <button class="icon" title="重新统计" :disabled="working" @click="refresh">
          <RefreshCw :size="16" :class="{ spin: working }" />
        </button>
      </div>
      <div v-if="error" class="error">{{ error }}</div>
      <template v-if="data">
        <div class="bar">
          <i
            v-for="[key, name, color] in groups"
            :key="key"
            :title="label(name)"
            :style="{ background: color, width: (100 * data.groups[key]) / total + '%' }"
          />
        </div>
        <small>
          {{
            data.measured
              ? '本机模型统计对话词元。各项占用和工具定义为估算。'
              : data.external
                ? '按文字和附件估算，未向外部模型提交计数请求。'
                : '按文字和附件估算。加载模型后可重新统计。'
          }}
        </small>
        <div v-for="[key, name, color] in groups" :key="key" class="line">
          <i :style="{ background: color }" />
          {{ label(name) }}
          <b>约 {{ data.groups[key].toLocaleString() }}</b>
        </div>
        <div class="line">
          预留回复
          <b>{{ data.reserved.toLocaleString() }}</b>
        </div>
        <div v-if="data.window" class="line">
          剩余可用
          <b>{{ data.available.toLocaleString() }}</b>
        </div>
        <small v-if="data.warning" class="error">{{ diagnostic(data.warning) }}</small>
        <div v-if="data.window" class="line">
          窗口用量
          <b>{{ ((100 * data.tokens) / data.window).toFixed(1) }}%</b>
        </div>
        <details v-if="lastStats || compactions">
          <summary>最近一次生成与压缩</summary>
          <div v-if="lastStats?.input" class="line">
            输入词元
            <b>{{ lastStats.input.toLocaleString() }}</b>
          </div>
          <div v-if="lastStats?.tokens != null" class="line">
            回复词元
            <b>{{ lastStats.tokens.toLocaleString() }}</b>
          </div>
          <div v-if="lastStats?.cached != null" class="line">
            命中缓存
            <b>{{ lastStats.cached.toLocaleString() }}</b>
          </div>
          <div class="line">
            当前分支的摘要数
            <b>{{ compactions }}</b>
          </div>
        </details>
        <details v-if="data.tools.length">
          <summary>工具列表 · {{ data.tools.length }}</summary>
          <div v-for="item in data.tools" :key="item.name" class="line">
            {{ item.name }}
            <b>约 {{ item.tokens }}</b>
          </div>
        </details>
        <details v-if="data.deferred?.length">
          <summary>延后加载的 MCP 工具 · {{ data.deferred.length }}</summary>
          <small>
            {{ new Set(data.deferred.map((t) => t.connector)).size }} 个连接器 · 仅加载匹配的工具定义后计入用量
          </small>
          <div v-for="item in data.deferred" :key="item.connector + item.name" class="line">
            {{ item.name }}
            <b>约 {{ item.tokens }}</b>
          </div>
        </details>
        <details v-if="data.prompt">
          <summary>查看系统提示与记忆</summary>
          <pre>{{ data.prompt }}</pre>
        </details>
        <hr />
        <label>
          <h3>此对话的记忆</h3>
          <input
            v-if="data.memory.mode !== 'off' && data.memory.state !== 'unavailable' && !chat.temporary"
            v-model="remember"
            type="checkbox"
            aria-label="使用此对话的记忆"
            :disabled="!allowed"
          />
        </label>
        <small v-if="data.memory.state === 'temporary'">临时对话不读取或保存记忆。</small>
        <small v-else-if="data.memory.mode === 'off'">当前项目已关闭记忆。</small>
        <small v-else-if="data.memory.state === 'paused'">此对话已暂停记忆。</small>
        <small v-else-if="data.memory.state === 'disabled'">尚未在设置中启用记忆。</small>
        <small v-else-if="data.memory.state === 'unavailable'">无法读取对话或项目的记忆范围。</small>
        <small v-else-if="!data.memory.entries.length">当前没有可用的记忆。</small>
        <small v-if="data.memory.mode === 'project_only'">此项目仅使用项目记忆。</small>
        <small v-if="data.memory.local_only">已排除未允许分享给外部模型的记忆。</small>
        <details v-if="data.memory.entries.length" class="facts">
          <summary>已保存的记忆 · {{ data.memory.entries.length }}</summary>
          <small>
            从此对话保存 {{ data.memory.saved_here }} 条 · 因上下文限制省略 {{ data.memory.omitted }} 条
          </small>
          <div v-for="(entry, index) in data.memory.entries" :key="index" :class="{ omitted: entry.omitted }">
            <b>
              {{ entry.scope === 'project' ? '项目' : '个人' }} ·
              {{ entry.kind === 'nickname' ? '称呼' : entry.kind === 'notes' ? '自定义记忆' : entry.key }}
            </b>
            <small v-if="entry.saved_here">从此对话保存</small>
            <small v-if="entry.omitted">本轮省略</small>
            <p>{{ entry.value }}</p>
          </div>
        </details>
        <button
          class="secondary"
          @click="
            () => {
              chat.close()
              navigate('settings', { tab: 'memory' })
            }
          "
        >
          管理个人与项目记忆
        </button>
        <template v-if="!chat.temporary && !chat.compare">
          <hr />
          <label>
            <h3>自动压缩长对话</h3>
            <input
              v-model="auto"
              type="checkbox"
              aria-label="启用自动压缩"
              :disabled="!allowed || scope === 'inherit'"
            />
          </label>
          <label v-if="auto">
            自动压缩阈值（%）
            <input
              type="number"
              v-model.number="percent"
              min="40"
              max="98"
              :disabled="!allowed || scope === 'inherit'"
              aria-label="自动压缩阈值（%）"
            />
          </label>
          <small v-if="auto">数值越小，越早压缩旧消息。保留最近两条消息，至少有六条历史消息时才会触发。</small>
          <small v-if="threshold">
            阈值 {{ threshold.toLocaleString() }} 词元 · 距阈值约
            {{ remaining.toLocaleString() }} 词元（含预留回复）
          </small>
          <label>
            自动压缩应用范围
            <select v-model="scope" @change="inherit" :disabled="!allowed" aria-label="自动压缩应用范围">
              <option value="thread">仅此对话</option>
              <option value="model">同时设为此模型的默认值</option>
              <option v-if="chat.compressionDefault.pinned" value="inherit">移除此模型的默认值</option>
            </select>
          </label>
          <small v-if="chat.compressionDefault.pinned">已为此模型单独设置自动压缩。</small>
          <button class="secondary" @click="save" :disabled="!allowed || !valid || !changed">
            保存上下文设置
          </button>
        </template>
        <hr />
        <h3>压缩当前分支</h3>
        <small>原消息仍保存在对话中。后续请求使用摘要代替此前历史，展开时间线中的摘要可撤销。</small>
        <small v-if="!ready">
          {{
            chat.temporary ? '临时对话不保存摘要。' : chat.compare ? '请先退出双模型对比。' : '请先完成一轮回复。'
          }}
        </small>
        <label v-if="ready && !data.external && chat.models.loaded(chat.primary.model)">
          <input v-model="modelSummary" type="checkbox" />
          使用当前本机模型生成摘要
        </label>
        <label v-if="ready">
          摘要字数上限
          <input type="number" v-model.number="budget" min="128" max="4096" />
        </label>
        <button class="primary" :disabled="!ready || budget < 128 || budget > 4096" @click="compact">
          <Minimize2 :size="15" />
          {{ chat.contextBusy ? '正在压缩…' : modelSummary ? '生成模型摘要' : '本机提取要点' }}
        </button>
      </template>
    </div>
  </Dialog>
</template>
<style scoped>
.inspect {
  display: grid;
  gap: 12px;
  font-size: 13px;
  min-width: 0;
}
.heading,
.line,
label,
.bar {
  display: flex;
  align-items: center;
  gap: 8px;
}
.heading,
label {
  justify-content: space-between;
}
strong {
  font-size: 24px;
}
.line b {
  margin-left: auto;
  font-variant-numeric: tabular-nums;
}
.line i {
  width: 9px;
  height: 9px;
  border-radius: 3px;
}
.bar {
  height: 10px;
  border-radius: 6px;
  overflow: hidden;
  gap: 0;
  background: var(--soft);
}
.bar i {
  height: 100%;
}
small {
  color: var(--muted);
  font-size: 12px;
  line-height: 1.6;
}
details {
  overflow-wrap: anywhere;
}
summary {
  cursor: pointer;
}
pre {
  white-space: pre-wrap;
  background: var(--soft);
  padding: 10px;
  border-radius: 8px;
  max-height: 220px;
  overflow: auto;
}
hr {
  border: 0;
  border-top: 1px solid var(--border);
  width: 100%;
}
input[type='number'] {
  width: 100px;
}
h3 {
  margin: 0;
}
.facts div {
  border-bottom: 1px solid var(--border);
  padding: 8px 0;
}
.facts small {
  display: block;
  margin-top: 3px;
}
.facts p {
  white-space: pre-wrap;
  margin: 5px 0;
  user-select: text;
}
.facts .omitted {
  color: var(--muted);
}
select {
  max-width: 62%;
}
</style>
