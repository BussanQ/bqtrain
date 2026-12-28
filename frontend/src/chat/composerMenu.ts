import { reactive, watch } from 'vue'
import {
  BadgePlus,
  BookOpen,
  Bot,
  Brain,
  Cable,
  Code2,
  Download,
  FlaskConical,
  FolderOpen,
  GitCompare,
  Globe,
  Link,
  Image,
  Library,
  Monitor,
  Paperclip,
  PanelsTopLeft,
  Plug,
  Settings2,
  Sparkles,
  Volume2,
  WandSparkles,
  Workflow,
} from 'lucide-vue-next'
import { accountKey } from '../web'

export const menuItems = {
  files: { icon: Paperclip, name: '添加图片和文件', hint: '从本机选择附件' },
  library: { icon: Library, name: '从资料库添加', hint: '复用已保存的文件' },
  projectFiles: { icon: FolderOpen, name: '项目共享附件', hint: '选择共享文件或更改共享范围' },
  context: { icon: BookOpen, name: '本轮项目资料', hint: '仅本轮使用项目文档' },
  computer: { icon: Monitor, name: '电脑操作', hint: '选择一个窗口并逐步确认' },
  rag: { icon: BookOpen, name: '关联知识库', hint: '检索对话或知识库文档' },
  prompts: { icon: PanelsTopLeft, name: '提示词库', hint: '使用保存的提示词' },
  assistant: { icon: Bot, name: '选择助手', hint: '打开助手或角色对话' },
  code: { icon: Code2, name: '代码工具', hint: '在隔离工作目录中使用 Python 和终端' },
  research: { icon: FlaskConical, name: '深入研究', hint: '为下一条消息规划多步检索' },
  audio: { icon: Volume2, name: '音频转写与合成', hint: '打开音频工作区' },
  image: { icon: Image, name: '生成图片', hint: '打开图片工作区' },
  fetch: { icon: Link, name: '读取网页', hint: '确认后读取指定公网链接的静态文本' },
  web: { icon: Globe, name: '网页搜索', hint: '使用已配置的搜索服务' },
  browser: { icon: PanelsTopLeft, name: '浏览器面板', hint: '查看网页和浏览器权限' },
  tools: { icon: Settings2, name: '工具与检索', hint: '配置工具、审批与知识库' },
  apps: { icon: Plug, name: '已连接的应用', hint: '为当前对话选择连接器' },
  connectors: { icon: Cable, name: '管理连接器', hint: '查看和安装 MCP 服务' },
  skills: { icon: Sparkles, name: '技能列表', hint: '在草稿中插入技能名称' },
  manageSkills: { icon: Workflow, name: '管理技能', hint: '查看和编辑本机技能' },
  memory: { icon: Brain, name: '记忆', hint: '管理个人与项目记忆' },
  improve: { icon: WandSparkles, name: '优化提示词', hint: '改写草稿并预览结果' },
  compare: { icon: GitCompare, name: '模型对比', hint: '切换双模型对话' },
  export: { icon: Download, name: '导出对话', hint: '选择格式后保存当前对话' },
  settings: { icon: BadgePlus, name: '自定义菜单', hint: '调整顺序、固定项和分区' },
} as const
export type ActionId = keyof typeof menuItems
export type Row = { id: ActionId; hidden: boolean } | { section: string; title: string; custom?: boolean }
const initial = (): Row[] => [
  { section: 'add', title: '添加' },
  ...entries(['files', 'library', 'projectFiles', 'context']),
  { section: 'tools', title: '工具' },
  ...entries(['computer', 'rag', 'code', 'research', 'apps', 'skills']),
  { section: 'chat', title: '对话' },
  ...entries(['prompts', 'assistant', 'audio']),
]
function entries(ids: ActionId[], hidden = false) {
  return ids.map((id) => ({ id, hidden }))
}
function normalize(rows: Row[]) {
  const keys = new Set(Object.keys(menuItems) as ActionId[])
  const sections = new Set<string>()
  const out: Row[] = []
  for (const row of rows) {
    if (!row || typeof row !== 'object') continue
    if ('id' in row) {
      if (keys.delete(row.id)) out.push({ id: row.id, hidden: row.hidden === true })
    } else if (
      typeof row.section === 'string' &&
      typeof row.title === 'string' &&
      sections.size < 12 &&
      !sections.has(row.section)
    ) {
      sections.add(row.section)
      out.push({ section: row.section, title: row.title.slice(0, 48), custom: row.custom === true })
    }
  }
  return [...out, ...entries([...keys], true)]
}
export function initialMenu() {
  return { rows: normalize(initial()), width: 48, descriptions: false }
}
function restore() {
  const defaults = initialMenu()
  try {
    const saved = JSON.parse(localStorage.getItem(accountKey('composer-menu')) || 'null')
    if (Array.isArray(saved?.rows)) defaults.rows = normalize(saved.rows)
    if (Number.isFinite(saved?.width)) defaults.width = Math.max(40, Math.min(100, saved.width))
    defaults.descriptions = saved?.descriptions === true
  } catch {}
  return defaults
}
export const composerMenu = reactive(restore())
watch(composerMenu, (s) => {
  try {
    localStorage.setItem(accountKey('composer-menu'), JSON.stringify(s))
  } catch {}
})
