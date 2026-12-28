<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch, nextTick } from 'vue'
import {
  Check,
  Copy,
  Download,
  ExternalLink,
  FileText,
  FolderOpen,
  Link,
  MessageSquarePlus,
  PanelRight,
  SquareArrowOutUpRight,
} from 'lucide-vue-next'
import {
  alertError,
  canManageHost,
  confirmAction,
  copy,
  desktop,
  download,
  engine,
  external,
  notify,
  request,
  route,
} from '../api'
import { accountKey, browserMode, remote } from '../web'
import { label } from '../words'
import { browserEnabled, data, openPanel, openPreview, panel } from './browser'
import { chatWithFile, resourceMenu, resourceScope, type Target, type FileTarget } from './resourceMenu'
import { linkName, readResource, readText, previewSource, systemFile, textFile, tabBlob } from './resourceFiles'

const props = defineProps<{ target: Target }>()
const file = computed(() => (props.target.type === 'file' ? props.target.file : undefined))
const url = computed(() => (props.target.type === 'link' ? props.target.url : ''))
const dialog = ref<HTMLDialogElement>()
const nativeFile = computed(
  () => !!file.value?.locator && canManageHost() && !browserMode && !!desktop().WorkspaceFile
)
const preferPanel = computed(() => {
  try {
    return (localStorage.getItem(accountKey('chat-links')) || panel.prefs.options.links) === 'panel'
  } catch {
    return panel.prefs.options.links === 'panel'
  }
})
function place() {
  const el = dialog.value
  if (!el) return
  el.style.left = Math.max(6, Math.min(innerWidth - el.offsetWidth - 6, props.target.x)) + 'px'
  el.style.top = Math.max(6, Math.min(innerHeight - el.offsetHeight - 6, props.target.y)) + 'px'
}
function focusFirst() {
  place()
  dialog.value?.querySelector<HTMLButtonElement>('button:enabled')?.focus({ preventScroll: true })
}
function close() {
  dialog.value?.close()
  if (resourceMenu.value === props.target) resourceMenu.value = undefined
  if (props.target.parent?.isConnected) props.target.parent.focus({ preventScroll: true })
}
function keys(event: KeyboardEvent) {
  const el = dialog.value
  if (!el) return
  if (event.key === 'Escape') {
    event.preventDefault()
    close()
    return
  }
  if (!['Tab', 'Home', 'End', 'ArrowDown', 'ArrowUp'].includes(event.key)) return
  event.preventDefault()
  const list = [...el.querySelectorAll<HTMLButtonElement>('button:enabled')]
  if (!list.length) return
  const i = list.indexOf(document.activeElement as HTMLButtonElement)
  const back = event.key === 'ArrowUp' || (event.key === 'Tab' && event.shiftKey)
  const next =
    event.key === 'Home'
      ? 0
      : event.key === 'End'
        ? list.length - 1
        : (i + list.length + (back ? -1 : 1)) % list.length
  list[next].focus()
}
onMounted(() => {
  dialog.value?.showModal()
  focusFirst()
  window.addEventListener('resize', place)
})
watch(
  () => props.target,
  () => nextTick(focusFirst)
)
onBeforeUnmount(() => {
  window.removeEventListener('resize', place)
  dialog.value?.close()
})

type Guard = () => boolean
async function act(fn: (current: Guard) => void | Promise<void>) {
  const scope = resourceScope(),
    entry = route.key
  close()
  const current = () => scope === resourceScope() && route.key === entry
  try {
    await fn(current)
  } catch (e) {
    if (current()) alertError(e)
  }
}
async function saveLink(current: Guard) {
  const link = url.value
  if (
    !canManageHost() ||
    remote.value ||
    !(await confirmAction(
      label('Go 服务将从公网下载文件，最多 64 MiB，不携带浏览器登录信息。请确认来源可信。') +
        '\n\n' +
        new URL(link).host,
      '链接另存为'
    ))
  )
    return
  if (current()) await download('/api/browser/save-link', linkName(link), { url: link, confirmed: true })
}
async function toggle() {
  const value = preferPanel.value ? 'external' : 'panel'
  await data({ action: 'links', links: value })
  notify(label(value === 'panel' ? '链接将在内置浏览器中打开' : '链接将在外部浏览器中打开'))
}
async function handleFile(action: 'path' | 'reveal' | 'open', f: FileTarget, current: Guard) {
  const call = desktop().WorkspaceFile
  const loc = f.locator
  if (!call || !loc || !nativeFile.value) return
  if (
    action === 'open' &&
    !(await confirmAction(label('请仅用系统默认应用打开可信文件。') + '\n\n' + f.name, '打开文件'))
  )
    return
  if (!current()) return
  const result = await call(action, loc.thread, loc.project || '', loc.path)
  if (current() && action === 'path') await copy(result)
}
async function openTab(f: FileTarget, current: Guard) {
  const blank = window.open('about:blank', '_blank')
  if (!blank) throw new Error('请允许此站点打开新标签页')
  blank.opener = null
  try {
    const content = await readResource(f, request)
    if (!current() || blank.closed) {
      blank.close()
      return
    }
    const path = URL.createObjectURL(tabBlob(content))
    setTimeout(() => URL.revokeObjectURL(path), 60000)
    blank.location.replace(path)
  } catch (e) {
    blank.close()
    throw e
  }
}
async function onFile(action: string, current: Guard) {
  const f = file.value
  if (!f) return
  switch (action) {
    case 'preview':
      return f.preview?.()
    case 'save':
      return download(f.url, f.name)
    case 'contents': {
      const text = await readText(f, request)
      if (current()) await copy(text)
      return
    }
    case 'browser': {
      const src = previewSource(f, await readText(f, request, 2))
      if (current()) openPreview(src.source, src.kind)
      return
    }
    case 'tab':
      return openTab(f, current)
    case 'chat': {
      const attachment = await readResource(f, request)
      if (current()) chatWithFile(attachment)
      return
    }
    case 'path':
    case 'reveal':
    case 'open':
      return handleFile(action, f, current)
  }
}
const choose = (action: string) => act((current) => onFile(action, current))
</script>
<template>
  <Teleport to="body">
    <dialog
      ref="dialog"
      class="resource-menu"
      :aria-label="file ? '文件操作' : '链接操作'"
      role="menu"
      @keydown.stop="keys"
      @cancel.prevent="close"
      @click.self="close"
      @contextmenu.prevent.stop
    >
      <div v-if="url">
        <div class="truncate heading" :title="url">{{ url }}</div>
        <button role="menuitem" v-if="browserEnabled" @click="act(() => openPanel(url))">
          <PanelRight />
          在内置浏览器中打开
        </button>
        <button role="menuitem" @click="act(() => external(url))">
          <ExternalLink />
          在外部浏览器中打开
        </button>
        <button role="menuitem" @click="act(() => copy(url))">
          <Link />
          复制链接
        </button>
        <button role="menuitem" v-if="canManageHost() && !remote" @click="act(saveLink)">
          <Download />
          链接另存为…
        </button>
        <button
          v-if="browserEnabled"
          role="menuitemcheckbox"
          :aria-checked="preferPanel"
          class="separate"
          @click="act(toggle)"
        >
          <Check :style="{ visibility: preferPanel ? 'visible' : 'hidden' }" />
          始终在内置浏览器中打开链接
        </button>
      </div>
      <div v-else-if="file">
        <div class="truncate heading" :title="file.name">{{ file.name }}</div>
        <button v-if="file.preview" role="menuitem" @click="choose('preview')">
          <FileText />
          打开文件
        </button>
        <button v-if="nativeFile && systemFile(file)" role="menuitem" @click="choose('open')">
          <ExternalLink />
          用默认应用打开
        </button>
        <button
          v-if="browserEnabled && textFile(file) && (file.size || 0) <= 2 * 1024 ** 2"
          role="menuitem"
          @click="choose('browser')"
        >
          <PanelRight />
          在内置浏览器中预览
        </button>
        <button
          v-if="
            browserMode &&
            (file.size || 0) <= 64 * 1024 ** 2 &&
            (textFile(file) || /^(image|audio|video)\//.test(file.contentType || ''))
          "
          role="menuitem"
          @click="choose('tab')"
        >
          <SquareArrowOutUpRight />
          在新标签页中查看
        </button>
        <button
          v-if="(file.size || 0) <= (file.contentType?.startsWith('video/') ? 64 : 24) * 1024 ** 2"
          role="menuitem"
          @click="choose('chat')"
        >
          <MessageSquarePlus />
          添加到新对话
        </button>
        <button role="menuitem" class="separate" @click="choose('save')">
          <Download />
          另存为…
        </button>
        <button
          v-if="textFile(file) && (file.size || 0) <= 4 * 1024 ** 2"
          role="menuitem"
          @click="choose('contents')"
        >
          <Copy />
          复制文件内容
        </button>
        <button v-if="nativeFile" role="menuitem" @click="choose('path')">
          <Link />
          复制路径
        </button>
        <button v-if="nativeFile" role="menuitem" @click="choose('reveal')">
          <FolderOpen />
          {{
            engine?.platform === 'darwin'
              ? '在访达中显示'
              : engine?.platform === 'windows'
                ? '在资源管理器中显示'
                : '在文件夹中显示'
          }}
        </button>
      </div>
    </dialog>
  </Teleport>
</template>
<style scoped>
.resource-menu {
  position: fixed;
  inset: auto;
  margin: 0;
  padding: 0;
  width: min(275px, calc(100vw - 12px));
  max-width: calc(100vw - 12px);
  max-height: calc(100dvh - 12px);
  overflow: auto;
  color: var(--text);
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 12px;
  box-shadow: var(--shadow);
  overscroll-behavior: contain;
}
.resource-menu::backdrop {
  background: transparent;
}
.resource-menu > div {
  padding: 5px;
}
.heading {
  font-size: 12px;
  line-height: 1.5;
  color: var(--muted);
  margin: 5px 10px;
  direction: ltr;
}
button {
  display: flex;
  align-items: center;
  text-align: left;
  justify-content: flex-start;
  white-space: normal;
  min-height: 34px;
  width: 100%;
  border-radius: 6px;
  font-size: 13px;
  padding: 7px 10px;
  gap: 10px;
}
button:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: -2px;
}
button :deep(svg) {
  width: 15px;
  height: 15px;
  flex-shrink: 0;
  color: var(--muted);
}
.separate {
  margin-top: 5px;
  border-top: 1px solid var(--border);
}
</style>
