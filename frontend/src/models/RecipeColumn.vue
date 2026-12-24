<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { Braces, CopyPlus, Plus, Trash2 } from 'lucide-vue-next'
import CatalogDialog from './CatalogDialog.vue'
import RecipeJson from './RecipeJson.vue'
import {
  clone,
  columnDefaults,
  columnKinds,
  fieldList,
  isMap,
  samplerNames,
  samplerParams,
  uniqueName,
  type Column,
  type RecipePayload,
} from './recipe'

const props = defineProps<{ payload: RecipePayload; index: number; input?: string }>()
const emit = defineEmits<{ close: []; save: [column: Column]; remove: []; duplicate: [column: Column] }>()
const recipe = props.payload.recipe
const existing = recipe.columns[props.index]
const names = [
  ...(props.payload.ui.seed_columns || []),
  ...recipe.columns.filter((_, i) => i !== props.index).map((c) => c.name),
]
const used = [...names, ...recipe.model_configs.map((m) => m.alias), ...recipe.processors.map((m) => m.name)]
const generatedName = (type: string) => uniqueName(type.replace('llm-', '').replaceAll('-', '_'), used)
const defaultType = props.input ? 'expression' : 'sampler'
const draft = ref<Column>(clone(existing || columnDefaults(defaultType, generatedName(defaultType), props.input)))
const raw = ref(false)
const json = ref<Record<string, any>>({})
const error = ref('')
const prompt = ref<HTMLTextAreaElement>()
const form = ref<HTMLFormElement>()
const type = computed(() => draft.value.column_type)
const subtype = computed(() => draft.value.sampler_type)
const p = computed(() => draft.value.params)
const llm = computed(() => type.value.startsWith('llm-'))
const hasPrompt = computed(() => llm.value || type.value === 'image')
const needsModel = computed(() => hasPrompt.value || type.value === 'embedding')
const sql = ['sql:ansi', 'sql:postgres', 'sql:sqlite', 'sql:mysql', 'sql:tsql', 'sql:bigquery']
const langs = [
  'python',
  'javascript',
  'typescript',
  'rust',
  'go',
  'bash',
  'c',
  'cpp',
  'java',
  'kotlin',
  'swift',
  'ruby',
  'scala',
  'cobol',
  'csharp',
  ...sql,
]
const numeric: Record<string, string> = {
  low: '下限',
  high: '上限',
  decimal_places: '小数位数',
  mean: '均值',
  stddev: '标准差',
  n: '试验次数',
  p: '成功概率',
  dt_min: '最短间隔',
  dt_max: '最长间隔',
}
const numericKeys = computed(() => Object.keys(numeric).filter((k) => k in (p.value || {})))
const expression = computed({
  get: () => (type.value === 'expression' ? draft.value.expr : draft.value.prompt),
  set: (s: string) => {
    draft.value[type.value === 'expression' ? 'expr' : 'prompt'] = s
  },
})
const hasKnown = computed(
  () =>
    isMap(draft.value) &&
    typeof type.value === 'string' &&
    Object.hasOwn(columnKinds, type.value) &&
    (type.value !== 'sampler' || isMap(p.value)) &&
    (type.value !== 'validation' || (draft.value.validator_type === 'code' && isMap(draft.value.validator_params)))
)
function kind(value: string) {
  const name =
    !existing && draft.value.name === generatedName(type.value) ? generatedName(value) : draft.value.name
  const model = draft.value.model_alias || recipe.model_configs[0]?.alias || 'generator'
  const input = props.input || (['validation', 'embedding'].includes(value) ? names.at(-1) : '')
  draft.value = { ...columnDefaults(value, name, input, model), drop: draft.value.drop }
  error.value = ''
}
function sampler(value: string) {
  draft.value.sampler_type = value
  draft.value.params = samplerParams(value, props.input || names.at(-1))
  delete draft.value.conditional_params
}
async function insert(name: string) {
  const text = expression.value || ''
  const el = prompt.value
  const start = el?.selectionStart ?? text.length,
    end = el?.selectionEnd ?? start
  const snippet = '{{ ' + name + ' }}'
  expression.value = text.slice(0, start) + snippet + text.slice(end)
  await nextTick()
  el?.focus()
  el?.setSelectionRange(start + snippet.length, start + snippet.length)
}
function switchEditor() {
  if (raw.value) {
    if (!form.value?.reportValidity() || !valid(json.value)) return
    draft.value = clone(json.value as Column)
    if (!hasKnown.value) {
      error.value = '此类型使用 JSON 编辑。'
      return
    }
  } else json.value = clone(draft.value)
  raw.value = !raw.value
  error.value = ''
}
if (!hasKnown.value) switchEditor()
function valid(obj: Record<string, any>) {
  if (
    typeof obj.name !== 'string' ||
    !obj.name.trim() ||
    typeof obj.column_type !== 'string' ||
    !obj.column_type.trim()
  ) {
    error.value = '请填写列名与列类型。'
    return false
  }
  return true
}
function apply(duplicate = false) {
  const result = clone(raw.value ? json.value : draft.value) as Column
  if (!form.value?.reportValidity() || !valid(result)) return
  result.name = result.name.trim()
  if (!duplicate && existing?.name !== result.name && uniqueName(result.name, used) !== result.name) {
    error.value = '列名已占用。请使用其他名称。'
    return
  }
  if (!duplicate && existing?.name !== result.name && !/^[\p{L}_][\p{L}\p{N}_]*$/u.test(result.name)) {
    error.value = '为便于模板引用，列名请以字母、汉字或下划线开头，并仅含这些字符和数字。'
    return
  }
  if (
    result.sampler_type === 'category' &&
    (!Array.isArray(result.params?.values) ||
      !result.params.values.length ||
      (result.params.weights && result.params.weights.length !== result.params.values.length))
  ) {
    error.value = '请填写分类选项。使用权重时，每项都要有对应的数值。'
    return
  }
  if (result.tool_alias === '') delete result.tool_alias
  if (result.system_prompt === '') delete result.system_prompt
  if (duplicate) emit('duplicate', result)
  else emit('save', result)
}
</script>
<template>
  <CatalogDialog
    :title="existing ? '编辑列 · ' + existing.name : '添加生成列'"
    :width="670"
    @close="emit('close')"
  >
    <template #header>
      <button class="secondary" @click="switchEditor">
        <Braces :size="14" />
        {{ raw ? '表单' : 'JSON' }}
      </button>
    </template>
    <form ref="form" @submit.prevent="apply()">
      <RecipeJson v-if="raw" v-model="json" :rows="18" />
      <div v-else class="fields">
        <label class="field">
          列名
          <input required v-model="draft.name" placeholder="instruction" spellcheck="false" />
        </label>
        <label class="field">
          生成方式
          <select :value="type" @change="kind(($event.target as HTMLSelectElement).value)">
            <option v-for="(label, k) in columnKinds" :value="k" :key="k">{{ label }}</option>
          </select>
        </label>
        <template v-if="type === 'sampler'">
          <label class="field">
            分布
            <select :value="subtype" @change="sampler(($event.target as HTMLSelectElement).value)">
              <option v-for="(label, k) in samplerNames" :key="k" :value="k">{{ label }}</option>
              <option v-if="!Object.hasOwn(samplerNames, subtype)" :value="subtype">{{ subtype }}</option>
            </select>
          </label>
          <template v-if="subtype === 'category' && Array.isArray(p.values)">
            <label class="field">
              权重（可选）
              <input
                :value="p.weights?.join?.(', ')"
                placeholder="0.2, 0.5, 0.3"
                @change="
                  p.weights = ($event.target as HTMLInputElement).value.trim()
                    ? fieldList(($event.target as HTMLInputElement).value).map(Number)
                    : undefined
                "
              />
            </label>
            <label class="field wide">
              分类选项，每行一个
              <textarea
                rows="5"
                required
                :value="p.values.join('\n')"
                @change="
                  p.values = ($event.target as HTMLTextAreaElement).value
                    .split('\n')
                    .map((x) => x.trim())
                    .filter(Boolean)
                "
              />
              <span class="hint">如需数字选项，请在 JSON 模式中输入数字。</span>
            </label>
          </template>
          <template v-else-if="subtype === 'uuid'">
            <label class="field">
              编号前缀
              <input v-model="p.prefix" placeholder="case_" />
            </label>
            <label class="check">
              <input type="checkbox" v-model="p.short_form" />
              短编号
            </label>
            <label class="check">
              <input type="checkbox" v-model="p.uppercase" />
              字母大写
            </label>
          </template>
          <template v-else-if="subtype === 'datetime' || subtype === 'timedelta'">
            <label class="field">
              单位
              <select v-model="p.unit">
                <option v-if="subtype === 'datetime'" value="Y">年</option>
                <option v-if="subtype === 'datetime'" value="M">月</option>
                <option value="D">日</option>
                <option value="h">小时</option>
                <option value="m">分钟</option>
                <option value="s">秒</option>
              </select>
            </label>
            <template v-if="subtype === 'datetime'">
              <label class="field">
                最早时间
                <input required v-model="p.start" />
              </label>
              <label class="field">
                最晚时间
                <input required v-model="p.end" />
              </label>
            </template>
            <label v-else class="field wide">
              参考列
              <select required v-model="p.reference_column_name">
                <option v-for="n in names" :key="n">{{ n }}</option>
              </select>
            </label>
          </template>
          <template v-else-if="subtype === 'subcategory'">
            <label class="field">
              父分类
              <select required v-model="p.category">
                <option v-for="n in names" :key="n">{{ n }}</option>
              </select>
            </label>
            <RecipeJson class="wide" label="各分类下的选项" v-model="p.values" />
          </template>
          <template v-else-if="['bernoulli_mixture', 'scipy'].includes(subtype)">
            <label class="field">
              分布名称
              <input required v-model="p.dist_name" />
            </label>
            <RecipeJson class="wide" label="分布参数" v-model="p.dist_params" :rows="4" />
          </template>
          <RecipeJson v-else-if="!numericKeys.length" class="wide" label="采样参数" v-model="draft.params" />
          <label class="field" v-for="k in numericKeys" :key="k">
            {{ numeric[k] }}
            <input
              required
              type="number"
              :min="['p', 'decimal_places', 'n', 'stddev'].includes(k) ? 0 : undefined"
              :max="k === 'p' ? 1 : undefined"
              :step="['decimal_places', 'n', 'dt_min', 'dt_max'].includes(k) ? 1 : 'any'"
              v-model.number="p[k]"
            />
          </label>
        </template>
        <template v-if="needsModel">
          <label class="field">
            模型别名
            <input required list="model-aliases" v-model="draft.model_alias" />
            <datalist id="model-aliases">
              <option v-for="m in recipe.model_configs" :key="m.alias" :value="m.alias" />
            </datalist>
          </label>
          <label v-if="type === 'llm-code'" class="field">
            编程语言
            <select v-model="draft.code_lang">
              <option v-for="k in langs" :key="k">{{ k }}</option>
            </select>
          </label>
          <p v-if="!recipe.model_configs.some((m) => m.alias === draft.model_alias)" class="hint wide">
            保存列后，在「模型与工具」中配置此别名。
          </p>
        </template>
        <label v-if="type === 'expression'" class="field">
          结果类型
          <select v-model="draft.dtype">
            <option value="str">文本</option>
            <option value="int">整数</option>
            <option value="float">浮点数</option>
            <option value="bool">布尔值</option>
          </select>
        </label>
        <template v-if="hasPrompt || type === 'expression'">
          <label class="field wide">
            {{ hasPrompt ? '提示词' : 'Jinja 表达式' }}
            <textarea
              ref="prompt"
              required
              rows="5"
              v-model="expression"
              placeholder="用 {{ 变量名 }} 引用数据集或其他生成列"
              spellcheck="false"
            />
          </label>
          <div v-if="names.length" class="wide wrap-row tokens">
            <span class="hint">插入引用</span>
            <button v-for="n in names" :key="n" type="button" class="pill positive" @click="insert(n)">
              <Plus :size="12" />
              {{ n }}
            </button>
          </div>
        </template>
        <RecipeJson
          v-if="type === 'llm-structured'"
          label="输出结构 · JSON Schema"
          class="wide"
          v-model="draft.output_format"
        />
        <RecipeJson v-if="type === 'llm-judge'" label="评分标准" class="wide" v-model="draft.scores" />
        <label v-if="type === 'embedding'" class="field">
          输入列
          <select required v-model="draft.target_column">
            <option v-for="n in names" :key="n">{{ n }}</option>
          </select>
        </label>
        <template v-if="type === 'validation'">
          <label class="field">
            语言
            <select v-model="draft.validator_params.code_lang">
              <option v-for="n in ['python', ...sql]" :key="n">{{ n }}</option>
            </select>
          </label>
          <label class="field">
            每批行数
            <input type="number" required min="1" v-model.number="draft.batch_size" />
          </label>
          <div class="field wide">
            待校验列
            <div class="wrap-row">
              <label class="check" v-for="n in names" :key="n">
                <input type="checkbox" :value="n" v-model="draft.target_columns" />
                {{ n }}
              </label>
              <span v-if="!names.length" class="hint">先创建代码列，再选择待校验列。</span>
            </div>
          </div>
        </template>
        <details v-if="hasPrompt" class="wide">
          <summary>{{ llm ? '系统提示词、工具与追踪' : '参考图像' }}</summary>
          <div class="fields">
            <template v-if="llm">
              <label class="field wide">
                系统提示词
                <textarea v-model="draft.system_prompt" rows="3" />
              </label>
              <label class="field">
                保留对话记录
                <select v-model="draft.with_trace">
                  <option value="none">关闭</option>
                  <option value="last_message">最后一条</option>
                  <option value="all_messages">全部消息</option>
                </select>
              </label>
              <label class="field">
                工具集
                <select
                  :value="draft.tool_alias || ''"
                  @change="draft.tool_alias = ($event.target as HTMLSelectElement).value"
                >
                  <option value="">不使用</option>
                  <option v-for="t in recipe.tool_configs" :key="t.tool_alias">{{ t.tool_alias }}</option>
                </select>
              </label>
              <label class="check wide">
                <input type="checkbox" v-model="draft.extract_reasoning_content" />
                提取推理内容
              </label>
            </template>
            <label class="field wide">
              图像列（逗号分隔）
              <input
                :value="draft.multi_modal_context?.map?.((x: any) => x.column_name).join(', ')"
                @change="
                  draft.multi_modal_context = fieldList(($event.target as HTMLInputElement).value).map(
                    (column_name) => ({ modality: 'image', column_name })
                  )
                "
              />
            </label>
          </div>
        </details>
        <label class="check wide">
          <input type="checkbox" v-model="draft.drop" />
          只作中间变量，从最终数据中移除此列
        </label>
      </div>
      <p v-if="error" class="error-box">{{ error }}</p>
    </form>
    <template #footer>
      <button v-if="existing" class="danger" @click="emit('remove')">
        <Trash2 :size="15" />
        删除
      </button>
      <button v-if="existing" @click="apply(true)">
        <CopyPlus :size="15" />
        另建副本
      </button>
      <span class="push" />
      <button @click="emit('close')">取消</button>
      <button class="primary" @click="apply()">{{ existing ? '应用更改' : '添加到配方' }}</button>
    </template>
  </CatalogDialog>
</template>
<style scoped>
.tokens {
  max-height: 110px;
  overflow: auto;
  gap: 6px;
}
.tokens button:hover {
  box-shadow: inset 0 0 0 1px var(--accent);
}
.error-box {
  margin: 14px 0 0;
}
textarea {
  resize: vertical;
  line-height: 1.55;
}
</style>
