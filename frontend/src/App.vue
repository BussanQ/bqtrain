<script setup lang="ts">
import { profile, profileName, refreshProfile, setProfile } from './profile'
import ProfileImage from './workspace/ProfileImage.vue'
import WorkspaceTour from './workspace/WorkspaceTour.vue'
import { refreshVoice, clearVoice } from './chat/voiceOptions'
import { pictureView } from './chat/pictures'
import { resourceMenu, resourceScope, resetResourceMenu } from './chat/resourceMenu'
import { computed, nextTick, onMounted, onUnmounted, ref, watch, defineAsyncComponent } from 'vue'
import {
  ArrowUpRight,
  Check,
  ChevronLeft,
  ChevronRight,
  CircleAlert,
  Command,
  Info,
  Loader2,
  PanelLeft,
  Search,
  Snowflake,
  X,
  MessageSquare,
  RotateCw,
  Settings2,
  AudioLines,
  Video,
  WandSparkles,
} from 'lucide-vue-next'
import {
  api,
  alertError,
  connected,
  dismiss,
  engine,
  navigate,
  refreshState,
  route,
  toasts,
  toastHosts,
} from './api'
import { live, prefs, refreshLive } from './preferences'
import { refreshAppearance, clearAppearance, appearance, season, quickStyle, watchSeason } from './appearance'
import FloatingMonitor from './workspace/FloatingMonitor.vue'
import { gpuReadings } from './workspace/monitorMath'
import PersonalMenu from './workspace/PersonalMenu.vue'
import { visibleGroups, pages, overflowPages, targets, views } from './navigation'
import ServicePrompt from './workspace/ServicePrompt.vue'
import BrowserPanel from './chat/BrowserPanel.vue'
import {
  panel as browserPanel,
  browserEnabled,
  changeView,
  tabCommand,
  resetBrowserTabs,
  openPanel,
} from './chat/browser'
import { label } from './language'
import { toastCorner } from './display'
import { useAppUpdates, availableVersion } from './workspace/appUpdates'
import { useEngineReminders, availableUpdates } from './workspace/reminders'
import {
  shortcutKeys,
  displayKey,
  captureKeys,
  dispatchCommand,
  editable,
  shortcutFor,
  stroke,
  refreshCommands,
  clearCommands,
} from './shortcuts'
import PageFind from './workspace/PageFind.vue'
import { browserMode, signOut, user, restricted, folderRequest } from './web'
import ServerFolderDialog from './models/ServerFolderDialog.vue'
import Activity from './workspace/Activity.vue'

const error = ref('')
const loading = computed(() => !error.value && (!engine.value || engine.value.phase === 'starting'))
const current = computed(() => pages.find((p) => p.id === route.page) || pages[0])
const currentParent = computed(() => pages.find((p) => p.children?.some((child) => child.id === route.page)))
function activeNav(id: string) {
  return (
    id === route.page ||
    (id === currentParent.value?.id && prefs.collapsedMenus[id]) ||
    (id === 'more' && overflowPages.value.some((page) => page.id === route.page))
  )
}
const needsService = computed(() => current.value.id !== 'runtime' && !connected())
const sessionKey = computed(() => [engine.value?.base, engine.value?.phase].join(':'))
const trainingLabel = computed(() => {
  const job = live.training
  if (!prefs.requestStats || !job) return ''
  return (job.total_steps ?? 0) > 0
    ? label(job.label) + ' · ' + (job.step || 0) + ' / ' + job.total_steps
    : label(job.label) + ' · ' + label('准备中')
})
const pane = ref<HTMLElement>()
const finding = ref(false)
const tour = ref(false)
watch(resourceScope, () => resetResourceMenu(true), { flush: 'sync' })
watch(
  () => route.key,
  () => {
    resetResourceMenu()
    finding.value = false
    tour.value = route.params.tour === '1'
  }
)
watch(
  [() => (connected() ? engine.value?.base : ''), () => user.value?.id],
  ([base]) => {
    clearCommands()
    resetBrowserTabs()
    clearAppearance()
    if (base) void refreshAppearance().catch(alertError)
    if (base) void refreshCommands().catch(() => {})
  },
  { immediate: true }
)
const palette = ref(false),
  term = ref(''),
  search = ref<HTMLInputElement>(),
  selected = ref(0)
const threads = ref<{ id: string; title: string }[]>([])
const history = ref<{ page: string; params: Record<string, string> }[]>([])
const index = ref(-1)
let travel = false
const folded = computed(() => prefs.folded)
const mac = computed(() => !browserMode && engine.value?.platform === 'darwin')
const gpu = computed(() => gpuReadings(live.system, live.failed)[0])
const phaseNames = {
  running: '已连接',
  starting: '启动中',
  stopping: '停止中',
  installing: '安装中',
  error: '启动失败',
  stopped: '未连接',
}
const status = computed(() => label(engine.value ? phaseNames[engine.value.phase] : '准备中'))
const systemName = computed(() =>
  browserMode ? user.value?.name + ' · ' + label('网页版') : label('本机 Go 网关')
)
const backend = computed(() => String(live.hw?.device_backend || live.system?.device_backend || '').toUpperCase())
const links = computed(() => {
  const q = term.value.trim().toLowerCase()
  return [
    ...pages.map((p) => ({ ...p, act: () => navigate(p.id) })),
    ...targets.map((p) => ({ ...p, title: label(p.title), act: () => navigate('settings', { tab: p.tab }) })),
    {
      id: 'voice',
      icon: AudioLines,
      title: '语音与音频',
      keywords: 'audio',
      act: () => navigate('media', { type: 'audio' }),
    },
    {
      id: 'video',
      icon: Video,
      title: '视频生成',
      keywords: 'video 图片转视频',
      act: () => navigate('media', { type: 'video' }),
    },
    {
      id: 'restyle',
      icon: WandSparkles,
      title: '视频风格迁移',
      keywords: 'restyle cosmos 视频 边缘',
      act: () => navigate('media', { type: 'restyle' }),
    },
    ...threads.value.map((t) => ({
      id: 'thread' + t.id,
      icon: MessageSquare,
      title: t.title || '新对话',
      keywords: '历史对话',
      act: () => navigate('chat', { thread: t.id }),
    })),
  ].filter(
    (p) =>
      (!restricted.value || !['voice', 'video', 'restyle'].includes(p.id)) &&
      (p.title + p.keywords + p.id).toLowerCase().includes(q)
  )
})
async function showPalette() {
  palette.value = true
  term.value = ''
  selected.value = 0
  await nextTick()
  search.value?.focus()
  const key = sessionKey.value
  if (connected())
    try {
      const items = (await api('/api/chat/threads')).threads ?? []
      if (key === sessionKey.value) threads.value = items
    } catch {}
}
function closeMenu() {
  palette.value = false
}
function select(i: number) {
  const item = links.value[i]
  if (item) {
    closeMenu()
    item.act()
  }
}
function back(delta: number) {
  const next = history.value[index.value + delta]
  if (next) {
    travel = true
    index.value += delta
    navigate(next.page, { ...next.params })
  }
}
function shortcut(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229 || e.defaultPrevented) return
  const capture = captureKeys.value
  if (capture) {
    if (e.key === 'Tab' && !e.altKey && !e.ctrlKey && !e.metaKey) {
      capture('Escape', e)
      return
    }
    e.preventDefault()
    e.stopImmediatePropagation()
    if (!e.repeat) capture(stroke(e, true), e)
    return
  }
  const id = shortcutFor(e)
  if (document.querySelector('dialog[open], [aria-modal="true"]')) return
  if (id === 'openCommandPalette') {
    e.preventDefault()
    if (palette.value) closeMenu()
    else showPalette()
    return
  }
  if (palette.value) {
    if (e.key === 'Escape') {
      closeMenu()
      return
    }
    if (e.key === 'Enter') {
      e.preventDefault()
      select(selected.value)
    }
    if (['ArrowDown', 'ArrowUp'].includes(e.key) && links.value.length) {
      e.preventDefault()
      selected.value = (selected.value + (e.key === 'ArrowUp' ? -1 : 1) + links.value.length) % links.value.length
      document.getElementById('bq-choice-' + selected.value)?.scrollIntoView({ block: 'nearest' })
    }
    return
  }
  if (!id || e.repeat || id === 'sendMessage') return
  if (
    editable(e) &&
    [
      'toggleSidebar',
      'approveToolRequest',
      'declineToolRequest',
      'selectAllChats',
      'deleteSelectedChats',
    ].includes(id)
  )
    return
  if (id === 'stopGeneration' && finding.value) {
    finding.value = false
    e.preventDefault()
    return
  }
  if (dispatchCommand(id, e)) {
    e.preventDefault()
    e.stopPropagation()
    return
  }
  const destinations: Record<string, string> = {
    switchToChat: 'chat',
    switchToProjects: 'projects',
    switchToHub: 'models',
    switchToTrain: 'train',
    switchToRuns: 'runs',
    switchToLibrary: 'library',
    switchToMonitor: 'monitor',
    switchToRecipes: 'recipes',
    switchToExport: 'export',
    switchToVideo: 'media',
    switchToAudio: 'media',
    switchToImages: 'media',
  }
  if (id in destinations) {
    const next = destinations[id]
    if (!pages.some((p) => p.id === next)) return
    navigate(
      next,
      next === 'media'
        ? { type: id === 'switchToAudio' ? 'audio' : id === 'switchToVideo' ? 'video' : 'image' }
        : {}
    )
  } else
    switch (id) {
      case 'toggleSidebar':
        prefs.folded = !prefs.folded
        break
      case 'openSettings':
        navigate('settings')
        break
      case 'openKeyboardShortcuts':
        navigate('settings', { tab: 'shortcuts' })
        break
      case 'findInPage':
        finding.value = true
        nextTick(() => document.querySelector<HTMLInputElement>('.page-find input')?.select())
        break
      case 'newChat':
        navigate('chat', { new: '1' })
        break
      case 'newTemporaryChat':
        navigate('chat', { temporary: '1' })
        break
      case 'newStandaloneChat':
        navigate('chat', { standalone: '1' })
        break
      case 'searchChats':
        navigate('chat', { history: '1' })
        break
      case 'toggleApiMonitor':
        if (!pages.some((p) => p.id === 'requests')) return
        if (route.page === 'requests' && index.value > 0) back(-1)
        else navigate(route.page === 'requests' ? 'chat' : 'requests')
        break
      case 'newBrowserTab':
      case 'reopenBrowserTab':
        if (!browserEnabled.value) return
        void tabCommand(id === 'reopenBrowserTab').catch(alertError)
        break
      case 'toggleBrowserFullView':
        if (!browserEnabled.value) return
        if (!browserPanel.visible)
          void openPanel()
            .then(() => {
              if (!browserPanel.full) return changeView()
            })
            .catch(alertError)
        else void changeView().catch(alertError)
        break
      case 'logOut':
        if (!browserMode) return
        if (window.confirm(label('确定退出当前登录？'))) void signOut().catch(alertError)
        break
      default:
        return
    }
  e.preventDefault()
  e.stopPropagation()
}
watch(term, () => (selected.value = 0))
if (pages.some((p) => p.id === prefs.landing)) route.page = prefs.landing
if (browserMode) {
  const [key, id, action] = location.pathname.slice(1).split('/')
  const aliases: Record<string, string> = {
    hub: 'models',
    images: 'media',
    audio: 'media',
    video: 'media',
    'data-recipes': 'recipes',
    'api-monitor': 'requests',
    'change-password': 'settings',
  }
  const target = aliases[key] || key
  if (pages.some((p) => p.id === target)) {
    route.page = target
    route.params = Object.fromEntries(new URLSearchParams(location.search))
    if (target === 'media' && key !== 'media') route.params.type = key === 'images' ? 'image' : key
    if (key === 'change-password') route.params.tab = 'accounts'
    if (id && ['characters', 'recipes'].includes(target))
      Object.assign(route.params, { id: decodeURIComponent(id), mode: action || '' })
  }
}
watch(
  () => route.key,
  () => {
    // Drop the retired tab before saving browser and in-app navigation history.
    if (route.page === 'settings' && route.params.tab === 'developer') delete route.params.tab
    if (browserMode) {
      const params = new URLSearchParams()
      for (const key of ['tab', 'type', 'mode', 'thread', 'id', 'run'])
        if (route.params[key]) params.set(key, route.params[key])
      window.history.replaceState(null, '', '/' + route.page + (params.size ? '?' + params : ''))
    }
    const parent = currentParent.value
    if (parent && prefs.collapsedMenus[parent.id]) prefs.collapsedMenus[parent.id] = false
    if (!travel) {
      const previous = history.value[index.value]
      if (
        !previous ||
        previous.page !== route.page ||
        JSON.stringify(previous.params) !== JSON.stringify(route.params)
      ) {
        history.value = history.value.slice(0, index.value + 1)
        history.value.push({ page: route.page, params: { ...route.params } })
        if (history.value.length > 80) history.value.shift()
        index.value = history.value.length - 1
      }
    }
    travel = false
    if (pane.value) pane.value.scrollTop = 0
    closeMenu()
  },
  { immediate: true, flush: 'sync' }
)
watch(sessionKey, () => {
  Object.assign(live, { system: null, details: null, training: null, hw: null, failed: false })
  threads.value = []
  if (engine.value?.base) refreshLive(true)
})
let timer = 0,
  liveTimer = 0
let unsubscribe: (() => void) | undefined
async function check() {
  clearTimeout(timer)
  try {
    await refreshState()
    error.value = ''
  } catch (e) {
    error.value = String(e)
  }
  timer = window.setTimeout(check, connected() ? 4500 : 800)
}
function checkLive() {
  if (!document.hidden && prefs.requestStats) void refreshLive()
}
useEngineReminders()
useAppUpdates()
const ResourceMenu = defineAsyncComponent(() => import('./chat/ResourceMenu.vue'))
const ImageViewer = defineAsyncComponent(() => import('./chat/ImageViewer.vue'))
const stopSeasonClock = watchSeason()
function hideSeason() {
  if (route.page === 'settings' && route.params.tab === 'appearance') {
    appearance.season_link = false
    return
  }
  quickStyle({ season_link: false }).catch(alertError)
}
watch(() => prefs.requestStats, checkLive)
watch(
  [() => (connected() ? engine.value?.base : ''), () => user.value?.id],
  ([base]) => {
    setProfile()
    if (base) void refreshProfile().catch(() => {})
  },
  { immediate: true }
)
watch(
  [() => connected() && !restricted.value, () => user.value?.id],
  ([ready]) => {
    if (ready) void refreshVoice().catch(() => {})
    else clearVoice()
  },
  { immediate: true }
)
onMounted(() => {
  check()
  liveTimer = window.setInterval(checkLive, 9000)
  document.addEventListener('visibilitychange', checkLive)
  window.addEventListener('keydown', shortcut, true)
  unsubscribe = window.runtime?.EventsOn('navigate', (page, params) => navigate(page, params || {}))
  window.go?.main.App.NavigationReady?.().catch(alertError)
})
onUnmounted(() => {
  stopSeasonClock()
  clearTimeout(timer)
  clearInterval(liveTimer)
  document.removeEventListener('visibilitychange', checkLive)
  unsubscribe?.()
  window.removeEventListener('keydown', shortcut, true)
})
</script>

<template>
  <div class="shell" :class="{ folded, mac }">
    <aside class="rail">
      <div class="rail-top">
        <div v-if="season && appearance.season_lights && !folded" class="season-lights" aria-hidden="true">
          <i v-for="n in 9" :key="n" />
        </div>
        <button
          class="icon fold-btn"
          :title="folded ? '展开导航栏' : '收起导航栏'"
          @click="prefs.folded = !folded"
        >
          <PanelLeft :size="17" />
        </button>
      </div>
      <button class="brand" title="BQTrain" @click="navigate('chat')">
        <img src="/mark.svg" width="29" alt="" />
        <strong>BQTrain</strong>
      </button>
      <button class="search-trigger" title="搜索功能与对话" @click="showPalette">
        <Search :size="16" />
        <span>搜索</span>
        <kbd v-if="shortcutKeys('openCommandPalette')[0]">
          {{ displayKey(shortcutKeys('openCommandPalette')[0]) }}
        </kbd>
      </button>
      <div class="season-link" v-if="season && appearance.season_link">
        <button title="季节主题" @click="navigate('settings', { tab: 'appearance', section: 'season' })">
          <Snowflake :size="15" />
          <span v-if="!folded">季节主题</span>
        </button>
        <button class="icon" v-if="!folded" title="从侧边栏隐藏季节主题" @click="hideSeason">
          <X :size="13" />
        </button>
      </div>
      <nav aria-label="主导航">
        <div v-for="group in visibleGroups" :key="group.name" class="rail-group">
          <div class="group-label">{{ label(group.name) }}</div>
          <template v-for="p in group.items" :key="p.id">
            <div class="nav-row">
              <button
                class="nav-btn"
                :title="p.title"
                :data-nav="p.id"
                :class="{ active: activeNav(p.id) }"
                :aria-current="p.id === route.page ? 'page' : undefined"
                @click="navigate(p.id)"
              >
                <component :is="p.icon" :size="17" />
                <span>{{ p.title }}</span>
                <i v-if="p.id === 'train' && trainingLabel" class="led active-led"></i>
              </button>
              <button
                v-if="p.children"
                class="nav-toggle"
                :title="(prefs.collapsedMenus[p.id] ? '展开' : '收起') + p.title + '子菜单'"
                :aria-controls="'submenu-' + p.id"
                :aria-expanded="!prefs.collapsedMenus[p.id]"
                @click="prefs.collapsedMenus[p.id] = !prefs.collapsedMenus[p.id]"
              >
                <ChevronRight :size="14" />
              </button>
            </div>
            <div
              v-if="p.children"
              v-show="!prefs.collapsedMenus[p.id]"
              :id="'submenu-' + p.id"
              class="nav-children"
              role="group"
              :aria-label="p.title + '子菜单'"
            >
              <button
                v-for="child in p.children"
                :key="child.id"
                class="nav-btn"
                :title="child.title"
                :class="{ active: child.id === route.page }"
                :aria-current="child.id === route.page ? 'page' : undefined"
                @click="navigate(child.id)"
              >
                <component :is="child.icon" :size="15" />
                <span>{{ child.title }}</span>
              </button>
            </div>
          </template>
        </div>
      </nav>
      <footer>
        <button
          class="nav-btn"
          :class="{ active: route.page === 'settings' }"
          title="设置"
          data-nav="settings"
          @click="navigate('settings')"
        >
          <Settings2 :size="17" />
          <span>设置</span>
        </button>
        <button
          class="connection"
          :title="systemName + ' · ' + status"
          @click="browserMode ? navigate('settings', { tab: 'accounts' }) : navigate('runtime')"
        >
          <span class="connicon">
            <i
              class="led"
              :class="{
                'active-led': connected() && !live.failed,
                failed: engine?.phase === 'error' || live.failed,
              }"
            />
          </span>
          <span class="label">
            <b>{{ systemName }}</b>
            <small>
              {{ live.failed ? '服务繁忙' : status }}{{ connected() && backend ? ' · ' + backend : '' }}
            </small>
          </span>
          <ChevronRight :size="15" />
        </button>
      </footer>
    </aside>
    <main>
      <header class="topbar">
        <button class="icon" title="后退" :disabled="index < 1" @click="back(-1)">
          <ChevronLeft :size="17" />
        </button>
        <button class="icon" title="前进" :disabled="index >= history.length - 1" @click="back(1)">
          <ChevronRight :size="17" />
        </button>
        <div class="divider" />
        <b>{{ current.title }}</b>
        <div class="grow"></div>
        <button v-if="trainingLabel" class="badge train-pill" @click="navigate('train')">
          <Loader2 class="spin" :size="14" />
          {{ trainingLabel }}
        </button>
        <button
          v-if="prefs.requestStats && live.system"
          class="sys"
          @click="navigate('monitor')"
          :title="gpu?.name || '系统监控'"
        >
          <span>CPU {{ Math.round(live.system.cpu?.usage_percent || 0) }}%</span>
          <span v-if="gpu">GPU {{ gpu.utilization == null ? '—' : Math.round(gpu.utilization) + '%' }}</span>
          <span class="mem">
            <i><b :style="{ width: (live.system.memory?.percent_used || 0) + '%' }"></b></i>
            内存 {{ Math.round(live.system.memory?.percent_used || 0) }}%
          </span>
        </button>
        <div class="divider" v-if="connected()"></div>
        <button v-if="browserMode" class="secondary" @click="signOut()">退出登录</button>
        <button
          v-if="profile"
          class="profile-button"
          :title="profileName"
          aria-label="个人资料与统计"
          @click="navigate('settings', { tab: 'profile' })"
        >
          <ProfileImage v-if="profile.picture !== 'none'" :data="profile" :size="26" />
          <span v-else class="truncate">{{ profileName }}</span>
        </button>
        <PersonalMenu v-if="profile" />
        <button
          v-if="connected() && availableVersion"
          class="icon"
          title="BQTrain 有新版本"
          @click="navigate('settings', { tab: 'about' })"
        >
          <RotateCw :size="15" />
          {{ availableVersion }}
        </button>
        <button
          v-if="connected() && Object.keys(availableUpdates).length"
          class="icon"
          title="待更新的引擎"
          @click="navigate('settings', { tab: 'general', section: 'updates' })"
        >
          <RotateCw :size="15" />
          {{ Object.keys(availableUpdates).length }}
        </button>
        <Activity v-if="connected()" :key="sessionKey" />
      </header>
      <PageFind v-if="finding" :pane="pane" @close="finding = false" />
      <section class="pane" ref="pane">
        <div class="startup" v-if="error">
          <CircleAlert :size="30" />
          <h2>无法连接桌面服务</h2>
          <p>{{ error }}</p>
          <button class="secondary" @click="check">
            <RotateCw :size="15" />
            重试
          </button>
        </div>
        <div v-else-if="loading && route.page !== 'runtime'" class="startup">
          <img width="60" src="/mark.svg" alt="" />
          <h2>正在启动 BQTrain</h2>
          <p class="row">
            <Loader2 :size="15" class="spin" />
            正在启动本机 Go 网关
          </p>
          <button @click="navigate('runtime')">
            查看启动日志
            <ArrowUpRight :size="14" />
          </button>
        </div>
        <KeepAlive v-else :key="sessionKey" :max="pages.length + 1">
          <ServicePrompt v-if="needsService" :title="current.title" />
          <component v-else :is="views[current.id]" :key="current.id" />
        </KeepAlive>
      </section>
    </main>
    <ImageViewer v-if="pictureView" />
    <ResourceMenu v-if="resourceMenu" :target="resourceMenu" />
    <ServerFolderDialog
      v-if="folderRequest && connected() && user?.owner && !restricted"
      :key="sessionKey"
      v-bind="folderRequest"
    />
    <WorkspaceTour v-if="tour && connected()" @close="tour = false" />
    <FloatingMonitor :key="sessionKey" />
    <BrowserPanel v-if="browserPanel.visible" :key="sessionKey" />
    <div v-if="palette" class="search-bg" @click.self="closeMenu">
      <div class="palette" role="dialog" aria-label="搜索">
        <div class="row palette-input">
          <Search :size="19" />
          <input ref="search" placeholder="搜索功能、设置与对话" v-model="term" />
          <kbd>esc</kbd>
        </div>
        <div class="search-list">
          <button
            v-for="(item, i) of links"
            :key="item.id"
            :id="'bq-choice-' + i"
            :class="{ chosen: i === selected }"
            @click="select(i)"
            @mousemove="selected = i"
          >
            <component :is="item.icon" :size="16" />
            <span class="truncate">{{ item.title }}</span>
            <small v-if="item.id.startsWith('thread')">历史对话</small>
            <span class="grow"></span>
            <span v-if="i === selected">↵</span>
          </button>
          <div v-if="!links.length" class="no-match">未找到匹配项</div>
        </div>
        <div class="palette-foot">
          <Command :size="13" />
          K &nbsp; 搜索
          <span class="grow" />
          ↑ ↓ 选择 &nbsp; ↵ 打开
        </div>
      </div>
    </div>
    <Teleport :to="toastHosts.at(-1) || 'body'">
      <div class="toasts" :class="!toastHosts.length && toastCorner" aria-live="polite">
        <div class="toast" v-for="t in toasts" :class="t.kind" :key="t.id">
          <component :is="t.kind === 'success' ? Check : t.kind === 'error' ? CircleAlert : Info" :size="17" />
          <span>{{ t.message }}</span>
          <button class="icon" @click="dismiss(t.id)" title="关闭"><X :size="14" /></button>
        </div>
      </div>
    </Teleport>
  </div>
</template>
<style scoped>
.shell {
  height: 100%;
  display: grid;
  grid-template-columns: 216px minmax(0, 1fr);
  --bar: 54px;
}
.shell.folded {
  grid-template-columns: 64px minmax(0, 1fr);
}
.rail {
  display: flex;
  flex-direction: column;
  padding: 0 12px;
  background: var(--nav);
  border-right: 1px solid var(--border);
  min-height: 0;
  user-select: none;
  -webkit-user-select: none;
}
.rail-top,
.topbar {
  height: var(--bar);
  flex: none;
  display: flex;
  align-items: center;
  --wails-draggable: drag;
}
.season-link {
  display: flex;
  gap: 4px;
  margin-top: 5px;
}
.season-link button {
  color: var(--accent);
  font-size: 13px;
  height: 29px;
  background: transparent;
}
.season-link button:first-child {
  flex: 1;
  justify-content: flex-start;
  gap: 8px;
}
.season-lights {
  flex: 1;
  height: 14px;
  display: flex;
  gap: 5px;
  margin: 0 8px 12px 0;
  align-items: flex-end;
  justify-content: space-around;
  pointer-events: none;
  border-bottom: 1px solid var(--muted);
  border-radius: 0 0 48% 48%;
}
.season-lights i {
  border-radius: 60%;
  height: 8px;
  width: 6px;
  background: currentColor;
  color: #d55953;
  box-shadow: 0 0 6px currentColor;
  transform: translateY(7px);
}
.season-lights i:nth-child(3n + 2) {
  color: #ebae31;
}
.season-lights i:nth-child(3n) {
  color: #37b599;
}
.season-lights i:first-child,
.season-lights i:last-child {
  transform: translateY(4px);
}
.rail-top {
  justify-content: flex-end;
  color: var(--muted);
}
.brand {
  margin: 1px 0 15px;
  justify-content: flex-start;
  padding: 0 8px;
  gap: 10px;
  align-self: flex-start;
}
.brand strong {
  font-size: 19px;
  font-weight: 680;
  letter-spacing: -0.8px;
}
.brand:hover:not(:disabled) {
  background: transparent;
}
.search-trigger {
  background: var(--surface);
  box-shadow: 0 1px 2px #012e1910;
  border: 1px solid var(--border);
  color: var(--muted);
  height: 34px;
  justify-content: flex-start;
  font-size: 13px;
  padding: 5px 8px 5px 10px;
  gap: 9px;
  margin: 0 1px;
}
.search-trigger:hover:not(:disabled) {
  background: var(--surface);
  border-color: var(--border-strong);
  color: var(--text);
}
.search-trigger kbd {
  margin-left: auto;
  padding: 0 5px;
  background: var(--soft);
  border-color: transparent;
}
nav {
  flex: 1;
  overflow-y: auto;
  scrollbar-width: none;
  min-height: 0;
  padding-bottom: 10px;
}
nav::-webkit-scrollbar {
  display: none;
}
.rail-group {
  margin-top: 17px;
  display: grid;
  gap: 2px;
}
.group-label {
  font-size: 11.5px;
  font-weight: 510;
  color: var(--muted);
  padding: 0 11px 5px;
}
.nav-row {
  position: relative;
  display: flex;
}
.nav-toggle {
  position: absolute;
  inset: 2px 3px 2px auto;
  width: 28px;
  padding: 0;
  color: var(--muted);
  border-radius: 6px;
}
.nav-toggle:hover {
  color: var(--text);
}
.nav-toggle[aria-expanded='true'] svg {
  transform: rotate(90deg);
}
.nav-children {
  display: grid;
  gap: inherit;
  margin-left: 19px;
  padding-left: 8px;
  border-left: 1px solid var(--border);
}
.nav-children .nav-btn {
  font-size: 13px;
  gap: 9px;
}
.nav-btn {
  width: 100%;
  justify-content: flex-start;
  gap: 11px;
  height: 34px;
  font-size: 13.5px;
  color: color-mix(in srgb, var(--text) 83%, var(--muted));
  padding-block: 0;
}
.nav-btn svg {
  color: color-mix(in srgb, var(--muted) 75%, var(--text));
}
.nav-btn:hover:not(:disabled, .active) {
  color: var(--text);
}
.nav-btn.active,
.nav-btn.active:hover {
  background: var(--tint);
  font-weight: 600;
  color: var(--accent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--accent) 9%, transparent);
}
.nav-btn.active svg {
  color: inherit;
  stroke-width: 2;
}
footer {
  padding: 8px 0 12px;
  border-top: 1px solid var(--border);
}
.connection:hover:not(:disabled) .label b {
  color: var(--accent);
}
.connection {
  width: 100%;
  margin-top: 5px;
  gap: 10px;
  justify-content: flex-start;
  text-align: left;
  color: var(--muted);
  padding: 8px 10px;
}
.connicon {
  width: 18px;
  display: grid;
  place-items: center;
}
.led {
  display: block;
  border-radius: 100%;
  width: 7px;
  height: 7px;
  background: var(--muted);
  box-shadow: 0 0 0 4px var(--hover);
}
.led.active-led {
  background: #25a475;
  box-shadow: 0 0 0 4px color-mix(in srgb, #25a475 14%, transparent);
}
.led.failed {
  background: var(--danger);
}
.label {
  flex: 1;
  display: grid;
  gap: 2px;
}
.label b {
  font-size: 12.5px;
  color: var(--text);
  font-weight: 550;
}
.label small {
  font-size: 11.5px;
}
.folded .rail {
  padding-inline: 10px;
}
.folded nav {
  margin-inline: -10px;
  padding-inline: 10px;
}
.folded .nav-toggle {
  right: -9px;
  width: 20px;
}
.folded .nav-children {
  margin: 0;
  padding: 0;
  border-left: none;
  box-shadow: inset 1px 0 var(--border);
}
.folded .nav-row .led {
  position: absolute;
  top: 4px;
  left: 4px;
}
.folded .rail-top,
.folded .nav-btn,
.folded .search-trigger,
.folded .connection {
  justify-content: center;
}
.folded .brand {
  padding-inline: 7px;
}
.folded .rail-group {
  border-top: 1px solid var(--border);
  padding-top: 7px;
  margin-top: 7px;
}
.folded .rail-group:first-child {
  border: none;
}
.folded .group-label,
.folded .connection > .label,
.folded .connection > svg,
.folded .nav-btn span,
.folded .brand strong,
.folded .search-trigger span,
.folded .search-trigger kbd {
  display: none;
}
.mac.folded .rail-top {
  height: 82px;
  align-items: flex-end;
  padding-bottom: 5px;
}
.mac.folded .topbar {
  padding-left: 42px;
}
main {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
}
.topbar {
  background: var(--surface);
  padding: 0 19px;
  border-bottom: 1px solid var(--border);
  color: var(--muted);
  gap: 2px;
  -webkit-user-select: none;
  user-select: none;
}
.profile-button {
  padding: 3px;
  max-width: 112px;
  font-size: 13px;
}
.topbar b {
  color: var(--text);
  font-size: 13px;
  font-weight: 520;
}
.topbar .icon {
  width: 27px;
  height: 28px;
}
.topbar .icon:disabled {
  opacity: 0.35;
}
.divider {
  height: 15px;
  border-right: 1px solid var(--border);
  margin: 0 12px;
}
.grow {
  flex: 1;
}
.sys {
  font-size: 11.5px;
  letter-spacing: 0.02em;
  font-variant-numeric: tabular-nums;
  gap: 14px;
}
.mem {
  display: flex;
  gap: 7px;
  align-items: center;
}
.mem i {
  display: block;
  width: 44px;
  height: 5px;
  border-radius: 4px;
  background: var(--hover);
  overflow: hidden;
}
.mem b {
  display: block;
  height: 100%;
  border-radius: 4px;
  background: var(--accent);
}
.train-pill {
  color: var(--accent);
  background: var(--tint);
  margin-right: 10px;
}
.pane {
  flex: 1;
  min-height: 0;
  overflow: auto;
  container-type: inline-size;
  isolation: isolate;
}
.startup {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 15px;
  height: 100%;
  text-align: center;
}
.startup > p {
  color: var(--muted);
  max-width: 450px;
}
.search-bg {
  position: fixed;
  inset: 0;
  z-index: 4000;
  background: #071e1936;
  backdrop-filter: blur(3px);
  display: flex;
  justify-content: center;
  align-items: flex-start;
  padding-top: 15vh;
}
.palette {
  width: min(550px, 85vw);
  background: var(--surface);
  box-shadow: var(--shadow);
  border: 1px solid var(--border);
  border-radius: 15px;
  overflow: hidden;
  animation: bq-pop 0.16s ease-out;
}
.palette-input {
  padding: 12px 16px;
  color: var(--muted);
  border-bottom: 1px solid var(--border);
}
.palette .palette-input input {
  font-size: 16px;
  background: none;
  color: var(--text);
  border: 0;
  box-shadow: none;
}
.search-list {
  max-height: 51vh;
  overflow: auto;
  padding: 7px;
}
.search-list button {
  width: 100%;
  justify-content: flex-start;
  gap: 11px;
  height: 39px;
}
.search-list button {
  border-radius: 9px;
}
.search-list button.chosen {
  background: var(--tint);
  color: var(--accent);
}
.search-list small {
  color: var(--muted);
}
.palette-foot,
.no-match {
  display: flex;
  align-items: center;
  padding: 10px 16px;
  border-top: 1px solid var(--border);
  font-size: 12px;
  color: var(--muted);
}
.no-match {
  padding: 50px;
  justify-content: center;
  border: 0;
}
.toasts {
  position: fixed;
  z-index: 9999;
  right: 22px;
  bottom: 22px;
  display: grid;
  justify-items: end;
  gap: 8px;
  pointer-events: none;
}
.toasts.above {
  bottom: auto;
  top: 62px;
}
.toasts.left {
  right: auto;
  left: 18px;
  justify-items: start;
}
.toast {
  pointer-events: auto;
  display: flex;
  background: var(--surface);
  align-items: center;
  gap: 10px;
  padding: 8px 8px 8px 15px;
  border-radius: 12px;
  border: 1px solid var(--border);
  max-width: 460px;
  box-shadow: var(--shadow);
  font-size: 13px;
  animation: bq-rise 0.2s ease-out;
}
.toast > svg {
  flex-shrink: 0;
  color: var(--accent);
}
.toast.error > svg {
  color: var(--danger);
}
.toast span {
  max-height: 32vh;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
@media (max-height: 850px) {
  .rail-group {
    margin-top: 12px;
    gap: 1px;
  }
  .nav-btn {
    height: 31px;
  }
  .brand {
    margin-bottom: 11px;
  }
}
@media (max-height: 775px) {
  .rail-group {
    margin-top: 8px;
  }
  .nav-btn {
    height: 29px;
  }
  .group-label {
    padding-bottom: 3px;
  }
  footer {
    padding-block: 5px;
  }
}
:global(.compact) .nav-btn {
  height: 29px;
}
@media (max-height: 718px) {
  .shell {
    --bar: 47px;
  }
  .brand {
    margin-bottom: 5px;
  }
  .rail-group {
    gap: 0;
    margin-top: 6px;
  }
  .rail .nav-btn {
    height: 28px;
  }
  .group-label {
    padding-bottom: 1px;
  }
  .search-trigger {
    height: 31px;
  }
  nav {
    padding-bottom: 4px;
  }
  .mac.folded .rail-top {
    height: 76px;
  }
}
</style>
