<script setup lang="ts">
import { ref } from 'vue'
import { api, confirmAction, desktop, engine, navigate, notify } from '../api'
import { useAction, useLoad, date } from './common'
import AccessSettings from './AccessSettings.vue'
import { user, browserMode, restricted } from '../web'
import Sheet from './Sheet.vue'
type Member = { id: string; name: string; models: string[]; key_count: number; created: number; active: boolean }
const root = '/api/auth/accounts'
const members = ref<Member[]>([])
const models = ref<string[]>([])
const title = ref('')
const editing = ref(false)
const selected = ref<Member>()
const limited = ref(false)
const allowed = ref<string[]>([])
const repoRules = ref('')
const { busy, perform } = useAction()
const { error, reload } = useLoad(async () => {
  if (user.value?.owner === false || restricted.value) return
  const data = await api(root)
  members.value = data.accounts
  models.value = data.models
})
function edit(member?: Member) {
  selected.value = member
  title.value = member?.name || ''
  const rules = member?.models || []
  allowed.value = rules.filter((k) => !k.includes('/'))
  repoRules.value = rules.filter((k) => k.includes('/')).join('\n')
  limited.value = rules.length > 0
  editing.value = true
}
function save() {
  perform(async () => {
    const rules = [
      ...new Set([
        ...allowed.value,
        ...repoRules.value
          .split('\n')
          .map((k) => k.trim())
          .filter(Boolean),
      ]),
    ]
    if (limited.value && !rules.length) throw new Error('请至少选择一个允许的模型')
    const current = selected.value
    const body = { name: title.value.trim(), models: limited.value ? rules : [] }
    await api(current ? root + '/' + current.id : root, body, current ? 'PATCH' : 'POST')
    editing.value = false
    await reload()
    notify(current ? '成员已更新' : '成员已创建，可在 API 密钥中签发密钥。')
  })
}
function change(member: Member, remove = false) {
  perform(async () => {
    if (
      remove &&
      !(await confirmAction(
        '将删除「' +
          member.name +
          '」并撤销该成员的 ' +
          member.key_count +
          ' 把密钥。进行中的任务会停止，工作目录将移至归档，重新创建同名账号不会恢复数据。',
        '删除成员？'
      ))
    )
      return
    if (
      !remove &&
      member.active &&
      !(await confirmAction('「' + member.name + '」的全部密钥都将停止接受新请求，可以重新启用。', '停用成员？'))
    )
      return
    await api(root + '/' + member.id, remove ? undefined : { active: !member.active }, remove ? 'DELETE' : 'PATCH')
    await reload()
  })
}
</script>
<template>
  <div class="stack">
    <AccessSettings :members="members" />
    <template v-if="user?.owner !== false && !restricted">
      <section v-if="!browserMode" class="panel stack">
        <div class="between">
          <h2>本机工作区</h2>
          <span class="badge tinted">桌面属主</span>
        </div>
        <p>工作区由当前系统用户管理。对话、训练记录和凭据保存在本机，授权其他应用推理时只需提供独立密钥。</p>
        <code>{{ engine?.home }}</code>
        <div class="row">
          <button class="secondary" @click="desktop().OpenHome()">打开数据目录</button>
          <button class="secondary" @click="navigate('settings', { tab: 'keys' })">管理客户端密钥</button>
        </div>
      </section>
      <section class="panel stack">
        <div class="between">
          <h2>工作区成员</h2>
          <button class="primary" @click="edit()">添加成员</button>
        </div>
        <p class="hint">
          成员可分别开启网页登录和 API 密钥。停用后，登录会话与密钥同时失效。删除成员会保留该成员的数据目录。
        </p>
        <p v-if="error" class="failure">{{ error }}</p>
        <div class="between" v-for="member in members" :key="member.id">
          <div class="fill">
            <div class="row">
              <b>{{ member.name }}</b>
              <span class="badge">{{ member.active ? '已启用' : '已停用' }}</span>
            </div>
            <p class="hint">{{ member.key_count }} 把密钥 · {{ date(member.created) }} 创建</p>
            <p class="hint">{{ member.models.length ? member.models.join('、') : '全部模型' }}</p>
          </div>
          <div class="row">
            <button :disabled="busy" @click="edit(member)">编辑</button>
            <button :disabled="busy" @click="change(member)">{{ member.active ? '停用' : '启用' }}</button>
            <button class="danger" :disabled="busy" @click="change(member, true)">删除</button>
          </div>
        </div>
      </section>
      <Sheet v-if="editing" :title="selected ? '编辑成员' : '添加成员'" :busy="busy" @close="editing = false">
        <form id="member-editor" class="stack" @submit.prevent="save">
          <label>
            成员名称
            <input v-model.trim="title" placeholder="例如 本机协作者" autofocus maxlength="80" required />
          </label>
          <label class="check">
            <input type="checkbox" v-model="limited" />
            仅授权指定模型
          </label>
          <template v-if="limited">
            <label>
              模型仓库和组织
              <textarea
                v-model.trim="repoRules"
                rows="3"
                placeholder="每行一个，例如 Qwen/Qwen3-4B 或 unsloth/*"
              ></textarea>
            </label>
            <p class="hint">可以填写仓库规则，也可以选择已加载的模型。两者满足任一即可。</p>
            <label v-for="model in new Set([...models, ...allowed])" class="check" :key="model">
              <input type="checkbox" v-model="allowed" :value="model" />
              {{ model }}
            </label>
          </template>
          <p class="hint">有效范围为成员和密钥共同允许的模型。取消限定会放宽该成员已有密钥的可用范围。</p>
        </form>
        <template #footer>
          <button class="secondary" @click="editing = false">取消</button>
          <button class="primary" form="member-editor" :disabled="busy || !title">保存成员</button>
        </template>
      </Sheet>
      <section class="panel stack">
        <h2>权限管理</h2>
        <div class="between">
          <h3>项目与文件访问</h3>
          <button @click="navigate('projects')">管理关联目录</button>
        </div>
        <div class="between">
          <h3>搜索与连接器</h3>
          <button @click="navigate('connectors')">检查工具权限</button>
        </div>
        <div class="between">
          <h3>无人值守任务</h3>
          <button @click="navigate('tasks')">查看授权任务</button>
        </div>
      </section>
    </template>
  </div>
</template>
