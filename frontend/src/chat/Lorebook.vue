<script setup lang="ts">
import { computed, ref } from 'vue'
import { BookOpen, Plus, Trash2 } from 'lucide-vue-next'
import { personOptions } from './personOptions'
import type { Person, LoreEntry } from './people'

const source = defineModel<string>({ required: true })
const raw = ref(false)
type Book = NonNullable<Person['characterBook']> & { entries: LoreEntry[] }
const book = computed<Book | undefined>(() => {
  try {
    const b = source.value.trim() ? JSON.parse(source.value) : { entries: [], extensions: {} }
    if (
      Array.isArray(b?.entries) &&
      b.entries.every(
        (r: any) =>
          r &&
          typeof r === 'object' &&
          (!r.keys || Array.isArray(r.keys)) &&
          (!r.secondary_keys || Array.isArray(r.secondary_keys))
      )
    )
      return b
  } catch {}
})
function sync() {
  const b = book.value
  if (b)
    source.value =
      b.entries.length || Object.keys(b).some((k) => !['entries', 'extensions'].includes(k))
        ? JSON.stringify(b, null, 2)
        : ''
}
function add() {
  if (!book.value) return
  book.value.entries.push({
    keys: [],
    content: '',
    enabled: true,
    constant: false,
    position: 'after_char',
    insertion_order: 100,
    extensions: {},
  })
  sync()
}
function keys(e: Event, row: LoreEntry, field: 'keys' | 'secondary_keys') {
  row[field] = (e.target as HTMLInputElement).value
    .split(/[,，\n]/)
    .map((s) => s.trim())
    .filter(Boolean)
  sync()
}
function number(e: Event, k: 'scan_depth' | 'token_budget') {
  if (!book.value) return
  const field = e.target as HTMLInputElement
  if (!field.value) delete book.value[k]
  else book.value[k] = field.valueAsNumber
  sync()
}
</script>
<template>
  <div class="lore">
    <div class="row">
      <BookOpen :size="15" />
      <strong>世界书 · {{ book?.entries.length || 0 }}</strong>
      <span class="fill" />
      <button type="button" class="secondary" @click="raw = !raw">{{ raw ? '表单' : 'JSON' }}</button>
      <button type="button" class="secondary" :disabled="!book" @click="add">
        <Plus :size="14" />
        添加条目
      </button>
    </div>
    <textarea
      v-if="raw || !book"
      v-model="source"
      class="mono"
      rows="8"
      spellcheck="false"
      placeholder='{"entries":[]}'
    ></textarea>
    <template v-else>
      <div class="pair">
        <label>
          扫描最近消息数
          <input
            type="number"
            min="0"
            max="200"
            :placeholder="String(personOptions.scanDepth)"
            :value="book.scan_depth"
            @change="number($event, 'scan_depth')"
          />
        </label>
        <label>
          词元预算
          <input
            type="number"
            min="0"
            max="32768"
            :placeholder="String(personOptions.budget)"
            :value="book.token_budget"
            @change="number($event, 'token_budget')"
          />
        </label>
      </div>
      <label class="row">
        <input type="checkbox" v-model="book.recursive_scanning" @change="sync" />
        允许已选条目触发其他条目，最多四轮
      </label>
      <details v-for="(row, i) in book.entries" :key="i" :open="!row.content">
        <summary>
          {{ row.name || row.comment || row.keys?.join(' · ') || '未命名条目'
          }}{{ row.enabled === false ? ' · 已停用' : '' }}
        </summary>
        <div class="lore" @change="sync">
          <label>
            标题
            <input v-model="row.name" maxlength="150" />
          </label>
          <div class="row">
            <label>
              <input
                type="checkbox"
                :checked="row.enabled !== false"
                @change="row.enabled = ($event.target as HTMLInputElement).checked"
              />
              启用
            </label>
            <label>
              <input type="checkbox" v-model="row.constant" />
              始终加入
            </label>
            <label v-if="!row.constant">
              <input type="checkbox" v-model="row.case_sensitive" />
              区分大小写
            </label>
            <label v-if="!row.constant">
              <input type="checkbox" v-model="row.selective" />
              附加条件
            </label>
          </div>
          <label v-if="!row.constant">
            关键词，逗号分隔
            <input :value="row.keys?.join(', ')" @change="keys($event, row, 'keys')" />
          </label>
          <label v-if="row.selective && !row.constant">
            还需要命中以下任一关键词
            <input :value="row.secondary_keys?.join(', ')" @change="keys($event, row, 'secondary_keys')" />
          </label>
          <label>
            内容
            <textarea rows="3" v-model="row.content"></textarea>
          </label>
          <div class="pair">
            <label>
              位置
              <select v-model="row.position">
                <option value="before_char">角色描述之前</option>
                <option value="after_char">角色描述之后</option>
                <option value="depth">指定消息深度</option>
              </select>
            </label>
            <label>
              插入顺序
              <input type="number" v-model.number="row.insertion_order" min="0" max="100000" />
            </label>
            <label v-if="row.position === 'depth'">
              深度
              <input type="number" min="0" max="100" v-model.number="row.depth" />
            </label>
          </div>
          <button
            type="button"
            class="danger"
            @click="
              () => {
                if (!book) return
                book.entries.splice(i, 1)
                sync()
              }
            "
          >
            <Trash2 :size="14" />
            移除条目
          </button>
        </div>
      </details>
    </template>
  </div>
</template>
<style scoped>
.lore {
  display: grid;
  gap: 10px;
  min-width: 0;
  font-size: 13px;
}
.pair {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}
label {
  display: grid;
  gap: 5px;
}
.row label {
  display: flex;
  align-items: center;
}
details {
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 10px;
}
summary {
  cursor: pointer;
  overflow-wrap: anywhere;
}
details[open] summary {
  margin-bottom: 10px;
}
</style>
