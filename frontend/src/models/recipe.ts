import { label as translateUI } from '../words.ts'
// Data Designer supports provider-specific and plugin-specific fields. Keep them
// through edits even when a particular control is absent from the form.
export type Config = Record<string, any>
export interface Column extends Config {
  column_type: string
  name: string
  drop?: boolean
}
export interface Processor extends Config {
  processor_type: string
  name: string
}
export interface Recipe extends Config {
  columns: Column[]
  processors: Processor[]
  model_configs: Config[]
  model_providers: Config[]
  mcp_providers: Config[]
  tool_configs: Config[]
  seed_config?: Config
}
export interface Point {
  x: number
  y: number
}
export interface RecipeUI extends Config {
  nodes: (Point & { id: string; width?: number; [key: string]: unknown })[]
  edges: Config[]
  seed_columns?: string[]
}
export interface RecipePayload extends Config {
  recipe: Recipe
  run: Config & { rows: number }
  ui: RecipeUI
}
export interface RecipeRecord {
  id: string
  name: string
  createdAt: number
  updatedAt: number
  payload: RecipePayload
  learningRecipeId?: string
  learningRecipeTitle?: string
}
export interface RecipeProblem {
  message: string
  path?: string
  code?: string
}
export const prefix = '/api/data-recipe'
export function uniqueID() {
  return (
    crypto.randomUUID?.() ||
    Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) => n.toString(16).padStart(2, '0')).join('')
  )
}
export function clone<T>(o: T): T {
  return JSON.parse(JSON.stringify(o))
}
export function isMap(o: unknown): o is Config {
  return o != null && typeof o === 'object' && !Array.isArray(o)
}
export function fieldList(s: string) {
  return s
    .split(/[\n,，]+/)
    .map((i) => i.trim())
    .filter(Boolean)
}
export function uniqueName(base: string, names: string[]) {
  const reserved = new Set(['seed', '__proto__', 'constructor', 'prototype', ...names])
  let name = base,
    i = 2
  while (reserved.has(name)) name = base + '_' + i++
  return name
}
export function newRecord(name: string, payload: RecipePayload): RecipeRecord {
  return { id: uniqueID(), name, payload, updatedAt: 0, createdAt: Date.now() }
}

export const columnKinds: Record<string, string> = {
  sampler: '随机采样',
  expression: '表达式',
  'llm-text': '文本生成',
  'llm-structured': '结构化提取',
  'llm-code': '代码生成',
  'llm-judge': '模型评分',
  validation: '内容校验',
  embedding: '向量嵌入',
  image: '图像生成',
}
export const samplerNames: Record<string, string> = {
  category: '分类',
  subcategory: '子分类',
  uuid: '唯一编号',
  uniform: '均匀分布',
  gaussian: '正态分布',
  datetime: '日期时间',
  timedelta: '时间间隔',
  poisson: '泊松分布',
  bernoulli: '伯努利分布',
  binomial: '二项分布',
  bernoulli_mixture: '伯努利混合分布',
  scipy: 'SciPy 分布',
  person_from_faker: '虚构人物',
  person: '人口统计',
}
export function samplerParams(type: string, input = ''): Config {
  const defaults: Record<string, Config> = {
    category: { values: ['初学', '进阶', '专家'] },
    subcategory: { category: input, values: { 初学: ['入门', '练习'], 进阶: ['案例'], 专家: ['实战'] } },
    uuid: { short_form: false, uppercase: false },
    uniform: { low: 0, high: 100, decimal_places: 0 },
    gaussian: { mean: 0, stddev: 1, decimal_places: 2 },
    datetime: { start: '2026-01-01', end: '2026-12-31', unit: 'D' },
    timedelta: { reference_column_name: input, dt_min: 1, dt_max: 7, unit: 'D' },
    poisson: { mean: 2 },
    bernoulli: { p: 0.5 },
    binomial: { n: 10, p: 0.5 },
    bernoulli_mixture: { p: 0.5, dist_name: 'norm', dist_params: {} },
    scipy: { dist_name: 'norm', dist_params: {} },
    person_from_faker: {},
    person: {},
  }
  return defaults[type] || {}
}
export function columnDefaults(type: string, name: string, input = '', model = 'generator'): Column {
  const column: Column = { name, column_type: type, drop: false }
  const variable = input ? '{{ ' + input + ' }}' : ''
  if (type === 'sampler') return { ...column, sampler_type: 'category', params: samplerParams('category') }
  if (type === 'expression') return { ...column, expr: variable, dtype: 'str' }
  if (type === 'validation')
    return {
      ...column,
      validator_type: 'code',
      validator_params: { code_lang: 'python' },
      target_columns: input ? [input] : [],
      batch_size: 10,
    }
  column.model_alias = model
  if (type === 'embedding') return { ...column, target_column: input }
  column.prompt = variable
  if (type === 'llm-code') column.code_lang = 'python'
  if (type === 'llm-structured')
    column.output_format = {
      type: 'object',
      properties: { summary: { type: 'string' } },
      required: ['summary'],
      additionalProperties: false,
    }
  if (type === 'llm-judge')
    column.scores = [
      {
        name: 'quality',
        description: '判断回答是否准确并切合问题。',
        options: { '1': '答非所问', '2': '部分正确', '3': '正确且完整' },
      },
    ]
  return column
}

export const templates = [
  { id: 'dialog', name: '问答数据', desc: '按主题和受众生成问题，再由本地模型作答。', tag: '本地模型' },
  { id: 'math', name: '口算练习', desc: '采样两个整数，拼接成问题并计算正确答案。', tag: '离线可运行' },
  { id: 'summary', name: '摘要提取', desc: '上传文档后，先分段再按 JSON 结构提取摘要。', tag: '需要文档' },
  { id: 'code', name: '编程练习', desc: '构造 Python 题目，生成示例代码并校验语法。', tag: '本地模型' },
  { id: 'grade', name: '回答评分', desc: '生成科普问答，按自定义等级评估内容质量。', tag: '本地模型' },
  { id: 'sample', name: '分层抽样', desc: '生成带日期、类型和唯一编号的模拟工单。', tag: '离线可运行' },
]
export function providerDefaults(name = 'local'): Config {
  return { name, provider_type: 'openai', is_local: true, endpoint: '' }
}
export function modelDefaults(provider = 'local', alias = 'generator'): Config {
  return {
    alias,
    provider,
    model: 'local',
    inference_parameters: { temperature: 0.6, top_p: 0.9, max_tokens: 768, max_parallel_requests: 1 },
  }
}
export function templatePayload(id = 'blank'): RecipePayload {
  const recipe: Recipe = {
    columns: [],
    processors: [],
    model_configs: [],
    model_providers: [],
    mcp_providers: [],
    tool_configs: [],
  }
  const payload: RecipePayload = {
    recipe,
    run: { rows: 5, preview: true, execution_type: 'preview', output_formats: ['jsonl'] },
    ui: { nodes: [], edges: [], layout_direction: 'LR' },
  }
  const add = (name: string, type: string, extra: Config) =>
    recipe.columns.push({ ...columnDefaults(type, name), ...extra })
  if (['dialog', 'grade', 'code', 'summary'].includes(id)) {
    recipe.model_configs.push(modelDefaults())
    recipe.model_providers.push(providerDefaults())
  }
  if (id === 'math') {
    for (const name of ['a', 'b'])
      add(name, 'sampler', {
        sampler_type: 'uniform',
        params: { low: 1, high: 99, decimal_places: 0 },
        drop: true,
      })
    add('instruction', 'expression', { expr: '计算 {{ a | int }} + {{ b | int }}。' })
    add('output', 'expression', { expr: '{{ (a | int) + (b | int) }}' })
  } else if (id === 'sample') {
    add('case_id', 'sampler', { sampler_type: 'uuid', params: samplerParams('uuid') })
    add('created', 'sampler', { sampler_type: 'datetime', params: samplerParams('datetime') })
    add('category', 'sampler', { params: { values: ['账单', '物流', '退换货'], weights: [0.2, 0.5, 0.3] } })
    add('title', 'expression', { expr: '{{ category }}咨询 · {{ case_id }}' })
  } else if (id === 'dialog' || id === 'grade') {
    add('topic', 'sampler', { params: { values: ['天文学', '地质学', '气象学', '海洋学'] }, drop: true })
    add('reader', 'sampler', { params: { values: ['小学高年级学生', '高中生', '大学生'] }, drop: true })
    add('instruction', 'llm-text', { prompt: '提出一个适合{{ reader }}的{{ topic }}问题。只输出问题。' })
    add('output', 'llm-text', { prompt: '用{{ reader }}可以理解的中文简洁回答以下问题。\n{{ instruction }}' })
    if (id === 'grade') add('score', 'llm-judge', { prompt: '问题\n{{ instruction }}\n回答\n{{ output }}' })
  } else if (id === 'code') {
    add('topic', 'sampler', { params: { values: ['字符串分组', '合并区间', '提取非重复元素'] }, drop: true })
    add('instruction', 'llm-text', {
      prompt: '围绕「{{ topic }}」设计一道 Python 函数题。包含函数签名和示例，只写题目。',
    })
    add('output', 'llm-code', { prompt: '编写可运行的 Python 代码解决以下问题。\n{{ instruction }}' })
    add('valid', 'validation', { target_columns: ['output'] })
  } else if (id === 'summary') {
    recipe.seed_config = {
      source: { seed_type: 'unstructured', paths: [], chunk_size: 1200, chunk_overlap: 100 },
      sampling_strategy: 'ordered',
    }
    payload.ui.seed_columns = ['chunk_text', 'source_file']
    add('result', 'llm-structured', { prompt: '用一句中文概括以下文档片段。\n{{ chunk_text }}' })
  }
  return payload
}

export function seedPayload(params: Record<string, string>): RecipePayload {
  const payload = templatePayload()
  const hf = params.seed === 'hf'
  const source = { seed_type: hf ? 'hf' : 'local', path: hf ? params.seed_path || '' : seedPath(params.dataset) }
  payload.recipe.seed_config = { source, sampling_strategy: 'ordered' }
  payload.ui.seed_source_type = source.seed_type
  if (hf) {
    payload.ui.seed_dataset_name = params.dataset
    payload.ui.seed_subset = params.subset
    payload.ui.seed_split = params.split || 'train'
  }
  try {
    const names = JSON.parse(params.columns || '[]')
    if (Array.isArray(names)) payload.ui.seed_columns = names.filter((x) => typeof x === 'string')
  } catch {
    /* Source inspection will fill in its fields. */
  }
  return payload
}
export function seedPath(path: string) {
  return /[/\\]parquet-files[/\\]?$/.test(path) ? path.replace(/[/\\]$/, '') + '/*.parquet' : path
}

// Support the original payload, a saved record, and a bare Data Designer config.
// The target workspace validates fields specific to the execution engine.
export function normalizePayload(raw: unknown): RecipePayload {
  if (!isMap(raw)) throw new Error('配方需要一个 JSON 对象。')
  const value = raw.payload ?? raw
  if (!isMap(value)) throw new Error('无法解析配方内容。')
  const main = isMap(value.recipe) ? value.recipe : value
  if (
    !Array.isArray(main.columns) ||
    !main.columns.every(
      (c: unknown) => isMap(c) && typeof c.name === 'string' && typeof c.column_type === 'string'
    )
  )
    throw new Error('请检查 columns 数组。每个列都需要 name 和 column_type。')
  const blank = templatePayload()
  const recipe = { ...blank.recipe, ...main }
  for (const k of ['processors', 'model_configs', 'model_providers', 'mcp_providers', 'tool_configs']) {
    recipe[k] ??= []
    if (!Array.isArray(recipe[k]) || !recipe[k].every(isMap)) throw new Error(k + ' 需要一个对象数组。')
  }
  if (recipe.model_configs.some((item: Config) => typeof item.alias !== 'string' || !item.alias.trim()))
    throw new Error('每个模型都需要 alias。')
  if (
    recipe.processors.some(
      (item: Config) => typeof item.name !== 'string' || typeof item.processor_type !== 'string'
    )
  )
    throw new Error('处理器需要 name 和 processor_type。')
  if (
    recipe.seed_config &&
    (!isMap(recipe.seed_config.source) || typeof recipe.seed_config.source.seed_type !== 'string')
  )
    throw new Error('seed_config 缺少 source 配置。')
  const run = { ...blank.run, ...(isMap(value.run) ? value.run : {}) }
  const ui = { ...blank.ui, ...(isMap(value.ui) ? value.ui : {}) }
  ui.nodes = Array.isArray(ui.nodes)
    ? ui.nodes.filter((n) => isMap(n) && typeof n.id === 'string' && Number.isFinite(n.x) && Number.isFinite(n.y))
    : []
  ui.edges = Array.isArray(ui.edges) ? ui.edges.filter(isMap) : []
  if (!Array.isArray(ui.seed_columns)) delete ui.seed_columns
  else ui.seed_columns = ui.seed_columns.filter((v) => typeof v === 'string')
  return clone({ ...(main === value ? {} : value), recipe, run, ui })
}

export function configProblem(payload: RecipePayload) {
  const { recipe, run, ui } = payload
  if (!recipe.columns.length) return '先添加生成列，再校验或运行。'
  if (!recipe.columns.some((c) => !c.drop)) return '至少需要一个保留在结果中的生成列。'
  const names = new Set(ui.seed_columns ?? [])
  for (const c of recipe.columns) {
    if (!c.name.trim()) return '请填写列名。'
    if (names.has(c.name)) return '列名重复，请更改 ' + c.name + '。'
    names.add(c.name)
    if (c.column_type.startsWith('llm-') || ['image', 'embedding'].includes(c.column_type)) {
      if (!recipe.model_configs.some((m) => m.alias === c.model_alias))
        return c.name + ' 尚未连接模型。在“模型与工具”中添加模型配置。'
    }
  }
  const source = recipe.seed_config?.source
  if (source?.seed_type === 'hf' && !source.path) return '请在种子数据中解析 Hugging Face 数据集。'
  if (source?.seed_type === 'unstructured' && !source.paths?.length) return '请先在种子数据中添加文档。'
  if (!Number.isSafeInteger(run.rows) || run.rows < 1) return '生成行数需要是正整数。'
  return ''
}

const sensitive = /^(api[-_]?key|hf_token|token|authorization|access_token|password|cookie|x-api-key)$/i
export function hasLiteralSecret(o: unknown): boolean {
  if (!isMap(o) && !Array.isArray(o)) return false
  return Object.entries(o).some(
    ([k, v]) => (sensitive.test(k) && typeof v === 'string' && !!v.trim()) || hasLiteralSecret(v)
  )
}

export function networkNotice(recipe: Recipe) {
  const notices: string[] = []
  const source = recipe.seed_config?.source
  if (source?.seed_type === 'hf') notices.push('从 Hugging Face 读取 ' + source.path)
  if (source?.seed_type === 'github_repo')
    notices.push('从 GitHub 读取 ' + (Array.isArray(source.repos) ? source.repos.join('、') : '仓库数据'))
  for (const provider of recipe.model_providers)
    if (provider.is_local !== true)
      notices.push(
        '发送生成请求至 ' +
          provider.endpoint +
          (provider.bq_provider_id
            ? '（使用本机保存的连接与凭据）'
            : provider.api_key_env
              ? '（' + provider.api_key_env + '）'
              : '')
      )
  for (const mcp of recipe.mcp_providers)
    notices.push(
      mcp.provider_type === 'stdio'
        ? '启动本机 MCP 进程 ' + [mcp.command, ...(Array.isArray(mcp.args) ? mcp.args : [])].join(' ')
        : '连接 MCP 服务 ' + mcp.endpoint + (mcp.api_key_env ? '（' + mcp.api_key_env + '）' : '')
    )
  for (const col of recipe.columns)
    if (col.validator_type === 'remote')
      notices.push('使用远程校验器 ' + col.name + ' · ' + (col.validator_params?.endpoint_url || ''))
  return notices.join('\n')
}

function mapReferences(value: unknown, handler: (s: string) => string, key = ''): any {
  if (Array.isArray(value)) return value.map((v) => mapReferences(v, handler, key))
  if (isMap(value))
    return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, mapReferences(v, handler, k)]))
  if (typeof value !== 'string') return value
  if (
    [
      'target_column',
      'target_columns',
      'column_names',
      'column_name',
      'category',
      'reference_column_name',
    ].includes(key)
  )
    return handler(value)
  return value.replace(/\{\{[\s\S]*?\}\}|\{%[\s\S]*?%\}/g, (s) =>
    s.replace(/"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[\p{L}_][\p{L}\p{N}_]*/gu, (token, offset: number) => {
      if (/^['"]/.test(token) || /[.|]\s*$/.test(s.slice(0, offset))) return token
      return handler(token)
    })
  )
}
export function dependencies(obj: Config, names: string[]) {
  const matches = new Set<string>(),
    all = new Set(names)
  mapReferences(obj, (n) => {
    if (all.has(n)) matches.add(n)
    return n
  })
  return [...matches]
}
export function remapColumn(payload: RecipePayload, oldName: string, newName: string) {
  const rename = (s: string) => (s === oldName ? newName : s)
  payload.recipe.columns = mapReferences(payload.recipe.columns, rename)
  payload.recipe.processors = mapReferences(payload.recipe.processors, rename)
  for (const node of payload.ui.nodes) if (node.id === oldName) node.id = newName
  for (const edge of payload.ui.edges) {
    if (edge.from === oldName) edge.from = newName
    if (edge.to === oldName) edge.to = newName
  }
}

export type NodeKind = 'column' | 'seed' | 'processor' | 'model' | 'note'
export interface Block extends Point {
  id: string
  title: string
  detail: string
  description: string
  kind: NodeKind
  index: number
  inputs: string[]
  drop?: boolean
}
export const nodeWidth = 198,
  nodeHeight = 108
export function recipeGraph(payload: RecipePayload, usePositions = true) {
  const { recipe, ui } = payload
  const list: Block[] = []
  const add = (
    kind: NodeKind,
    index: number,
    id: string,
    title: string,
    detail: string,
    description: string,
    inputs: string[] = [],
    drop?: boolean
  ) => {
    list.push({ id, title, detail, description, kind, index, inputs, drop, x: 0, y: 0 })
  }
  const source = recipe.seed_config?.source,
    seed = ui.seed_columns ?? []
  const sourceNames: Record<string, string> = {
    local: '本地数据集',
    hf: 'Hugging Face',
    github_repo: 'GitHub',
    unstructured: '文档切片',
  }
  if (source)
    add(
      'seed',
      0,
      'seed',
      '种子数据',
      translateUI(sourceNames[source.seed_type] || source.seed_type),
      seed.join(' · ') || source.path || '配置数据来源'
    )
  recipe.model_configs.forEach((m, i) =>
    add('model', i, m.alias, '模型', m.alias, m.model === 'local' ? translateUI('当前本地模型') : m.model)
  )
  const names = [...seed, ...recipe.columns.map((c) => c.name)]
  const inputs = (c: Config) => [...new Set(dependencies(c, names).map((id) => (seed.includes(id) ? 'seed' : id)))]
  recipe.columns.forEach((c, i) => {
    const refs = inputs(c)
    if (c.model_alias) refs.push(c.model_alias)
    const summary = c.sampler_type
      ? translateUI(samplerNames[c.sampler_type] || c.sampler_type) +
        (Array.isArray(c.params?.values) ? ' · ' + c.params.values.join('、') : '')
      : c.expr || c.prompt || c.target_column || c.target_columns?.join?.('、') || c.column_type
    add('column', i, c.name, columnKinds[c.column_type] || c.column_type, c.name, summary, refs, c.drop)
  })
  recipe.processors.forEach((p, i) =>
    add(
      'processor',
      i,
      p.name,
      '后处理',
      p.name,
      translateUI(p.processor_type === 'drop_columns' ? '移除列' : '转换结构'),
      inputs(p)
    )
  )
  ui.nodes.forEach((n, i) => {
    if (n.node_type === 'markdown_note')
      add('note', i, n.id, '画布注释', String(n.name || '注释'), String(n.markdown || '点击编辑'))
  })
  const ids = new Map(list.map((b) => [b.id, b]))
  // Longest path by level, with a guard for incomplete and cyclic drafts.
  const levels = new Map<Block, number>()
  function visit(b: Block): number {
    if (levels.has(b)) return levels.get(b)!
    levels.set(b, 0)
    let level = 0
    for (const ref of b.inputs) {
      const from = ids.get(ref)
      if (from && from !== b) level = Math.max(level, visit(from) + 1)
    }
    levels.set(b, level)
    return level
  }
  const ranks: Block[][] = []
  for (const b of list) (ranks[visit(b)] ??= []).push(b)
  const max = ranks.reduce((n, group) => Math.max(n, group.length), 1)
  const positions = new Map(ui.nodes.map((n) => [n.id, n]))
  ranks.forEach((group, level) =>
    group.forEach((block, index) => {
      const pos = usePositions && !positions.get(block.id)?.bq_auto && positions.get(block.id)
      block.x = pos ? pos.x / 2 : level * (nodeWidth + 58)
      block.y = pos ? pos.y / 2 : (index + (max - group.length) / 2) * (nodeHeight + 30)
    })
  )
  return list
}

// The original editor stores a wider card per node. Scale only the serialized UI geometry,
// and retain metadata such as notes or plugin nodes that are not part of a run.
export function placeNode(payload: RecipePayload, block: Block, point: Point) {
  let node = payload.ui.nodes.find((n) => n.id === block.id)
  if (!node) {
    node = { id: block.id, x: 0, y: 0, width: 400 }
    payload.ui.nodes.push(node)
  }
  Object.assign(node, { x: point.x * 2, y: point.y * 2, bq_auto: false })
}
export function serializeGraph(payload: RecipePayload) {
  const result = clone(payload)
  const { recipe, ui } = result,
    blocks = recipeGraph(result)
  const nodes = new Map(ui.nodes.map((n) => [n.id, n]))
  const edges: Config[] = []
  function link(from: string, to: string, semantic: boolean, provider = false) {
    const current = ui.edges.find((e) => e.from === from && e.to === to)
    edges.push(
      current || {
        from,
        to,
        type: semantic ? 'semantic' : 'canvas',
        source_handle: semantic ? 'semantic-out' : 'data-out',
        target_handle: provider ? 'semantic-in' : 'data-in',
      }
    )
  }
  function add(id: string, x: number, y: number) {
    const node = nodes.get(id)
    if (node && !node.bq_auto) return
    nodes.set(id, { ...node, id, x: x * 2, y: y * 2, width: 400, bq_auto: true })
  }
  const seen = new Set<string>()
  for (const b of blocks) {
    add(b.id, b.x, b.y)
    for (const ref of b.inputs) {
      const from = blocks.find((e) => e.id === ref)
      if (from) link(ref, b.id, from.kind === 'model')
    }
    if (b.kind === 'model') {
      const provider = recipe.model_configs[b.index].provider
      if (provider) {
        if (!seen.has(provider)) add(provider, b.x - 275, b.y)
        link(provider, b.id, true, true)
        seen.add(provider)
      }
    }
  }
  const old = ui.edges.filter(
    (e) =>
      !edges.some((cur) => cur.from === e.from && cur.to === e.to) &&
      (!blocks.some((b) => b.id === e.from) || !blocks.some((b) => b.id === e.to))
  )
  ui.nodes = [...nodes.values()]
  ui.edges = [...old, ...edges]
  return result
}
