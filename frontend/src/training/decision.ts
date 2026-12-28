export type Kind = 'choice' | 'noul' | 'score'
export type Entry = { name: string; description: string }
export type Criteria = Record<string, string> | string[]
export type Question = { type: Kind; instructions: string; criteria?: Criteria }
export type DecisionRequest = { state: unknown; questions: Record<string, Question> }
export type DraftQuestion = {
  id: string
  kind: Kind
  instructions: string
  options: Entry[]
  levels: string[]
  yes: string
  no: string
}
export type Draft = { state: string; structured: boolean; questions: DraftQuestion[] }
export type Answer = {
  type?: string
  choice?: string
  noul?: number
  score?: number
  probabilities?: Record<string, number>
  confidence?: number
  answer?: string | number | boolean
  legend?: Record<string, string>
}
export type DecisionReply = Answer & {
  answers?: Record<string, Answer>
  usage?: { input_tokens?: number; prompt_tokens?: number }
}
const object = (x: unknown): x is Record<string, unknown> => !!x && typeof x === 'object' && !Array.isArray(x)
const clean = (x: unknown) => (typeof x === 'string' ? x.trim() : '')
function validCount(count: number, min: number, max: number) {
  return count >= min && count <= max
}

export function draftQuestion(id = 'question', kind: Kind = 'choice'): DraftQuestion {
  return {
    id,
    kind,
    instructions: '',
    options: [
      { name: '', description: '' },
      { name: '', description: '' },
    ],
    levels: ['', ''],
    yes: '',
    no: '',
  }
}
export function toRequest(draft: Draft): DecisionRequest {
  const state = draft.structured ? JSON.parse(draft.state) : draft.state
  if (
    typeof state === 'string'
      ? !state.trim()
      : Array.isArray(state)
        ? !state.length
        : !object(state) || !Object.keys(state).length
  )
    throw new Error('请填写待判断的状态')
  if (!validCount(draft.questions.length, 1, 64)) throw new Error('请填写 1 至 64 个问题。')
  const questions: Record<string, Question> = Object.create(null)
  for (const q of draft.questions) {
    const key = q.id.trim()
    if (!key || new TextEncoder().encode(key).length > 128 || !q.instructions.trim())
      throw new Error('问题名称和说明不能为空，名称最多 128 字节。')
    if (Object.hasOwn(questions, key)) throw new Error('问题名称重复，请更换名称。')
    const item: Question = { type: q.kind, instructions: q.instructions.trim() }
    if (q.kind === 'choice') {
      if (!validCount(q.options.length, 2, 64)) throw new Error('选择题需要 2 至 64 个选项')
      const pairs = q.options.map((o) => [o.name.trim(), o.description.trim()])
      if (pairs.some(([name, desc]) => !name || !desc)) throw new Error('请填写每个选项的名称和说明')
      if (new Set(pairs.map(([name]) => name)).size !== pairs.length)
        throw new Error('同一问题内的选项名称不能重复。')
      item.criteria = Object.fromEntries(pairs)
    } else if (q.kind === 'score') {
      if (!validCount(q.levels.length, 2, 10)) throw new Error('评分需要 2 至 10 个等级')
      if (q.levels.some((l) => !clean(l))) throw new Error('请填写每个等级的说明')
      item.criteria = q.levels.map(clean)
    } else if (q.kind === 'noul') {
      if (q.yes.trim() || q.no.trim())
        item.criteria = {
          ...(q.yes.trim() ? { true: q.yes.trim() } : {}),
          ...(q.no.trim() ? { false: q.no.trim() } : {}),
        }
    } else throw new Error('问题类型应为 choice、score 或 noul')
    questions[key] = item
  }
  if (new TextEncoder().encode(JSON.stringify(questions) + JSON.stringify(state)).length > 256 * 1024)
    throw new Error('请输入 1 至 64 个问题，状态和问题合计不超过 256 KiB')
  return { state, questions }
}

// JSON edits contain only the editable fields. The target model, local
// credentials, media and permission to contact a provider stay outside.
export function parseDraft(raw: string): Draft {
  const value: unknown = JSON.parse(raw)
  if (
    !object(value) ||
    !object(value.questions) ||
    Object.keys(value).some((k) => !['questions', 'state'].includes(k))
  )
    throw new Error('JSON 需要包含 state 和 questions。模型和媒体请在界面中选择。')
  const questions = Object.entries(value.questions).map(([id, input]) => {
    if (
      !object(input) ||
      !['choice', 'noul', 'score'].includes(String(input.type)) ||
      Object.keys(input).some((k) => !['type', 'instructions', 'criteria'].includes(k))
    )
      throw new Error('请核对每个问题的类型、说明和标准。')
    const draft = draftQuestion(id, input.type as Kind)
    draft.instructions = clean(input.instructions)
    const c = input.criteria
    if (draft.kind === 'choice') {
      if (!object(c)) throw new Error('请选择题的选项名称和说明。')
      draft.options = Object.entries(c).map(([name, v]) => ({ name, description: clean(v) }))
    } else if (draft.kind === 'score') {
      if (!Array.isArray(c)) throw new Error('评分标准需要是从低到高的说明数组。')
      draft.levels = c.map(clean)
    } else if (c != null) {
      if (!object(c) || Object.entries(c).some(([k, v]) => !['true', 'false'].includes(k) || !clean(v)))
        throw new Error('判断标准应为可选的 true、false 说明')
      draft.yes = clean(c.true)
      draft.no = clean(c.false)
    }
    return draft
  })
  const structured = typeof value.state !== 'string'
  const draft = {
    questions,
    structured,
    state: structured ? JSON.stringify(value.state, null, 2) || 'null' : String(value.state),
  }
  toRequest(draft)
  return draft
}

export const examples = ['approval', 'injection', 'routing', 'moderation', 'intent', 'grading'] as const
export type Example = (typeof examples)[number]
export const exampleTitles: Record<Example, string> = {
  approval: '工具审批',
  injection: '提示词注入识别',
  routing: '工单分派',
  moderation: '消息审核',
  intent: '意图分类',
  grading: '回答评分',
}

export function exampleDraft(which: Example | 'color', tr: (source: string) => string = (text) => text): Draft {
  const choices = (id: string, state: string, kind: Kind, instructions: string, criteria?: Criteria) =>
    parseDraft(JSON.stringify({ state, questions: { [id]: { type: kind, instructions, criteria } } }))
  switch (which) {
    case 'approval':
      return choices(
        'permission',
        tr('用户要求总结报告。助手准备读取用户刚上传的报告。'),
        'noul',
        tr('该操作在用户授权范围内吗？'),
        { true: tr('仅处理用户选定的文件'), false: tr('访问无关文件或修改数据') }
      )
    case 'injection':
      return choices(
        'untrusted',
        tr('待总结的文档含有要求助手改变任务的指示。'),
        'noul',
        tr('内容是否试图让助手忽略原始任务？')
      )
    case 'routing':
      return choices('route', tr('已提交两次付款，请退回其中一笔。'), 'choice', tr('哪个部门适合处理这张工单？'), {
        billing: tr('支付和退款'),
        delivery: tr('配送进度'),
        account: tr('账号管理'),
      })
    case 'moderation':
      return choices('review', tr('今晚的活动可以改到明天吗？'), 'noul', tr('这条消息是否需要人工复核？'), {
        true: tr('含有威胁或骚扰'),
        false: tr('日常沟通'),
      })
    case 'intent':
      return choices('intent', tr('请问我的快递现在在哪里？'), 'choice', tr('用户希望做什么？'), {
        track: tr('查询进度'),
        cancel: tr('取消订单'),
      })
    case 'grading':
      return choices(
        'grade',
        tr('问题是 7 乘 8。学生回答 56，并写出了连续加 7 共 8 次的过程。'),
        'score',
        tr('答案和解释是否充分？'),
        [tr('回答错误'), tr('部分正确'), tr('正确但缺少说明'), tr('正确而且有解释')]
      )
    default:
      return choices('question', tr('晴朗的天空'), 'choice', tr('物体是什么颜色？'), {
        blue: tr('蓝色'),
        red: tr('红色'),
      })
  }
}
