<script setup lang="ts">
import { computed, ref } from 'vue'
import { Check, Folder, FolderOpen, Pin, Search } from 'lucide-vue-next'
import { canManageHost, navigate } from '../api'
import { remote } from '../web'
import { batchChat } from './chatCommands'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'

const { chat } = defineProps<{ chat: Chat }>()
const thread = chat.primary.thread
const name = ref(thread?.title || '')
const project = ref(chat.projectId)
const rename = chat.panel === 'rename'
const busy = ref(false)
const search = ref('')
const filtered = computed(() => {
  const term = search.value.trim().toLowerCase()
  return chat.projects
    .filter((p) => !p.archived && [p.name, p.workingFolderDisplay].some((s) => s?.toLowerCase().includes(term)))
    .sort(
      (a, b) =>
        Number(!!b.pinned) - Number(!!a.pinned) ||
        (b.lastActivityAt || b.updatedAt) - (a.lastActivityAt || a.updatedAt)
    )
})
async function save(folder = false) {
  if (!chat.idle || busy.value) return
  busy.value = true
  try {
    if (rename && thread) await batchChat(chat, 'rename', [thread], name.value.trim())
    else if (folder) {
      if (!(await chat.openFolderProject())) return
    } else if (!rename && project.value !== chat.projectId && !(await chat.moveThreads(project.value))) return
    chat.close()
  } catch (e) {
    chat.report(e)
  } finally {
    busy.value = false
  }
}
function manage() {
  chat.close()
  navigate('projects', project.value ? { project: project.value } : {})
}
</script>
<template>
  <Dialog :title="rename ? '重命名对话' : '选择项目'" @close="!busy && chat.close()">
    <form id="thread-editor" @submit.prevent="save()">
      <input v-if="rename" v-model="name" maxlength="200" aria-label="对话新标题" autofocus required />
      <div v-else class="stack picker">
        <label class="row">
          <Search :size="16" />
          <input
            v-model="search"
            type="search"
            aria-label="搜索项目"
            placeholder="搜索项目或工作目录"
            autofocus
            @keydown.enter.prevent="filtered.length === 1 && (project = filtered[0].id)"
          />
        </label>
        <p class="hint">文件工具在运行 Go 服务的电脑上执行。切换项目后，请重新选择连接器和文件权限。</p>
        <div class="projects" role="group" aria-label="当前项目">
          <button type="button" :aria-pressed="!project" @click="project = ''" :disabled="busy">
            <Folder :size="16" />
            不在项目中工作
            <Check v-if="!project" :size="15" />
          </button>
          <button
            type="button"
            v-for="p in filtered"
            :key="p.id"
            :disabled="busy"
            :aria-pressed="project === p.id"
            @click="project = p.id"
            @dblclick="save()"
          >
            <FolderOpen v-if="p.workingFolder" :size="16" />
            <Folder v-else :size="16" />
            <span class="grow">
              <b class="truncate">{{ p.name }}</b>
              <small v-if="p.workingFolderDisplay" class="truncate" :title="p.workingFolderDisplay">
                {{ p.workingFolderDisplay }}
              </small>
              <small v-if="p.workingFolderStatus === 'unavailable'" class="danger">工作文件夹不可用</small>
            </span>
            <Pin v-if="p.pinned" :size="13" />
            <Check v-if="project === p.id" :size="15" />
          </button>
          <p v-if="!filtered.length" class="hint">未找到匹配的项目。</p>
        </div>
        <div class="row">
          <button
            type="button"
            v-if="canManageHost() && !remote"
            :disabled="busy || !chat.idle"
            @click="save(true)"
          >
            <FolderOpen :size="15" />
            打开工作文件夹…
          </button>
          <button type="button" :disabled="busy" @click="manage">管理项目</button>
          <button type="button" :disabled="busy" @click="chat.editProject()">创建项目</button>
        </div>
      </div>
    </form>
    <template #footer>
      <button v-if="!rename && chat.project" :disabled="busy" @click="chat.editProject(chat.project)">
        编辑当前项目
      </button>
      <button :disabled="busy" @click="chat.close">取消</button>
      <button form="thread-editor" class="primary" :disabled="busy || !chat.idle || (rename && !name.trim())">
        确认
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.picker {
  gap: 10px;
  min-width: 0;
}
.picker label input {
  flex: 1;
  min-width: 0;
}
.projects {
  display: flex;
  flex-direction: column;
  max-height: min(40vh, 390px);
  overflow: auto;
  gap: 4px;
}
.projects button {
  width: 100%;
  justify-content: flex-start;
  text-align: start;
  gap: 10px;
  padding: 10px 12px;
}
.projects button[aria-pressed='true'] {
  background: var(--tint);
  color: var(--accent);
}
.grow {
  display: grid;
  flex: 1;
  min-width: 0;
  gap: 3px;
}
small {
  color: var(--muted);
  font-size: 12px;
}
p {
  margin: 0;
}
</style>
