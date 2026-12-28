<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessageSquarePlus, MicOff, Save, UserRound } from 'lucide-vue-next'
import { alertError, api, blobURL, navigate } from '../api'
import type { Project } from './protocol'
import type { Person, Persona, Scene } from './people'
import { personOptions } from './personOptions'
import Dialog from './Dialog.vue'

const props = defineProps<{ scene?: Scene; initial?: string[]; people?: Person[]; assistant?: boolean }>()
const emit = defineEmits<{ close: []; changed: [scene: Scene] }>()
const rows = ref<Person[]>(props.people || [])
const personas = ref<Persona[]>([])
const projects = ref<Project[]>([])
const selected = ref<string[]>(props.scene?.cast.map((c) => c.characterId) || props.initial || [])
const muted = ref<string[]>(props.scene?.cast.filter((c) => c.muted).map((c) => c.characterId) || [])
const persona = ref(props.scene?.personaId || '')
const project = ref('')
const name = ref(props.scene?.userName || '')
const greeting = ref(0)
const opening = computed(() =>
  rows.value.find((x) => x.id === selected.value.find((id) => !muted.value.includes(id)))
)
const search = ref('')
const working = ref(false)
const settings = reactive({
  scenario: props.scene?.settings?.scenario || '',
  authorsNote: {
    text: props.scene?.settings?.authorsNote?.text || '',
    depth: props.scene?.settings?.authorsNote?.depth ?? 4,
  },
  replyOrder: props.scene?.settings?.replyOrder || personOptions.replyOrder,
  allowSelfReplies: props.scene?.settings?.allowSelfReplies ?? personOptions.selfReplies,
  view: props.scene?.settings?.view || personOptions.view,
})
const visible = computed(() =>
  rows.value.filter((p) => p.name.toLowerCase().includes(search.value.trim().toLowerCase()))
)
const canSave = computed(
  () => !working.value && selected.value.length > 0 && selected.value.some((id) => !muted.value.includes(id))
)
const title = computed(() => (props.scene ? '管理对话成员' : props.assistant ? '与助手对话' : '创建角色对话'))
onMounted(async () => {
  try {
    const [people, identities, space] = await Promise.all([
      props.people
        ? Promise.resolve({ characters: props.people })
        : api<{ characters: Person[] }>('/api/characters'),
      api<{ personas: Persona[] }>('/api/characters/personas'),
      props.scene ? Promise.resolve({ projects: [] }) : api<{ projects: Project[] }>('/api/chat/projects'),
    ])
    rows.value = people.characters
    personas.value = identities.personas
    projects.value = space.projects.filter((p) => !p.archived)
    if (!props.scene) persona.value = personas.value.find((p) => p.isDefault)?.id || ''
  } catch (e) {
    alertError(e)
  }
})
function toggle(id: string) {
  if (selected.value.includes(id)) {
    selected.value = selected.value.filter((x) => x !== id)
    muted.value = muted.value.filter((x) => x !== id)
  } else if (selected.value.length < 16) selected.value.push(id)
}
function mute(id: string) {
  muted.value = muted.value.includes(id) ? muted.value.filter((x) => x !== id) : [...muted.value, id]
}
async function submit() {
  if (!canSave.value) return
  working.value = true
  try {
    if (props.scene) {
      const existing = props.scene.cast.map((c) => c.characterId)
      const delta = {
        order: selected.value,
        userName: name.value.trim(),
        remove: existing.filter((x) => !selected.value.includes(x)),
        add: selected.value.filter((x) => !existing.includes(x)),
        mute: Object.fromEntries(selected.value.map((id) => [id, muted.value.includes(id)])),
        personaId: persona.value || null,
        settings,
      }
      const scene = await api<Scene>(
        '/api/characters/chats/' + encodeURIComponent(props.scene.threadId),
        delta,
        'PUT'
      )
      emit('changed', scene)
    } else {
      const { threadId } = await api('/api/characters/chats', {
        characterIds: selected.value,
        greeting: greeting.value,
        personaId: persona.value || null,
        userName: name.value.trim(),
        projectId: project.value || undefined,
        settings,
      })
      emit('close')
      navigate('chat', { thread: threadId })
    }
  } catch (e) {
    alertError(e)
  } finally {
    working.value = false
  }
}
</script>
<template>
  <Dialog :title="title" :width="620" @close="emit('close')">
    <div class="stack scene">
      <div class="between">
        <b>成员 · {{ selected.length }} / 16</b>
        <input v-if="rows.length > 5" v-model="search" type="search" placeholder="搜索成员" />
      </div>
      <div class="people">
        <div
          v-for="person in visible"
          :key="person.id"
          class="row member"
          :class="{ chosen: selected.includes(person.id) }"
        >
          <button
            class="pick"
            :aria-pressed="selected.includes(person.id)"
            :disabled="!selected.includes(person.id) && selected.length >= 16"
            @click="toggle(person.id)"
          >
            <img
              v-if="person.hasAvatar"
              :src="
                blobURL('/api/characters/' + encodeURIComponent(person.id) + '/avatar?rev=' + person.avatarRev)
              "
              alt=""
            />
            <span v-else-if="person.assistant?.emoji" class="emoji">{{ person.assistant.emoji }}</span>
            <UserRound v-else :size="15" />
            <span class="truncate">{{ person.name }}</span>
            <span v-if="selected.includes(person.id)" class="index">{{ selected.indexOf(person.id) + 1 }}</span>
          </button>
          <button
            v-if="scene && selected.includes(person.id)"
            class="icon"
            :class="{ muted: !muted.includes(person.id), danger: muted.includes(person.id) }"
            :aria-pressed="muted.includes(person.id)"
            :title="muted.includes(person.id) ? '解除静音' : '静音'"
            @click="mute(person.id)"
          >
            <MicOff :size="14" />
          </button>
        </div>
      </div>
      <div v-if="selected.length > 1" class="row">
        <span>发言顺序</span>
        <button
          v-for="(id, i) in selected"
          :key="id"
          :disabled="i === 0"
          class="secondary"
          title="前移一位"
          @click="selected.splice(i - 1, 2, id, selected[i - 1])"
        >
          {{ i + 1 }} · {{ rows.find((p) => p.id === id)?.name || '已删除' }}
        </button>
      </div>
      <label v-if="!scene && opening && (opening.firstMes || opening.alternateGreetings?.length)">
        开场白
        <select v-model="greeting">
          <option :value="-1">无开场白</option>
          <option :value="0">{{ opening.firstMes?.slice(0, 96) || '默认' }}</option>
          <option v-for="(v, i) in opening.alternateGreetings" :key="i" :value="i + 1">
            {{ v.slice(0, 96) }}
          </option>
        </select>
      </label>
      <div class="cols">
        <label>
          我的身份
          <select v-model="persona">
            <option value="">自定义称呼</option>
            <option v-for="p in personas" :key="p.id" :value="p.id">{{ p.name }}</option>
          </select>
        </label>
        <label v-if="!persona">
          称呼
          <input v-model="name" placeholder="User" maxlength="200" />
        </label>
        <label v-if="!scene && projects.length">
          项目
          <select v-model="project">
            <option value="">不指定</option>
            <option v-for="p in projects" :key="p.id" :value="p.id">{{ p.name }}</option>
          </select>
        </label>
      </div>
      <label>
        场景
        <textarea v-model="settings.scenario" rows="3" placeholder="留空时沿用角色场景"></textarea>
      </label>
      <div class="cols">
        <label>
          显示方式
          <select v-model="settings.view">
            <option value="chat">对话</option>
            <option value="stage">舞台</option>
            <option value="novel">小说</option>
          </select>
        </label>
        <label v-if="selected.length > 1">
          发言顺序
          <select v-model="settings.replyOrder">
            <option value="natural">自然选择</option>
            <option value="list">按列表轮换</option>
            <option value="manual">手动指定</option>
          </select>
        </label>
      </div>
      <label v-if="selected.length > 1" class="row">
        <input v-model="settings.allowSelfReplies" type="checkbox" />
        允许同一角色连续发言
      </label>
      <details>
        <summary>作者注释</summary>
        <div class="stack note">
          <label>
            注释内容
            <textarea v-model="settings.authorsNote.text" rows="3" placeholder="补充对话背景与叙事要求"></textarea>
          </label>
          <label>
            插入深度
            <input v-model.number="settings.authorsNote.depth" type="number" min="0" max="100" />
          </label>
        </div>
      </details>
    </div>
    <template #footer>
      <button @click="emit('close')">取消</button>
      <button class="primary" :disabled="!canSave" @click="submit">
        <component :is="scene ? Save : MessageSquarePlus" :size="15" />
        {{ scene ? '保存设置' : '开始对话' }}
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.scene {
  font-size: 13px;
  min-width: 0;
}
.between input {
  max-width: 55%;
}
.people {
  display: grid;
  gap: 8px;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  max-height: 205px;
  overflow: auto;
}
.member {
  border-radius: 9px;
  overflow: hidden;
  border: 1px solid var(--border);
  min-width: 0;
  gap: 0;
}
.chosen {
  border-color: var(--accent);
  color: var(--accent);
  background: var(--tint);
}
.pick {
  flex: 1;
  min-width: 0;
  justify-content: flex-start;
  padding: 9px 10px;
  min-height: 42px;
}
.pick img,
.emoji {
  width: 22px;
  height: 22px;
  object-fit: cover;
  border-radius: 6px;
  font-size: 16px;
}
.index {
  margin-left: auto;
  font-size: 11px;
  background: var(--accent);
  color: white;
  border-radius: 50%;
  min-width: 17px;
  line-height: 17px;
}
label:not(.row) {
  display: grid;
  gap: 7px;
  min-width: 0;
}
.cols {
  display: grid;
  gap: 12px;
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
summary {
  cursor: pointer;
}
.note {
  margin-top: 12px;
}
</style>
