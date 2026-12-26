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
  ExternalLink,
  Cable,
  CircleGauge,
  ScreenShare,
  LayoutGrid,
  Bot,
  NotebookTabs,
} from 'lucide-vue-next'

type PageLoader = () => Promise<{ default: Component }>
export type Page = {
  id: string
  title: string
  icon: Component
  load: PageLoader
  studio: string
  keywords: string
  children?: Page[]
}
function entry(
  id: string,
  title: string,
  icon: Component,
  load: PageLoader,
  studio: string,
  keywords: string,
  children?: Page[]
): Page {
  return { id, title, icon, load, studio, keywords, children }
}
export const groups = [
  {
    name: '工作区',
    items: [
      entry('chat', '对话', MessagesSquare, () => import('./chat/Chat.vue'), '/chat', 'chat 聊天 推理 提问'),
      entry(
        'projects',
        '项目',
        FolderOpen,
        () => import('./workspace/Projects.vue'),
        '/projects',
        'projects 文件 Git'
      ),
      entry(
        'media',
        '多媒体',
        AudioLines,
        () => import('./chat/Media.vue'),
        '/images',
        'image video audio 图片 语音 视频 生图 录音'
      ),
      entry(
        'library',
        '资源库',
        Library,
        () => import('./workspace/Library.vue'),
        '/library',
        'library 资料 文件 附件'
      ),
    ],
  },
  {
    name: '模型开发',
    items: [
      entry(
        'models',
        '模型库',
        Boxes,
        () => import('./models/Models.vue'),
        '/hub',
        'models hub 搜索 下载 权重 GGUF 引擎'
      ),
      entry('data', '数据集', NotebookTabs, () => import('./models/Data.vue'), '/hub', 'dataset 预览 数据 上传', [
        entry(
          'recipes',
          '数据配方',
          Workflow,
          () => import('./models/Recipes.vue'),
          '/data-recipes',
          'recipe 数据合成'
        ),
      ]),
      entry(
        'train',
        '训练',
        FlaskConical,
        () => import('./training/Train.vue'),
        '/studio',
        'train LoRA 微调 训练 配置',
        [
          entry('runs', '训练记录', GitBranch, () => import('./training/Runs.vue'), '/studio', 'runs 历史 对比 实验'),
          entry(
            'export',
            '导出',
            HardDriveUpload,
            () => import('./training/Export.vue'),
            '/export',
            'export 权重 导出 量化 合并'
          ),
        ]
      ),
    ],
  },
  {
    name: '工具',
    items: [
      entry('tasks', '定时任务', Clock3, () => import('./workspace/Tasks.vue'), '/tasks', 'tasks 自动化 计划'),
      entry(
        'monitor',
        '系统监控',
        Activity,
        () => import('./workspace/Monitor.vue'),
        '/monitor',
        'monitor GPU 内存 CPU 进程 负载'
      ),
      entry('more', '更多工具', LayoutGrid, () => import('./workspace/More.vue'), '/', 'tools 工具'),
    ],
  },
]
export const extra = [
  entry(
    'knowledge',
    '知识库',
    BookOpenText,
    () => import('./workspace/Knowledge.vue'),
    '/projects',
    'rag 文档 检索 索引'
  ),
  entry(
    'translate',
    '翻译',
    Languages,
    () => import('./workspace/Translate.vue'),
    '/translate',
    'translate 文本 翻译'
  ),
  entry(
    'assistants',
    '助手',
    Bot,
    () => import('./chat/Assistants.vue'),
    '/assistants',
    'assistants 提示词 系统指令'
  ),
  entry('characters', '角色', Users, () => import('./chat/Characters.vue'), '/characters', 'characters 人设'),
  entry('prompts', '提示词库', PanelsTopLeft, () => import('./chat/Prompts.vue'), '/chat', 'prompts 模版 指令'),
  entry('connectors', '连接器', Cable, () => import('./workspace/Connectors.vue'), '/settings', 'MCP 服务器 连接'),
  entry('skills', '技能', UserRoundCog, () => import('./workspace/Skills.vue'), '/settings', 'skills 技能 导入'),
  entry(
    'requests',
    'API 监控',
    CircleGauge,
    () => import('./workspace/Requests.vue'),
    '/api-monitor',
    '请求 记录 吞吐 调用'
  ),
  entry('studio', 'Studio 工作台', ExternalLink, () => import('./workspace/Studio.vue'), '/', '原版 网页 高级'),
]
export const system = [
  entry(
    'runtime',
    '运行环境',
    Terminal,
    () => import('./workspace/Runtime.vue'),
    '/settings',
    'Python 启动 环境 远程 连接 服务 日志'
  ),
  entry(
    'settings',
    '设置',
    Settings2,
    () => import('./workspace/Settings.vue'),
    '/settings',
    '外观 主题 深色 API 令牌 下载'
  ),
]
export const targets = [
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
