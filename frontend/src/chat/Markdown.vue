<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { linkActions } from './resourceMenu'
import { link, openPreview } from './browser'
import { copy, alertError } from '../api'
import { chatDisplay } from './conversation'
import { label, locale } from '../language'
import { renderMarkdown } from './markdown'

const props = defineProps<{ text: string; streaming?: boolean }>()
const html = ref('')
let timer: ReturnType<typeof setTimeout> | undefined

function render() {
  timer = undefined
  html.value = renderMarkdown(props.text)
}
watch(
  () => [props.text, props.streaming, locale.value],
  () => {
    if (!props.streaming || !html.value) {
      clearTimeout(timer)
      render()
    } else if (!timer) timer = setTimeout(render, 75)
  },
  { immediate: true }
)
onBeforeUnmount(() => clearTimeout(timer))
function click(e: MouseEvent) {
  const el = e.target as HTMLElement
  const anchor = el.closest('a')
  if (anchor) {
    e.preventDefault()
    const url = anchor.getAttribute('href')
    if (url) void link(url).catch(alertError)
  }
  const action = el.closest('button')
  if (action) {
    const block = el.closest('.snippet')
    const code = block?.querySelector('code')?.textContent || ''
    if (action.classList.contains('fold-action')) {
      const expanded = !!block?.classList.toggle('unfolded')
      action.textContent = label(expanded ? '折叠代码' : '展开代码')
      action.setAttribute('aria-expanded', String(expanded))
    } else if (action.classList.contains('preview-action'))
      openPreview(code, block?.querySelector('.code-head span')?.textContent || 'html')
    else void copy(code)
  }
}
function preview(e: MouseEvent) {
  const anchor = (e.target as HTMLElement).closest('a')
  if (!anchor) return
  if (!chatDisplay.showLinkPreviews) {
    anchor.removeAttribute('title')
    return
  }
  const url = anchor.getAttribute('href')
  if (url) anchor.setAttribute('title', url.slice(0, 500))
}
</script>

<template>
  <div
    class="markdown"
    :class="{ folded: chatDisplay.collapseHtml }"
    @contextmenu="linkActions($event)"
    @mouseover="preview"
    @click="click"
    @auxclick.prevent
    v-html="html"
  ></div>
</template>

<style scoped>
.markdown:not(.folded) :deep(.fold-action),
.markdown.folded :deep(.html-snippet:not(.unfolded) pre) {
  display: none;
}
.markdown {
  font-size: 15px;
  line-height: 1.78;
  overflow-wrap: anywhere;
  min-width: 0;
  user-select: text;
}
.markdown :deep(:is(p, blockquote, ul, ol, pre, .snippet, table)) {
  margin: 0.7em 0;
}
.markdown :deep(:is(h1, h2, h3, h4, h5, h6)) {
  line-height: 1.42;
  margin: 1.15em 0 0.5em;
}
.markdown :deep(h1) {
  font-size: 1.35em;
}
.markdown :deep(h2) {
  font-size: 1.18em;
}
.markdown :deep(h3) {
  font-size: 1.05em;
}
.markdown :deep(:is(ul, ol)) {
  padding-left: 1.45em;
}
.markdown :deep(li) {
  padding-left: 0.2em;
  margin: 0.2em 0;
}
.markdown :deep(:is(ul, ol) :is(ul, ol, p)) {
  margin: 0.25em 0;
}
.markdown :deep(hr) {
  border: 0;
  border-top: 1px solid var(--border);
  margin: 1.4em 0;
}
.markdown :deep(a) {
  color: var(--accent);
  text-decoration: underline;
  text-underline-offset: 3px;
  cursor: pointer;
}
.markdown :deep(blockquote) {
  padding: 0.25em 1em;
  color: var(--muted);
  border-left: 3px solid var(--accent);
  background: var(--soft);
}
.markdown :deep(code) {
  padding: 0.13em 0.3em;
  font: 0.9em/1.65 var(--mono);
  border-radius: 5px;
  background: var(--soft);
}
.markdown :deep(pre) {
  overflow-x: auto;
  padding: 12px 16px;
  white-space: pre;
  margin: 0;
}
.markdown :deep(pre code) {
  padding: 0;
  background: none;
}
.markdown :deep(.snippet) {
  border: 1px solid var(--border);
  background: var(--surface);
  overflow: hidden;
  border-radius: 12px;
}
.markdown :deep(.code-head) {
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: 12px;
  background: var(--soft);
  color: var(--muted);
  padding: 4px 6px 4px 14px;
}
.markdown :deep(.code-head button) {
  font-size: 12px;
  padding: 4px 8px;
  color: var(--muted);
}
.markdown :deep(.code-head button:hover) {
  color: var(--accent);
}
.markdown :deep(table) {
  display: block;
  max-width: 100%;
  overflow: auto;
  border-collapse: collapse;
  font-size: 14px;
}
.markdown :deep(:is(th, td)) {
  padding: 6px 12px;
  border: 1px solid var(--border);
  min-width: 78px;
}
.markdown :deep(th) {
  background: var(--soft);
  text-align: left;
}
.markdown :deep(> :first-child) {
  margin-top: 0;
}
.markdown :deep(> :last-child) {
  margin-bottom: 0;
}
</style>
