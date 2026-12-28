<script setup lang="ts">
import { ArrowDownToLine, FileText } from 'lucide-vue-next'
import { alertError, api, download, nativeOwner } from '../api'
import { linkActions } from './resourceMenu'
import { link as external } from './browser'
import { chatDisplay } from './conversation'
import type { Reference } from './retrieval'

defineProps<{ references: Reference[] }>()
async function save(r: Reference) {
  if (!r.documentId || !/^[a-z0-9_-]+$/i.test(r.documentId)) return
  const path = '/api/rag/documents/' + encodeURIComponent(r.documentId)
  try {
    const value = await api<{ url: string }>(path + '/file-url')
    const nativeDocument =
      r.downloadable &&
      nativeOwner() &&
      /^\/api\/chat\/projects\/[a-z0-9_.:-]+\/documents\/bqd-[a-z0-9_-]+$/i.test(value.url) &&
      value.url.endsWith('/' + r.documentId)
    if (!nativeDocument && !value.url.startsWith(path + '/file-signed?token='))
      throw new Error('文档下载地址不可用。')
    await download(value.url, r.filename.replace(/[\\/:*?"<>|]/g, '-'))
  } catch (e) {
    alertError(e)
  }
}
</script>
<template>
  <div class="citations">
    <details v-for="(r, i) in references" :key="r.chunkId || i">
      <summary
        :title="
          chatDisplay.showLinkPreviews ? [r.url, r.text?.slice(0, 420)].filter(Boolean).join('\n') : undefined
        "
      >
        <img
          v-if="
            typeof r.thumbnail === 'string' &&
            r.thumbnail.length < 140000 &&
            /^data:image\/jpeg;base64,[\dA-Za-z+/]+=*$/.test(r.thumbnail)
          "
          :src="r.thumbnail"
          alt=""
          loading="lazy"
        />
        <FileText v-else :size="14" />
        <span>[{{ r.citationId ?? i + 1 }}]</span>
        <b class="truncate">{{ r.filename }}</b>
        <small v-if="r.page != null">第 {{ r.page }} 页</small>
        <small v-if="typeof r.score === 'number'">{{ r.score.toFixed(3) }}</small>
      </summary>
      <p>{{ r.text }}</p>
      <button
        v-if="r.url && /^https?:[/][/]/i.test(r.url)"
        type="button"
        @contextmenu="linkActions($event, r.url)"
        @click="external(r.url).catch(alertError)"
      >
        {{ r.url }}
      </button>
      <button
        v-if="
          typeof r.documentId === 'string' &&
          (!r.documentId.startsWith('bqd-') || (r.downloadable && nativeOwner()))
        "
        type="button"
        @click="save(r)"
      >
        <ArrowDownToLine :size="14" />
        保存原文档
      </button>
    </details>
  </div>
</template>
<style scoped>
.citations {
  display: grid;
  min-width: 0;
  gap: 7px;
  font-size: 12px;
  user-select: text;
}
details {
  border: 1px solid var(--border);
  background: var(--surface);
  padding: 10px 12px;
  border-radius: 10px;
  min-width: 0;
}
summary {
  display: flex;
  align-items: center;
  min-width: 0;
  gap: 8px;
  color: var(--accent);
  cursor: pointer;
}
summary img {
  width: 63px;
  height: 48px;
  object-fit: cover;
  border-radius: 6px;
  flex: none;
}
details[open] summary img {
  width: min(35%, 160px);
  height: auto;
  object-fit: contain;
}
summary::-webkit-details-marker {
  display: none;
}
summary::before {
  display: none;
}
summary b {
  font-weight: 500;
  margin-right: auto;
}
small {
  color: var(--muted);
  white-space: nowrap;
  font-size: 11px;
}
p {
  max-height: 220px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  padding: 5px 0;
  line-height: 1.7;
  color: var(--text);
  margin-top: 7px;
}
button {
  margin-top: 8px;
  font-size: 12px;
  padding: 5px 8px;
}
</style>
