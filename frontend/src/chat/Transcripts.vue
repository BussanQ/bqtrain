<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  Archive,
  ArchiveRestore,
  ChevronDown,
  Copy,
  Download,
  MessageSquarePlus,
  RefreshCw,
  Save,
  Trash2,
} from 'lucide-vue-next'
import { alertError, api, confirmAction, copy, navigate, notify, saveText } from '../api'
import { audioPath, audioTime, type Transcript } from './audio'
import { serializeSrt, subtitleTime } from './media'

const props = defineProps<{ revision: number; partial: string; running: boolean }>()
const record = defineModel<Transcript>()
const emit = defineEmits<{ clear: [] }>()
const archive = ref(false)
const rows = ref<Transcript[]>([])
const before = ref('')
const loading = ref(false)
const query = ref('')
const names = ref<Record<string, string>>({})
const base = audioPath + '/transcripts'
const url = (id: string) => base + '/' + encodeURIComponent(id)
const text = computed(() => record.value?.text || props.partial)
const filtered = computed(() =>
  rows.value.filter((t) =>
    [t.title, t.model, t.text].join(' ').toLowerCase().includes(query.value.trim().toLowerCase())
  )
)
let revision = 0
async function refresh(more = false) {
  const phase = ++revision
  loading.value = true
  try {
    const result = await api<{ transcripts: Transcript[]; next_cursor?: string }>(
      base +
        '?limit=24&archived=' +
        archive.value +
        (more && before.value ? '&before=' + encodeURIComponent(before.value) : '')
    )
    if (revision !== phase) return
    rows.value = more ? [...rows.value, ...result.transcripts] : result.transcripts
    before.value = result.next_cursor || ''
  } catch (e) {
    alertError(e)
  } finally {
    if (revision === phase) loading.value = false
  }
}
watch([archive, () => props.revision], () => refresh(), { immediate: true })
watch(
  record,
  (r) => {
    names.value = { ...r?.speaker_names }
  },
  { immediate: true }
)
let openToken = 0
async function open(row: Transcript) {
  const seq = ++openToken
  try {
    const value = await api<Transcript>(url(row.id))
    if (props.running || seq !== openToken) return
    record.value = value
    emit('clear')
  } catch (e) {
    alertError(e)
  }
}
async function remove(row: Transcript) {
  if (!(await confirmAction('永久删除转写记录「' + row.title + '」？'))) return
  try {
    await api(url(row.id), undefined, 'DELETE')
    if (record.value?.id === row.id) {
      record.value = undefined
      emit('clear')
    }
    await refresh()
  } catch (e) {
    alertError(e)
  }
}
async function change(row: Transcript, editing = false) {
  try {
    const updates = editing ? { speaker_names: names.value } : { archived: !row.archived }
    await api(url(row.id), updates, 'PATCH')
    if (editing) {
      await open(row)
      notify('说话人名称已保存')
    }
    await refresh()
  } catch (e) {
    alertError(e)
  }
}
function exportRecord(format: 'txt' | 'json' | 'srt' | 'vtt') {
  const r = record.value
  const title = (r?.title || '转写').replace(/[\\/:*?"<>|]/g, '-').slice(0, 100)
  const segments = (r?.segments || []).map((seg) => {
    const label =
      seg.speaker &&
      (names.value[seg.speaker] || r?.speakers?.find((s) => s.id === seg.speaker)?.label || seg.speaker)
    return { ...seg, text: label ? label + '　' + seg.text : seg.text }
  })
  const data =
    format === 'srt' || format === 'vtt'
      ? serializeSrt(segments, format === 'vtt')
      : format === 'json'
        ? JSON.stringify(r, null, 2)
        : text.value
  void saveText(title + '.' + format, data).catch(alertError)
}
</script>
<template>
  <section class="transcripts">
    <div v-if="text" class="panel stack">
      <header class="row">
        <h3 class="truncate">{{ record?.title || '语音转写' }}</h3>
        <span v-if="record?.translated" class="badge">英译</span>
        <span v-if="record?.language" class="badge">{{ record.language }}</span>
        <span v-if="record?.duration" class="hint">{{ audioTime(record.duration) }}</span>
      </header>
      <div class="transcript">{{ text }}</div>
      <details v-if="record?.segments?.length">
        <summary>时间轴 · {{ record.segments.length }} 段 {{ record.approximate ? ' · 分段估计' : '' }}</summary>
        <div class="segments">
          <div v-for="(seg, i) in record.segments" :key="i" class="segment">
            <span>{{ subtitleTime(seg.start).replace(',', '.') }}</span>
            <span>
              <b v-if="seg.speaker">
                {{
                  names[seg.speaker] || record.speakers?.find((s) => s.id === seg.speaker)?.label || seg.speaker
                }}　
              </b>
              {{ seg.text }}
            </span>
          </div>
        </div>
      </details>
      <details v-if="record?.speakers?.length">
        <summary>说话人 · {{ record.speakers.length }} 位</summary>
        <div class="speakers">
          <label v-for="s in record.speakers" :key="s.id">
            {{ s.label }}
            <input v-model="names[s.id]" maxlength="40" :placeholder="s.label" />
          </label>
          <button class="secondary" @click="change(record, true)">
            <Save :size="14" />
            保存名称
          </button>
        </div>
      </details>
      <div class="row actions">
        <button class="secondary" @click="copy(text)">
          <Copy :size="14" />
          复制
        </button>
        <button @click="navigate('chat', { new: '1', prompt: text })">
          <MessageSquarePlus :size="14" />
          在对话中使用
        </button>
        <button @click="exportRecord('txt')">
          <Download :size="14" />
          TXT
        </button>
        <button v-if="record?.segments?.length" @click="exportRecord('srt')">SRT</button>
        <button v-if="record?.segments?.length" @click="exportRecord('vtt')">VTT</button>
        <button v-if="record" @click="exportRecord('json')">JSON</button>
      </div>
    </div>
    <header class="row heading">
      <h3>转写记录</h3>
      <button :class="{ active: archive }" :aria-pressed="archive" @click="archive = !archive">
        <Archive :size="14" />
        已归档
      </button>
      <button class="icon" title="刷新转写记录" :disabled="loading" @click="refresh()">
        <RefreshCw :size="14" />
      </button>
    </header>
    <input v-if="rows.length > 3 || query" v-model="query" type="search" placeholder="搜索已加载的转写记录" />
    <div v-if="!filtered.length" class="none hint">
      {{
        loading
          ? '读取中…'
          : query
            ? '没有匹配的记录'
            : archive
              ? '暂无归档'
              : '转写后，文字和时间轴将保存在这里。'
      }}
    </div>
    <div v-for="row in filtered" :key="row.id" class="row item" :class="{ current: row.id === record?.id }">
      <button :disabled="running" @click="open(row)">
        <span class="truncate">{{ row.title }}</span>
        <span class="hint truncate">{{ audioTime(row.duration) }} · {{ row.model }} · {{ row.text }}</span>
      </button>
      <button class="icon" :title="archive ? '恢复' : '归档'" @click="change(row)">
        <component :is="archive ? ArchiveRestore : Archive" :size="15" />
      </button>
      <button class="danger icon" title="删除记录" @click="remove(row)"><Trash2 :size="15" /></button>
    </div>
    <button v-if="before" class="secondary" :disabled="loading" @click="refresh(true)">
      加载更多
      <ChevronDown :size="14" />
    </button>
  </section>
</template>
<style scoped>
.transcripts {
  display: grid;
  gap: 10px;
  min-width: 0;
}
.heading {
  margin-top: 4px;
}
.heading h3 {
  margin-right: auto;
}
.transcript,
.segments {
  line-height: 1.85;
  white-space: pre-wrap;
  max-height: 345px;
  overflow: auto;
  overflow-wrap: anywhere;
  user-select: text;
}
.segment {
  display: grid;
  grid-template-columns: 112px minmax(0, 1fr);
  align-items: baseline;
  font-size: 13px;
  margin: 8px 0;
}
.segment > :first-child {
  font-family: var(--mono);
  font-size: 12px;
  color: var(--muted);
}
.speakers {
  display: grid;
  gap: 8px;
  margin-top: 10px;
  grid-template-columns: repeat(auto-fit, minmax(min(150px, 100%), 1fr));
  align-items: end;
}
.speakers label {
  font-size: 12px;
  display: grid;
  gap: 5px;
}
.item {
  border: 1px solid var(--border);
  border-radius: 10px;
  padding-right: 10px;
  min-width: 0;
  gap: 2px;
  background: var(--surface);
}
.item.current {
  border-color: var(--accent);
}
.active {
  color: var(--accent);
  background: var(--tint);
}
.item > :first-child {
  flex: 1;
  min-width: 0;
  display: grid;
  gap: 5px;
  text-align: left;
  justify-content: stretch;
  padding: 12px;
}
.actions {
  flex-wrap: wrap;
}
button,
summary {
  font-size: 13px;
}
summary {
  cursor: pointer;
}
.none {
  text-align: center;
  padding: 26px 8px;
  border-radius: 10px;
  border: 1px dashed var(--border);
}
</style>
