<script setup lang="ts">
import { label as translateUI } from '../words'
import { formattedDate } from '../formatting.ts'
import { computed, onDeactivated, ref, watch } from 'vue'
import {
  Bot,
  ChevronRight,
  CirclePlus,
  CopyPlus,
  Download,
  FileUp,
  History,
  ImagePlus,
  LayoutGrid,
  MessageSquarePlus,
  PencilLine,
  Plus,
  RefreshCw,
  Save,
  Search,
  Star,
  Trash2,
  Upload,
  UserRound,
  UsersRound,
} from 'lucide-vue-next'
import { alertError, api, blobURL, copy, confirmAction, download, navigate, notify, route } from '../api'
import { personOptions, refreshOptions } from './personOptions'
import type { Person, Persona } from './people'
import DraftModel from './DraftModel.vue'
import Dialog from './Dialog.vue'
import PersonEditor from './PersonEditor.vue'
import SceneDialog from './SceneDialog.vue'

interface AssistantTemplate {
  id: string
  name: string
  instructions: string
  category: string
  summary: string
  emoji: string
  starters: string[]
}
interface SavedChat {
  threadId: string
  title: string
  updatedAt: number
  archived: boolean
  messageCount: number
  castSize: number
}
const props = defineProps<{ mode: 'assistants' | 'characters' }>()
const assistant = props.mode === 'assistants'
const draftText = ref(''),
  draftBox = ref(false)
const title = assistant ? '助手' : '角色'
const icon = assistant ? Bot : UserRound
const root = '/api/characters'
const cards = ref<Person[]>([])
const selecting = ref(false),
  selected = ref<string[]>([]),
  photo = ref<Person>(),
  sort = ref('')
const personas = ref<Persona[]>([])
const templates = ref<AssistantTemplate[]>([])
const tab = ref<'mine' | 'templates' | 'personas'>('mine')
const loading = ref(false)
const busy = ref(false)
const error = ref('')
const query = ref('')
const category = ref('')
const favorites = ref(false)
const editor = ref<{ item?: Person }>()
const profile = ref<Persona>()
const profileFile = ref<HTMLInputElement>()
const identityFile = ref<File>()
const identityClear = ref(false)
const action = ref<Person>()
const chats = ref<SavedChat[]>([])
const chatsMore = ref(false)
const reading = ref(false)
const file = ref<HTMLInputElement>()
const replacing = ref<Person>()
const scene = ref<string[]>()
const unseen = ref<AssistantTemplate>()
const lists = computed(() => cards.value.filter((person) => !!person.assistant === assistant))
const key = computed(() => query.value.trim().toLowerCase())
const visible = computed(() =>
  lists.value
    .filter(
      (p) =>
        (!favorites.value || p.favorite) &&
        (!category.value || p.tags?.includes(category.value)) &&
        [p.name, p.description, p.creatorNotes, p.personality, ...(p.tags || [])]
          .join(' ')
          .toLowerCase()
          .includes(key.value)
    )
    .sort((a, b) => Number(b.favorite) - Number(a.favorite) || compareCards(a, b))
)
function compareCards(a: Person, b: Person) {
  switch (sort.value || personOptions.sort) {
    case 'name':
      return a.name.localeCompare(b.name, 'zh-CN')
    case 'chats':
      return (b.chatCount || 0) - (a.chatCount || 0)
    case 'updated':
      return (b.updatedAt || 0) - (a.updatedAt || 0)
    case 'created':
      return (b.createdAt || 0) - (a.createdAt || 0)
    default:
      return (b.lastChatAt || b.updatedAt || 0) - (a.lastChatAt || a.updatedAt || 0)
  }
}
const choices = computed(() =>
  Array.from(
    new Set(
      tab.value === 'templates' ? templates.value.map((t) => t.category) : lists.value.flatMap((p) => p.tags || [])
    )
  ).sort()
)
const designs = computed(() =>
  templates.value.filter(
    (t) =>
      (!category.value || category.value === t.category) &&
      [t.name, t.summary, t.category, t.instructions].join(' ').toLowerCase().includes(key.value)
  )
)
const identities = computed(() =>
  personas.value.filter((p) => [p.name, p.description].join(' ').toLowerCase().includes(key.value))
)
const mainTitle = computed(() => (tab.value === 'personas' ? '身份' : title))
const url = (id: string, persona = false) => root + (persona ? '/personas/' : '/') + encodeURIComponent(id)
const picture = (p: Person | Persona) => blobURL(url(p.id, 'isDefault' in p) + '/avatar?rev=' + (p.avatarRev || 0))
const timestamp = (time: number) =>
  formattedDate(time, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
const summary = (p: Person) =>
  assistant
    ? p.creatorNotes || p.description || p.systemPrompt
    : p.description || p.personality || p.scenario || p.firstMes
let seq = 0

async function refresh() {
  const ticket = ++seq
  loading.value = true
  error.value = ''
  try {
    const [people, identities, designs] = await Promise.all([
      api<{ characters: Person[] }>(root),
      api<{ personas: Persona[] }>(root + '/personas'),
      assistant ? api<{ templates: AssistantTemplate[] }>(root + '/assistant-templates') : { templates: [] },
      refreshOptions(),
    ])
    if (ticket !== seq) return
    cards.value = people.characters
    personas.value = identities.personas
    templates.value = designs.templates
    if (category.value && !choices.value.includes(category.value)) category.value = ''
  } catch (e) {
    if (ticket === seq) error.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (ticket === seq) loading.value = false
  }
}
watch(
  () => route.key,
  async () => {
    if (route.page !== props.mode) return
    await refresh()
    if (route.params.new === '1') editor.value = {}
    const p = lists.value.find((person) => person.id === route.params.id)
    if (p) void details(p)
  },
  { immediate: true }
)
watch(tab, () => {
  selecting.value = false
  selected.value = []
  query.value = ''
  category.value = ''
  favorites.value = false
})
onDeactivated(() => {
  editor.value = undefined
  profile.value = undefined
  scene.value = undefined
  unseen.value = undefined
  action.value = undefined
})
async function operation(run: () => Promise<void>, reload = true) {
  if (busy.value) return
  busy.value = true
  try {
    await run()
    if (reload) await refresh()
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
function start(p: Person, options = false) {
  if (options) {
    action.value = undefined
    scene.value = [p.id]
    return
  }
  void operation(async () => {
    const { threadId } = await api(root + '/chats', {
      characterIds: [p.id],
      personaId: personas.value.find((x) => x.isDefault)?.id,
    })
    action.value = undefined
    navigate('chat', { thread: threadId })
  }, false)
}
async function details(p: Person) {
  action.value = p
  chats.value = []
  chatsMore.value = false
  reading.value = true
  try {
    const data = await api<{ chats: SavedChat[]; hasMore: boolean }>(url(p.id) + '/chats')
    if (action.value?.id === p.id) {
      chats.value = data.chats
      chatsMore.value = data.hasMore
    }
  } catch (e) {
    alertError(e)
  } finally {
    reading.value = false
  }
}
function edit(p: Person) {
  void operation(async () => {
    const item = await api<Person>(url(p.id))
    action.value = undefined
    editor.value = { item }
  }, false)
}
function saved() {
  editor.value = undefined
  tab.value = 'mine'
  favorites.value = false
  category.value = ''
  query.value = ''
  void refresh()
}
async function remove(p: Person | Persona) {
  if (
    !(await confirmAction(
      '将移除「' + p.name + '」的设定和头像。',
      '删除' + ('isDefault' in p ? '身份' : title) + '？'
    ))
  )
    return
  await operation(async () => {
    await api(url(p.id, 'isDefault' in p), undefined, 'DELETE')
    action.value = undefined
    profile.value = undefined
    notify('已删除')
  })
}
function duplicate(p: Person) {
  void operation(async () => {
    await api(url(p.id) + '/duplicate', {})
    action.value = undefined
    notify('已创建副本')
  })
}
function favorite(p: Person) {
  void operation(async () => {
    const saved = await api<Person>(url(p.id), { favorite: !p.favorite }, 'PATCH')
    Object.assign(p, saved)
  }, false)
}
function createTemplate(t: AssistantTemplate) {
  void operation(async () => {
    await api(root + '/assistant-templates/' + encodeURIComponent(t.id), {})
    tab.value = 'mine'
    unseen.value = undefined
    notify('助手已添加')
  })
}
function exportCard(p: Person, format: 'json' | 'png') {
  void download(
    url(p.id) + '/export?format=' + format,
    p.name.replace(/[\\/:*?"<>|]/g, '-').slice(0, 110) + '.' + format
  ).catch(alertError)
}
function pickCard(p?: Person) {
  replacing.value = p
  if (file.value) {
    file.value.multiple = !p
    file.value.click()
  }
}
function importFile(e: Event) {
  const el = e.target as HTMLInputElement
  const files = Array.from(el.files || [])
  el.value = ''
  void receive(files, replacing.value)
}
function exportSelected() {
  const query = new URLSearchParams()
  selected.value.forEach((id) => query.append('id', id))
  void download(root + '/batch/export?' + query, title + '卡片.zip').catch(alertError)
}
function removeSelected() {
  void operation(async () => {
    if (!(await confirmAction('删除所选 ' + selected.value.length + ' 张卡片？历史消息仍会保留。'))) return
    await api(root + '/batch/delete', { ids: selected.value })
    selected.value = []
    selecting.value = false
  })
}
function asPersona(p: Person) {
  void operation(async () => {
    await api(url(p.id) + '/persona', {})
    action.value = undefined
    if (!assistant) tab.value = 'personas'
    notify('已添加到我的身份')
  })
}
function setDefault(p: Person) {
  void operation(async () => {
    await refreshOptions({ defaultAssistant: personOptions.defaultAssistant === p.id ? '' : p.id })
    notify(personOptions.defaultAssistant ? '已设为新对话的默认助手' : '已恢复普通对话')
  }, false)
}
async function receive(files: File[], old?: Person) {
  if (!files.length || busy.value) return
  if (files.length > 256 || (old && files.length !== 1)) {
    notify('请分批导入，每批最多 256 个文件。', 'error')
    return
  }
  if (old && !(await confirmAction('用新卡片替换「' + old.name + '」的设定？将保留对话、收藏、模型和朗读音色。')))
    return
  await operation(async () => {
    let count = 0,
      person: Person | undefined
    const errors: string[] = []
    for (const f of files) {
      try {
        if (/\.zip$/i.test(f.name) && !old) {
          count += (await api(root + '/batch/import', f)).imported
          continue
        }
        if (f.size > 40 * 1024 * 1024) throw new Error('单张卡片不能超过 40 MiB')
        const path =
          (old ? url(old.id) + '/replace' : root + '/import') + '?filename=' + encodeURIComponent(f.name)
        const response = await api<{ character: Person; warnings: string[] }>(path, f)
        person = response.character
        count++
        if (response.warnings?.length) notify(response.warnings.join(' · '), 'info')
      } catch (e) {
        errors.push(f.name + ' · ' + (e instanceof Error ? e.message : String(e)))
      }
    }
    if (errors.length) error.value = errors.join('，')
    if (!count) {
      throw new Error(errors.join('，').slice(0, 500))
    }
    action.value = undefined
    notify(
      '已导入 ' + count + ' 张卡片' + (errors.length ? '，' + errors.length + ' 个文件失败。' + errors[0] : ''),
      errors.length ? 'info' : 'success'
    )
    if (person && count === 1 && !!person.assistant !== assistant)
      navigate(person.assistant ? 'assistants' : 'characters', { id: person.id })
    else {
      tab.value = 'mine'
      query.value = ''
      category.value = ''
      favorites.value = false
    }
  })
}
function identity(p?: Persona) {
  profile.value = p ? { ...p } : { id: '', name: '', description: '', isDefault: false }
  identityFile.value = undefined
  identityClear.value = false
}
function chooseImage(e: Event) {
  const el = e.target as HTMLInputElement
  if (el.files?.[0]) {
    identityFile.value = el.files[0]
    identityClear.value = false
  }
  el.value = ''
}
function saveIdentity() {
  const p = profile.value
  if (!p?.name.trim()) return
  void operation(async () => {
    const saved = await api<Persona>(
      p.id ? url(p.id, true) : root + '/personas',
      { name: p.name.trim(), description: p.description, isDefault: p.isDefault },
      p.id ? 'PATCH' : 'POST'
    )
    p.id = saved.id
    if (identityFile.value || identityClear.value)
      await api(url(p.id, true) + '/avatar', identityFile.value, identityFile.value ? 'PUT' : 'DELETE')
    profile.value = undefined
    notify('身份已保存')
  })
}
</script>
<template>
  <div class="page people" @dragover.prevent @drop.prevent="receive(Array.from($event.dataTransfer?.files || []))">
    <div class="page-head">
      <h1>{{ translateUI(title) }}</h1>
      <div class="row tools">
        <input
          ref="file"
          hidden
          type="file"
          accept=".json,.png,.charx,.zip,image/png,application/json"
          @change="importFile"
        />
        <button v-if="assistant" class="secondary" @click="draftBox = true">起草助手</button>
        <button class="secondary" @click="navigate('settings', { tab: 'characters' })">偏好设置</button>
        <button v-if="tab !== 'personas'" class="secondary" :disabled="busy" @click="pickCard()">
          <Upload :size="15" />
          导入卡片
        </button>
        <button
          v-if="!assistant && tab === 'mine'"
          class="secondary"
          :disabled="!lists.length"
          @click="scene = []"
        >
          <UsersRound :size="15" />
          群组对话
        </button>
        <button class="primary" @click="tab === 'personas' ? identity() : (editor = {})">
          <Plus :size="16" />
          {{ translateUI('新建' + mainTitle) }}
        </button>
      </div>
    </div>
    <nav>
      <button :class="{ current: tab === 'mine' }" @click="tab = 'mine'">
        <component :is="icon" :size="15" />
        {{ translateUI('我的' + title) }}
        <span>{{ lists.length }}</span>
      </button>
      <button v-if="assistant" :class="{ current: tab === 'templates' }" @click="tab = 'templates'">
        <LayoutGrid :size="15" />
        助手模板
        <span>{{ templates.length }}</span>
      </button>
      <button v-else :class="{ current: tab === 'personas' }" @click="tab = 'personas'">
        <UserRound :size="15" />
        我的身份
        <span>{{ personas.length }}</span>
      </button>
    </nav>
    <div class="row controls">
      <label class="filter">
        <Search :size="15" />
        <input v-model="query" type="search" :placeholder="translateUI('搜索' + mainTitle + '名称或描述')" />
      </label>
      <select v-if="tab !== 'personas' && choices.length" v-model="category" aria-label="标签">
        <option value="">全部{{ tab === 'mine' ? '标签' : '分类' }}</option>
        <option v-for="c in choices" :key="c">{{ c }}</option>
      </select>
      <button
        v-if="tab === 'mine'"
        class="secondary"
        :class="{ selected: favorites }"
        :aria-pressed="favorites"
        @click="favorites = !favorites"
      >
        <Star :size="14" :fill="favorites ? 'currentColor' : 'none'" />
        已收藏
      </button>
      <select
        v-if="tab === 'mine'"
        aria-label="卡片排序"
        :value="sort || personOptions.sort"
        @change="sort = ($event.target as HTMLSelectElement).value"
      >
        <option value="recent">最近对话</option>
        <option value="name">按名称</option>
        <option value="updated">最近编辑</option>
        <option value="created">最近创建</option>
        <option value="chats">对话数量</option>
      </select>
      <button
        v-if="tab === 'mine' && lists.length"
        class="secondary"
        @click="
          () => {
            selecting = !selecting
            selected = []
          }
        "
      >
        {{ selecting ? '取消多选' : '多选' }}
      </button>
      <button class="icon" title="刷新" :disabled="loading" @click="refresh"><RefreshCw :size="15" /></button>
    </div>
    <div v-if="selecting" class="row controls">
      <span>已选 {{ selected.length }}</span>
      <button @click="selected = visible.slice(0, 256).map((p) => p.id)">全选当前结果</button>
      <button :disabled="!selected.length" @click="exportSelected">导出卡片包</button>
      <button :disabled="selected.length < 2 || selected.length > 16" @click="scene = selected.slice()">
        群组对话
      </button>
      <button class="danger" :disabled="!selected.length || busy" @click="removeSelected">删除选中</button>
    </div>
    <p v-if="error" class="error">{{ error }}</p>
    <div v-if="tab === 'mine' && visible.length" class="grid">
      <article v-for="p in visible" :key="p.id" class="panel card">
        <div class="row top">
          <input
            v-if="selecting"
            type="checkbox"
            :aria-label="'选择' + p.name"
            v-model="selected"
            :value="p.id"
            :disabled="selected.length >= 256 && !selected.includes(p.id)"
          />
          <button class="avatar" :class="personOptions.shape" :aria-label="p.name + ' 详情'" @click="details(p)">
            <img v-if="p.hasAvatar" :src="picture(p)" alt="" loading="lazy" />
            <span v-else-if="p.assistant?.emoji">{{ p.assistant.emoji }}</span>
            <component v-else :is="icon" :size="22" :stroke-width="1.65" />
          </button>
          <button class="name" @click="details(p)">
            <b class="truncate">{{ p.name }}</b>
            <small class="truncate">
              {{ p.chatCount || 0 }} 次对话 ·
              {{ p.tags?.slice(0, 2).join(' · ') || p.creator || translateUI(title) }}
            </small>
          </button>
          <button
            class="icon star"
            :class="{ marked: p.favorite }"
            :disabled="busy"
            :title="p.favorite ? '取消收藏' : '收藏'"
            @click="favorite(p)"
          >
            <Star :size="16" :fill="p.favorite ? 'currentColor' : 'none'" />
          </button>
        </div>
        <button class="description" @click="details(p)">
          <span>{{ summary(p) || translateUI('查看' + title + '设定') }}</span>
        </button>
        <footer class="between">
          <button class="start" :disabled="busy" @click="start(p)">
            <MessageSquarePlus :size="15" />
            开始对话
          </button>
          <div class="row">
            <button class="icon" title="查看详情和历史" @click="details(p)"><History :size="15" /></button>
            <button class="icon" title="编辑" :disabled="busy" @click="edit(p)"><PencilLine :size="15" /></button>
          </div>
        </footer>
      </article>
    </div>
    <div v-else-if="tab === 'templates' && designs.length" class="grid">
      <article v-for="d in designs" :key="d.id" class="panel card">
        <div class="row top">
          <button class="avatar" @click="unseen = d">{{ d.emoji }}</button>
          <button class="name" @click="unseen = d">
            <b class="truncate">{{ d.name }}</b>
            <small>{{ d.category }}</small>
          </button>
        </div>
        <button class="description" @click="unseen = d">
          <span>{{ d.summary }}</span>
        </button>
        <footer class="between">
          <button class="start" :disabled="busy" @click="createTemplate(d)">
            <CirclePlus :size="15" />
            添加助手
          </button>
          <button @click="unseen = d">
            详情
            <ChevronRight :size="14" />
          </button>
        </footer>
      </article>
    </div>
    <div v-else-if="tab === 'personas' && identities.length" class="grid">
      <article v-for="p in identities" :key="p.id" class="panel card">
        <div class="row top">
          <button class="avatar" @click="identity(p)">
            <img v-if="p.hasAvatar" :src="picture(p)" alt="" />
            <UserRound v-else :size="22" />
          </button>
          <button class="name" @click="identity(p)">
            <b class="truncate">{{ p.name }}</b>
            <small>{{ p.isDefault ? '默认身份' : '自定义身份' }}</small>
          </button>
        </div>
        <button class="description" @click="identity(p)">
          <span>{{ p.description || '添加背景和偏好' }}</span>
        </button>
        <footer class="between">
          <button class="start" @click="identity(p)">
            <PencilLine :size="14" />
            编辑身份
          </button>
          <button class="icon danger" title="删除身份" :disabled="busy" @click="remove(p)">
            <Trash2 :size="15" />
          </button>
        </footer>
      </article>
    </div>
    <div v-else class="empty panel">
      <span class="avatar">
        <component :is="tab === 'personas' ? UserRound : icon" :size="24" :stroke-width="1.7" />
      </span>
      <h2>
        {{
          loading
            ? '正在读取…'
            : query || category || favorites
              ? '没有匹配的内容'
              : translateUI('暂无' + mainTitle)
        }}
      </h2>
      <template v-if="!loading && !query && !category && !favorites">
        <p>
          {{
            tab === 'personas'
              ? '创建你在角色对话中使用的身份、称呼和背景。'
              : assistant
                ? '从模板开始，或创建一个有专属指令和工具的助手。'
                : '创建角色的背景、性格与开场白，或导入已有的角色卡。'
          }}
        </p>
        <button class="secondary" @click="tab === 'personas' ? identity() : (editor = {})">
          <Plus :size="15" />
          {{ translateUI('新建' + mainTitle) }}
        </button>
      </template>
    </div>
    <Dialog v-if="draftBox" title="起草助手" @close="draftBox = false">
      <div class="stack">
        <label>
          希望助手完成什么工作？
          <textarea
            v-model="draftText"
            rows="5"
            maxlength="8000"
            placeholder="描述角色职责、预期输入和回答方式"
          ></textarea>
        </label>
        <small>生成后可修改名称、指令和示例提问，保存前不会添加助手。</small>
        <DraftModel
          kind="assistant"
          label="生成草稿"
          :text="draftText"
          @done="
            (v) => {
              if (v.draft) {
                editor = { item: { ...v.draft, id: '' } }
                draftBox = false
              }
            }
          "
        />
      </div>
    </Dialog>
    <PersonEditor
      v-if="editor"
      :assistant="assistant"
      :item="editor.item"
      @close="editor = undefined"
      @saved="saved"
    />
    <SceneDialog v-if="scene" :initial="scene" :assistant="assistant" :people="lists" @close="scene = undefined" />
    <Dialog v-if="profile" :title="profile.id ? '编辑身份' : '新建身份'" @close="profile = undefined">
      <div class="stack identity">
        <div class="row">
          <span class="avatar">
            <img v-if="profile.hasAvatar && !identityClear && !identityFile" :src="picture(profile)" alt="" />
            <UserRound v-else :size="22" />
          </span>
          <input
            ref="profileFile"
            hidden
            type="file"
            accept="image/png,image/jpeg,image/webp"
            @change="chooseImage"
          />
          <button class="secondary" @click="profileFile?.click()">
            <ImagePlus :size="15" />
            更换头像
          </button>
          <span v-if="identityFile" class="muted truncate">{{ identityFile.name }}</span>
          <button
            v-if="identityFile || (profile.hasAvatar && !identityClear)"
            class="icon danger"
            title="移除头像"
            @click="
              () => {
                identityFile = undefined
                identityClear = !!profile?.hasAvatar
              }
            "
          >
            <Trash2 :size="14" />
          </button>
        </div>
        <label>
          称呼
          <input v-model="profile.name" autofocus maxlength="200" />
        </label>
        <label>
          背景与偏好
          <textarea v-model="profile.description" rows="6"></textarea>
        </label>
        <label class="row">
          <input v-model="profile.isDefault" type="checkbox" />
          用作默认身份
        </label>
      </div>
      <template #footer>
        <button @click="profile = undefined">取消</button>
        <button class="primary" :disabled="busy || !profile.name.trim()" @click="saveIdentity">
          <Save :size="15" />
          保存身份
        </button>
      </template>
    </Dialog>
    <Dialog v-if="photo" title="头像" @close="photo = undefined">
      <img :src="picture(photo)" :alt="photo.name" style="width: 100%; max-height: 72vh; object-fit: contain" />
    </Dialog>
    <Dialog v-if="action" :title="action.name" :width="610" @close="action = undefined">
      <div class="stack details">
        <p class="about">{{ summary(action) }}</p>
        <div class="row actions">
          <button class="secondary" @click="edit(action)">
            <PencilLine :size="14" />
            编辑
          </button>
          <button class="secondary" @click="duplicate(action)">
            <CopyPlus :size="14" />
            复制
          </button>
          <button class="secondary" @click="pickCard(action)">
            <FileUp :size="14" />
            替换
          </button>
          <button @click="exportCard(action, 'png')">
            <Download :size="14" />
            PNG
          </button>
          <button @click="exportCard(action, 'json')">
            <Download :size="14" />
            JSON
          </button>
          <button v-if="action.hasAvatar" @click="photo = action">查看头像</button>
          <button @click="copy(action.name)">复制名称</button>
          <button @click="asPersona(action)">用作身份</button>
          <button v-if="action.assistant" @click="setDefault(action)">
            {{ personOptions.defaultAssistant === action.id ? '取消默认' : '设为默认' }}
          </button>
          <button v-if="chats.length" @click="navigate('chat', { thread: chats[0].threadId })">
            继续最近对话
          </button>
          <button class="danger" @click="remove(action)">
            <Trash2 :size="14" />
            删除
          </button>
        </div>
        <h3>历史对话</h3>
        <div v-if="chats.length" class="history">
          <button v-for="c in chats" :key="c.threadId" @click="navigate('chat', { thread: c.threadId })">
            <span class="truncate">{{ c.title }}</span>
            <span v-if="c.archived" class="badge">已归档</span>
            <small>{{ timestamp(c.updatedAt) }}</small>
            <ChevronRight :size="14" />
          </button>
          <p v-if="chatsMore" class="muted">更多会话可在对话历史中查找。</p>
        </div>
        <p class="muted" v-else>{{ reading ? '正在读取…' : translateUI('还没有和这个' + title + '的对话。') }}</p>
      </div>
      <template #footer>
        <button class="secondary" @click="start(action, true)">
          <UsersRound :size="15" />
          设置身份与场景
        </button>
        <button class="primary" :disabled="busy" @click="start(action)">
          <MessageSquarePlus :size="15" />
          开始对话
        </button>
      </template>
    </Dialog>
    <Dialog v-if="unseen" :title="unseen.name" :width="570" @close="unseen = undefined">
      <div class="stack details">
        <p class="about">{{ unseen.instructions }}</p>
        <h3>开场建议</h3>
        <p v-for="s in unseen.starters" :key="s">{{ s }}</p>
      </div>
      <template #footer>
        <button class="primary" :disabled="busy" @click="createTemplate(unseen)">
          <Plus :size="15" />
          添加助手
        </button>
      </template>
    </Dialog>
  </div>
</template>
<style scoped>
.people {
  max-width: 1410px;
}
nav {
  display: flex;
  gap: 12px;
  margin-bottom: 18px;
  border-bottom: 1px solid var(--border);
}
nav button {
  border-radius: 8px 8px 0 0;
  padding: 10px 12px 13px;
  font-weight: 500;
  position: relative;
  color: var(--muted);
}
nav .current {
  color: var(--accent);
}
nav .current:after {
  content: '';
  position: absolute;
  height: 2px;
  background: currentColor;
  left: 3px;
  right: 3px;
  bottom: -1px;
}
nav button span {
  font-size: 12px;
  background: var(--soft);
  min-width: 20px;
  border-radius: 9px;
  padding: 2px 5px;
}
.filter {
  position: relative;
  width: min(355px, 48%);
  margin-right: auto;
}
.filter svg {
  position: absolute;
  top: 10px;
  left: 11px;
  color: var(--muted);
}
.filter input {
  padding-left: 32px;
}
.controls {
  margin: 0 0 20px;
  gap: 9px;
}
.controls button {
  font-size: 13px;
  color: var(--muted);
}
.controls .selected {
  background: var(--tint);
  color: var(--accent);
  border-color: var(--accent);
}
.controls select {
  width: auto;
  min-width: 120px;
  max-width: 24%;
}
.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(288px, 100%), 1fr));
  gap: 15px;
}
.card {
  display: flex;
  flex-direction: column;
  min-width: 0;
  padding: 17px 18px 12px;
  gap: 13px;
  transition: border-color 0.18s;
}
.card:hover {
  border-color: color-mix(in srgb, var(--accent) 42%, var(--border));
}
.top {
  min-width: 0;
  gap: 11px;
}
.avatar {
  display: grid;
  place-items: center;
  width: 44px;
  height: 44px;
  border-radius: 13px;
  background: var(--tint);
  color: var(--accent);
  font-size: 23px;
  overflow: hidden;
  padding: 0;
  flex: none;
}
.avatar.portrait {
  width: 50px;
  height: 70px;
}
.avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.name {
  display: grid;
  min-width: 0;
  gap: 4px;
  text-align: left;
  justify-content: stretch;
  padding: 0;
  flex: 1;
}
.name:hover,
.description:hover {
  background: none;
}
.name b {
  font-weight: 580;
  font-size: 15px;
}
.name small,
.star,
footer .icon,
.description,
.history small {
  color: var(--muted);
}
.name small,
.history small {
  font-size: 12px;
}
.star.marked {
  color: var(--warning);
}
.description {
  white-space: normal;
  text-align: left;
  display: block;
  padding: 0;
  font-size: 13px;
  line-height: 1.75;
  overflow-wrap: anywhere;
  margin: 0;
  min-height: 46px;
}
.description span {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
footer {
  margin-top: auto;
  border-top: 1px solid var(--border);
  padding-top: 10px;
}
footer button {
  font-size: 13px;
}
footer .start {
  color: var(--accent);
  font-weight: 520;
  margin-left: -9px;
  padding: 7px 9px;
}
footer .row {
  gap: 2px;
}
.empty {
  display: grid;
  min-height: 345px;
  align-content: center;
  justify-items: center;
  gap: 13px;
  text-align: center;
}
.empty .avatar {
  width: 56px;
  height: 56px;
  border-radius: 16px;
}
.empty p,
.details .muted {
  font-size: 13px;
  line-height: 1.7;
  color: var(--muted);
}
.empty button {
  margin-top: 7px;
}
.error {
  color: var(--danger);
  margin-bottom: 12px;
}
.identity label:not(.row) {
  display: grid;
  gap: 7px;
}
.identity,
.details {
  font-size: 13px;
  min-width: 0;
}
.details .about {
  font-size: 14px;
  white-space: pre-wrap;
  line-height: 1.75;
  max-height: 220px;
  overflow: auto;
  user-select: text;
  overflow-wrap: anywhere;
}
.actions {
  flex-wrap: wrap;
  gap: 7px;
  border-bottom: 1px solid var(--border);
  padding-bottom: 16px;
}
.actions button {
  padding: 7px 10px;
}
.history {
  max-height: 265px;
  overflow: auto;
}
.history button {
  width: 100%;
  justify-content: flex-start;
  padding: 10px 8px;
}
.history .truncate {
  text-align: left;
  margin-right: auto;
}
@container (max-width:710px) {
  .tools button {
    font-size: 13px;
  }
  .controls {
    flex-wrap: wrap;
  }
  .page-head {
    flex-wrap: wrap;
  }
  .grid {
    grid-template-columns: repeat(auto-fill, minmax(min(244px, 100%), 1fr));
  }
  .filter {
    min-width: 190px;
  }
}
</style>
