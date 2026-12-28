import { computed } from 'vue'
import { appearance } from './appearance'
import { defineAsyncComponent, h, type Component } from 'vue'
import {
  MessagesSquare,
  Boxes,
  SlidersHorizontal,
  FlaskConical,
  FolderOpen,
  Library,
  BookOpenText,
  GitBranch,
  HardDriveUpload,
  Clock3,
  Activity,
  Terminal,
  PanelsTopLeft,
  AudioLines,
  Workflow,
  Languages,
  Users,
  UserRoundCog,
  Settings2,
  Cable,
  CircleGauge,
  ScreenShare,
  LayoutGrid,
  Bot,
  NotebookTabs,
} from 'lucide-vue-next'

import { label } from './language'
import { user, restricted } from './web'
type PageLoader = () => Promise<{ default: Component }>
export type Page = {
  id: string
  title: string
  icon: Component
  load: PageLoader
  keywords: string
  children?: Page[]
}
function entry(
  id: string,
  title: string,
  icon: Component,
  load: PageLoader,
  keywords: string,
  children?: Page[]
): Page {
  return {
    id,
    get title() {
      return label(title)
    },
    icon,
    load,
    keywords,
    children,
  }
}
export const groups = [
  {
    name: '工作区',
    items: [
      entry('chat', '对话', MessagesSquare, () => import('./chat/Chat.vue'), 'chat 聊天 推理 提问'),
      entry('projects', '项目', FolderOpen, () => import('./workspace/Projects.vue'), 'projects 文件 Git'),
      entry(
        'media',
        '多媒体',
        AudioLines,
        () => import('./chat/Media.vue'),
        'image video audio 图片 语音 视频 生图 录音'
      ),
      entry('library', '资源库', Library, () => import('./workspace/Library.vue'), 'library 资料 文件 附件'),
    ],
  },
  {
    name: '模型开发',
    items: [
      entry('models', '模型库', Boxes, () => import('./models/Models.vue'), 'models hub 搜索 下载 权重 GGUF 引擎'),
      entry('data', '数据集', NotebookTabs, () => import('./models/Data.vue'), 'dataset 预览 数据 上传', [
        entry('recipes', '数据配方', Workflow, () => import('./models/Recipes.vue'), 'recipe 数据合成'),
      ]),
      entry('train', '训练', FlaskConical, () => import('./training/Train.vue'), 'train LoRA 微调 训练 配置', [
        entry('runs', '训练记录', GitBranch, () => import('./training/Runs.vue'), 'runs 历史 对比 实验'),
        entry(
          'export',
          '导出',
          HardDriveUpload,
          () => import('./training/Export.vue'),
          'export 权重 导出 量化 合并'
        ),
      ]),
    ],
  },
  {
    name: '工具',
    items: [
      entry('tasks', '定时任务', Clock3, () => import('./workspace/Tasks.vue'), 'tasks 自动化 计划'),
      entry(
        'monitor',
        '系统监控',
        Activity,
        () => import('./workspace/Monitor.vue'),
        'monitor GPU 内存 CPU 进程 负载'
      ),
      entry('more', '更多工具', LayoutGrid, () => import('./workspace/More.vue'), 'tools 工具'),
    ],
  },
]
export const extra = [
  entry('knowledge', '知识库', BookOpenText, () => import('./workspace/Knowledge.vue'), 'rag 文档 检索 索引'),
  entry('translate', '翻译', Languages, () => import('./workspace/Translate.vue'), 'translate 文本 翻译'),
  entry('assistants', '助手', Bot, () => import('./chat/Assistants.vue'), 'assistants 提示词 系统指令'),
  entry('characters', '角色', Users, () => import('./chat/Characters.vue'), 'characters 人设'),
  entry('prompts', '提示词库', PanelsTopLeft, () => import('./chat/Prompts.vue'), 'prompts 模版 指令'),
  entry('connectors', '连接器', Cable, () => import('./workspace/Connectors.vue'), 'MCP 服务器 连接'),
  entry('skills', '技能', UserRoundCog, () => import('./workspace/Skills.vue'), 'skills 技能 导入'),
  entry('requests', 'API 监控', CircleGauge, () => import('./workspace/Requests.vue'), '请求 记录 吞吐 调用'),
]
export const system = [
  entry(
    'runtime',
    '运行环境',
    Terminal,
    () => import('./workspace/Runtime.vue'),
    'Python 启动 环境 训练 连接 服务 日志'
  ),
  entry('settings', '设置', Settings2, () => import('./workspace/Settings.vue'), '外观 主题 深色 API 令牌 下载'),
]
export const targets = [
  {
    id: 'about',
    title: '关于与帮助',
    icon: BookOpenText,
    keywords: '使用指南 更新 诊断 版本 about help',
    tab: 'about',
  },
  {
    id: 'appearance',
    title: '外观与布局',
    icon: PanelsTopLeft,
    keywords: '字体 主题 配色 背景 layout theme',
    tab: 'appearance',
  },
  {
    id: 'profile',
    title: '个人资料与用量',
    icon: Users,
    keywords: '头像 活跃度 统计 token profile',
    tab: 'profile',
  },
  {
    id: 'shortcuts',
    title: '键盘快捷键',
    icon: Terminal,
    keywords: '按键 快捷键 keyboard shortcuts',
    tab: 'shortcuts',
  },
  {
    id: 'transfer',
    title: '导入与导出',
    icon: HardDriveUpload,
    keywords: '对话 备份 应用迁移 同步',
    tab: 'transfer',
  },
  {
    id: 'providers',
    title: '模型提供商',
    icon: ScreenShare,
    keywords: 'OpenAI Claude Gemini Ollama 连接',
    tab: 'providers',
  },
  {
    id: 'hub',
    title: '模型源与路径',
    icon: SlidersHorizontal,
    keywords: 'Hub HF token Hugging Face 缓存 ModelScope',
    tab: 'hub',
  },
  {
    id: 'diagnostics',
    title: '诊断与日志',
    icon: Terminal,
    keywords: '版本 更新 日志 diagnostics log',
    tab: 'diagnostics',
  },
  { id: 'keys', title: 'API 密钥', icon: Terminal, keywords: 'keys token 服务 接口 OpenAI', tab: 'keys' },
]
if (user.value && (!user.value.owner || restricted.value)) {
  const memberPages = new Set([
    'chat',
    'projects',
    'tasks',
    'more',
    'translate',
    'assistants',
    'characters',
    'prompts',
    'settings',
  ])
  if (!restricted.value) {
    for (const id of ['train', 'data', 'models', 'library', 'media']) memberPages.add(id)
    for (const group of groups)
      for (const page of group.items) {
        if (page.id === 'models') page.load = () => import('./models/MemberHub.vue')
        if (page.id === 'data') page.children = []
      }
  }
  if (restricted.value) for (const key of ['tasks', 'projects']) memberPages.delete(key)
  const filter = (items: Page[]) => items.splice(0, items.length, ...items.filter((p) => memberPages.has(p.id)))
  for (const group of groups) filter(group.items)
  groups.splice(0, groups.length, ...groups.filter((g) => g.items.length))
  filter(system)
  filter(extra)
  targets.splice(
    0,
    targets.length,
    ...targets.filter((t) =>
      ['providers', 'profile', 'appearance', 'transfer', 'shortcuts', 'about'].includes(t.tab)
    )
  )
}
// Search, startup preferences and route resolution also include hidden subpages.
const railPages = groups.flatMap((group) => group.items)
export const pages = [...railPages.flatMap((p) => [p, ...(p.children ?? [])]), ...extra, ...system]
export const views = Object.fromEntries(
  pages.map((p) => {
    return [
      p.id,
      defineAsyncComponent({
        loader: async () => (await p.load()).default,
        onError(_err, retry, fail, attempts) {
          if (attempts < 3) setTimeout(retry, 400)
          else fail()
        },
        errorComponent: () =>
          h('div', { class: 'page' }, [
            h('h2', p.title + '加载失败'),
            h('p', '请重新打开 BQTrain 或检查安装文件是否完整。'),
          ]),
      }),
    ]
  })
)

// Only offer routes already granted to this account. A theme cannot add
// privileged pages, bypass navigation restrictions or remove the More menu.
export const layoutPages = [...railPages.filter((page) => page.id !== 'more'), ...extra]
export const defaultSidebar = railPages.filter((page) => page.id !== 'more').map((page) => page.id)
export const pinnedPages = computed(() =>
  appearance.sidebar_custom
    ? appearance.sidebar.flatMap((id) => {
        const page = layoutPages.find((p) => p.id === id)
        return page ? [page] : []
      })
    : layoutPages.filter((p) => defaultSidebar.includes(p.id))
)
export const overflowPages = computed(() =>
  layoutPages.filter((page) => !pinnedPages.value.some((p) => p.id === page.id))
)
export const visibleGroups = computed(() => {
  if (!appearance.sidebar_custom) return groups
  const more = railPages.find((p) => p.id === 'more')
  return [{ name: '工作区', items: [...pinnedPages.value, ...(more ? [more] : [])] }]
})
export const personalTitles: Record<string, string> = {
  profile: '个人资料',
  settings: '设置',
  theme: '切换深色模式',
  appearance: '外观与布局',
  shortcuts: '键盘快捷键',
  transfer: '导入与导出',
  accounts: '账户与权限',
  diagnostics: '诊断与日志',
  logout: '退出登录',
}
export const personalDefaults = ['profile', 'theme', 'appearance', 'accounts', 'settings', 'logout']
export const personalItems = computed(() =>
  (appearance.menu_custom ? appearance.menu : personalDefaults).filter((id) => {
    if (id === 'diagnostics' && user.value && (!user.value.owner || restricted.value)) return false
    if (id === 'logout' && !user.value) return false
    return !!personalTitles[id]
  })
)
