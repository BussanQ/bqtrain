<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  ArrowDownToLine,
  ArrowUpFromLine,
  GitBranch,
  GitCommitHorizontal,
  History,
  Plus,
  RefreshCw,
  Undo2,
} from 'lucide-vue-next'
import { api, confirmAction, nativeOwner, navigate, notify } from '../api'
import { esc, date, useAction, useLoad } from './common'
import Blank from './Blank.vue'
import Sheet from './Sheet.vue'
const props = defineProps<{ path: string }>()
const emit = defineEmits<{ refresh: [] }>()
const git = props.path + '/git'
type Change = {
  path: string
  oldPath?: string
  status: string
  added?: number
  removed?: number
  unsupported?: boolean
}
const changeNames: Record<string, string> = {
  modified: '修改',
  added: '新增',
  deleted: '删除',
  renamed: '重命名',
  untracked: '未跟踪',
  conflicted: '冲突',
}
const state = ref<any>(),
  scope = ref('uncommitted'),
  data = ref<{ changes: Change[]; truncated?: boolean }>(),
  selected = ref<string[]>([])
const branch = ref(''),
  author = ref(''),
  email = ref(''),
  message = ref(''),
  saved = ref(''),
  panel = ref(''),
  diff = ref<any>(),
  file = ref(''),
  sha = ref('')
const branchList = ref<any[]>([]),
  log = ref<any>({ commits: [] }),
  query = ref(''),
  allBranches = ref(false)
const { busy, perform } = useAction()
const { reload, error, loading } = useLoad(async () => {
  state.value = await api(git)
  if (!state.value.writable) return
  if (nativeOwner()) saved.value = state.value.saved || ''
  selected.value = []
  if (scope.value === 'history' && !sha.value) await loadHistory()
  else await loadChanges()
})
const local = computed(() => scope.value === 'uncommitted')
const canChange = computed(
  () =>
    !busy.value &&
    !loading.value &&
    !state.value?.archived &&
    !state.value?.replying?.length &&
    !state.value?.operation
)
const eligible = computed(
  () =>
    data.value?.changes
      .filter(
        (c) =>
          !c.unsupported &&
          c.status !== 'conflicted' &&
          !state.value?.secret?.includes(c.path) &&
          !state.value?.large?.includes(c.path)
      )
      .map((c) => c.path) || []
)
const pathSet = computed(
  () =>
    data.value?.changes
      .filter((c) => selected.value.includes(c.path))
      .flatMap((c) => (c.oldPath ? [c.oldPath, c.path] : [c.path])) || []
)
async function loadChanges() {
  data.value = await api(
    sha.value ? git + '/commits/' + esc(sha.value) : props.path + '/changes?counts=true&scope=' + scope.value
  )
}
async function loadHistory(more = false) {
  const skip = more ? log.value.commits.length : 0
  const r = await api(
    git + '/log?limit=50&skip=' + skip + '&q=' + esc(query.value) + '&every=' + allBranches.value
  )
  log.value = more ? { ...r, commits: [...log.value.commits, ...r.commits] } : r
}
async function changeScope() {
  sha.value = ''
  data.value = undefined
  await reload()
}
async function showCommit(id: string) {
  sha.value = id
  await loadChanges()
}
async function showDiff(c: Change) {
  const base = sha.value
    ? git + '/commits/' + esc(sha.value) + '/diff?'
    : props.path + '/changes/diff?scope=' + scope.value + '&'
  const r = await api(base + 'path=' + esc(c.path))
  file.value = c.path
  diff.value = r
  panel.value = 'diff'
}
async function branches() {
  branchList.value = (await api(git + '/branches?q=' + esc(branch.value))).branches
  panel.value = 'branches'
}
function change(op: string, body: unknown, label: string, method = 'POST') {
  perform(async () => {
    if (!(await confirmAction(label + '？', '确认版本控制操作'))) return
    const response = await api(git + '/' + op, body, method)
    if (op === 'commit') message.value = ''
    if (op === 'undo-commit') message.value = response.message || ''
    if (op === 'discard' || op === 'restore') saved.value = response.saved || ''
    if (response?.failed?.length) notify('部分文件未还原。请刷新后查看。', 'error')
    else notify('操作完成')
    panel.value = ''
    branch.value = ''
    await reload()
    if (op === 'worktree') emit('refresh')
    if (op === 'worktrees' && response.id) {
      emit('refresh')
      navigate('projects', { project: response.id })
    }
  })
}
function move(b: any) {
  const name = b.remote ? b.name.slice(b.remote.length + 1) : b.name
  change('switch', { name, remote: b.remote }, '切换到分支 ' + b.name)
}
</script>
<template>
  <div class="stack">
    <p class="failure" v-if="error">{{ error }}</p>
    <Blank
      v-if="!state?.writable"
      :loading="loading"
      :icon="GitBranch"
      title="未连接可用的 Git 仓库"
      :info="state?.message || '在文件页关联已有的 Git 仓库目录即可查看变更与历史。'"
    >
      <button class="secondary" @click="reload">重新检查</button>
    </Blank>
    <template v-else>
      <div class="tools">
        <button
          class="secondary"
          @click="
            () => {
              branch = ''
              branches()
            }
          "
        >
          <GitBranch :size="15" />
          {{ state.branch || state.head?.slice(0, 9) || '分支' }}
        </button>
        <span class="hint truncate" v-if="state.remote">
          {{ state.remote }} · ↑ {{ state.ahead }} ↓ {{ state.behind }}
        </span>
        <div class="fill" />
        <template v-if="state.remote">
          <button :disabled="!canChange" @click="change('fetch', undefined, '从远端获取最新引用')">获取</button>
          <button
            :disabled="!canChange || !state.branch"
            @click="change('pull', { branch: state.branch }, '拉取远端变更至 ' + state.branch)"
          >
            <ArrowDownToLine :size="14" />
            拉取
          </button>
          <button
            v-if="state.canUpdate && state.incoming"
            :disabled="!canChange"
            @click="
              change('update', { branch: state.branch, head: state.head }, '将上游变更合并至 ' + state.branch)
            "
          >
            更新
          </button>
          <button
            :disabled="!canChange || !state.remoteUrl || !state.head || !state.branch"
            @click="
              change(
                'push',
                { branch: state.branch, head: state.head, url: state.remoteUrl },
                '向 ' + state.remoteUrl + ' 推送分支 ' + state.branch
              )
            "
          >
            <ArrowUpFromLine :size="14" />
            推送
          </button>
        </template>
        <button class="icon" title="刷新" :disabled="busy" @click="reload">
          <RefreshCw :size="15" :class="{ spin: loading }" />
        </button>
      </div>
      <div class="callout" v-if="state.replying?.length || state.operation">
        仓库正由项目对话或其他 Git 操作使用。请等待完成后刷新。
      </div>
      <p v-if="state.archived" class="hint">归档项目只能查看版本记录和变更，恢复项目后可执行 Git 操作。</p>
      <div class="tools">
        <select v-model="scope" @change="changeScope" :disabled="busy || loading" aria-label="查看范围">
          <option value="uncommitted">工作区变更</option>
          <option value="branch">分支变更</option>
          <option value="history">提交历史</option>
        </select>
        <template v-if="scope === 'history'">
          <button v-if="sha" @click="sha = ''">
            <History :size="14" />
            返回记录 · {{ sha.slice(0, 8) }}
          </button>
          <template v-else>
            <input
              type="search"
              v-model.trim="query"
              @keydown.enter="loadHistory()"
              @search="loadHistory()"
              placeholder="搜索提交"
            />
            <label class="check">
              <input type="checkbox" v-model="allBranches" @change="loadHistory()" />
              全部分支
            </label>
          </template>
        </template>
        <template v-if="local">
          <div class="fill" />
          <button v-if="saved" :disabled="!canChange" @click="change('restore', { saved }, '恢复先前丢弃的变更')">
            恢复已丢弃文件
          </button>
          <button
            v-if="state.head"
            :disabled="!canChange"
            @click="
              change('undo-commit', { head: state.head }, '撤销 ' + state.head.slice(0, 8) + '，变更保留在工作区')
            "
          >
            <Undo2 :size="14" />
            撤销上次提交
          </button>
          <button :disabled="!canChange" @click="panel = 'identity'">提交身份</button>
          <button
            v-if="nativeOwner() && state.worktree"
            class="danger"
            :disabled="!canChange"
            @click="change('worktree', undefined, '移除当前工作树并清空项目工作区，保留分支与提交历史', 'DELETE')"
          >
            移除工作树
          </button>
        </template>
      </div>
      <template v-if="scope === 'history' && !sha">
        <div v-if="log.commits.length" class="panel list">
          <div class="between" v-for="x in log.commits" :key="x.sha">
            <button class="subject fill" @click="showCommit(x.sha)">
              <GitCommitHorizontal :size="16" />
              <span class="truncate">{{ x.subject }}</span>
            </button>
            <span class="hint">{{ x.author }} · {{ date(x.date) }}</span>
            <code>{{ x.sha.slice(0, 8) }}</code>
          </div>
          <button class="spaced" v-if="log.more" @click="loadHistory(true)">加载更多</button>
        </div>
        <Blank v-else :loading="loading" title="没有匹配的提交记录" :icon="GitCommitHorizontal" />
      </template>
      <template v-else-if="data?.changes.length">
        <div v-if="local && state.leftOut" class="callout">
          Git 发现 {{ state.leftOut }} 个可能包含隐私、模型或大型数据的文件。提交前请逐个确认文件内容。
        </div>
        <div class="panel list">
          <div v-if="local" class="between">
            <label class="check">
              <input
                type="checkbox"
                :checked="selected.length > 0 && selected.length === eligible.length"
                :indeterminate="selected.length > 0 && selected.length < eligible.length"
                @change="selected = selected.length === eligible.length ? [] : eligible"
              />
              选择常规变更 · 已选 {{ selected.length }}
            </label>
            <button
              class="danger"
              :disabled="!canChange || !pathSet.length"
              @click="
                change(
                  'discard',
                  { paths: pathSet, head: state.head },
                  '丢弃选中的 ' + selected.length + ' 项变更，工作区文件会被覆盖或移除'
                )
              "
            >
              丢弃选中变更
            </button>
          </div>
          <div class="between" v-for="c in data.changes" :key="c.path">
            <input
              v-if="local"
              type="checkbox"
              v-model="selected"
              :value="c.path"
              :aria-label="c.path"
              :disabled="busy || c.status === 'conflicted' || c.unsupported"
            />
            <button class="subject fill" :disabled="c.unsupported" @click="perform(() => showDiff(c))">
              <span class="truncate">{{ c.oldPath ? c.oldPath + ' → ' : '' }}{{ c.path }}</span>
            </button>
            <span v-if="c.added != null" class="positive mono">+{{ c.added }}</span>
            <span v-if="c.removed != null" class="danger mono">−{{ c.removed }}</span>
            <span class="badge">{{ changeNames[c.status] || c.status }}</span>
          </div>
          <p v-if="data.truncated" class="hint">只显示部分文件</p>
        </div>
        <div class="stack panel" v-if="local">
          <textarea rows="3" v-model="message" placeholder="用中文说明本次提交的修改"></textarea>
          <div class="end">
            <button v-if="!state.identity" :disabled="!canChange" @click="panel = 'identity'">设置提交身份</button>
            <button
              class="primary"
              :disabled="!canChange || !pathSet.length || !message.trim() || !state.identity"
              @click="
                change(
                  'commit',
                  { message: message.trim(), paths: pathSet, head: state.head },
                  '提交选中的 ' + selected.length + ' 项变更到 ' + (state.branch || '当前分支') + '\n' + message
                )
              "
            >
              <GitCommitHorizontal :size="16" />
              提交选中变更
            </button>
          </div>
        </div>
      </template>
      <Blank v-else :loading="loading" title="没有待显示的变更" :icon="GitBranch" />
    </template>
    <Sheet v-if="panel === 'diff'" :width="820" :title="file" @close="panel = ''">
      <pre
        class="code"
        v-if="diff.diff"
      ><span v-for="(l,i) in diff.diff.split('\n')" :key="i" :class="{positive:l.startsWith('+'),danger:l.startsWith('-')}">{{l}}<br></span></pre>
      <p v-else>{{ diff.binary ? '二进制文件' : '没有文本变更' }}</p>
      <p class="hint" v-if="diff.truncated">内容过长，仅显示部分变更。</p>
    </Sheet>
    <Sheet v-if="panel === 'identity'" title="当前仓库的 Git 身份" :busy="busy" @close="panel = ''">
      <form
        class="stack"
        @submit.prevent="change('identity', { name: author, email }, '保存当前仓库提交身份', 'PUT')"
      >
        <label>
          作者
          <input v-model.trim="author" required />
        </label>
        <label>
          邮箱
          <input type="email" v-model.trim="email" required />
        </label>
        <div class="end"><button class="primary" :disabled="busy">保存</button></div>
      </form>
    </Sheet>
    <Sheet v-if="panel === 'branches'" title="切换分支" :busy="busy" @close="panel = ''">
      <div class="stack">
        <input
          type="search"
          placeholder="输入分支名，按回车查找"
          v-model.trim="branch"
          @keydown.enter="branches"
          @search="branches"
        />
        <div class="tools" v-if="branch">
          <button
            class="secondary"
            :disabled="!canChange"
            @click="change('switch', { name: branch, create: true }, '创建并切换至 ' + branch)"
          >
            <Plus :size="14" />
            新建分支
          </button>
          <button
            v-if="!nativeOwner() || !state.worktree"
            :disabled="!canChange"
            @click="change('worktrees', { branch }, '在新项目中打开工作树 ' + branch)"
          >
            打开为工作树
          </button>
        </div>
        <div class="list">
          <div class="between" v-for="b in branchList" :key="b.name">
            <button class="fill subject" :disabled="!canChange || b.current || b.worktree" @click="move(b)">
              <GitBranch :size="14" />
              <span class="truncate">{{ b.name }}</span>
            </button>
            <span class="hint" :title="b.worktree">
              {{ b.current ? '当前' : b.worktree ? '其他工作树' : date(b.date) }}
            </span>
          </div>
        </div>
      </div>
    </Sheet>
  </div>
</template>
<style scoped>
.subject {
  justify-content: flex-start;
  min-width: 0;
  text-align: left;
}
.subject span {
  min-width: 0;
}
.hint.truncate {
  max-width: 190px;
}
</style>
