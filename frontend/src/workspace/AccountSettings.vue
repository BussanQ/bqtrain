<script setup lang="ts">
import { ref, onDeactivated } from 'vue'
import { Copy, KeyRound, Pencil, Plus, RefreshCw, Trash2, UserRound } from 'lucide-vue-next'
import { api, copy, confirmAction, desktop, engine, notify } from '../api'
import { date, esc, lines, useAction, useLoad } from './common'
import Sheet from './Sheet.vue'
const base = '/api/accounts'
const self = ref<any>(),
  accounts = ref<any[]>([]),
  item = ref<any>(),
  name = ref(''),
  access = ref(''),
  alias = ref(''),
  modal = ref(''),
  setupCode = ref(''),
  expires = ref('')
const current = ref(''),
  next = ref(''),
  verify = ref('')
const { busy, perform } = useAction()
const { error, loading, reload } = useLoad(async () => {
  self.value = await api('/api/auth/account')
  if (self.value.role === 'owner') {
    accounts.value = (await api(base)).accounts
    alias.value = accounts.value.find((a) => a.role === 'owner')?.login_alias || ''
  }
})
function close() {
  modal.value = setupCode.value = current.value = next.value = verify.value = ''
}
onDeactivated(close)
function open(which: string, a?: any) {
  item.value = a
  name.value = a?.username || ''
  access.value = (a?.model_allowlist || []).join('\n')
  modal.value = which
}
function save(which: string, a?: any) {
  perform(async () => {
    const p = a ? base + '/' + esc(a.account_id) : base
    if (which === 'password') {
      if (next.value !== verify.value) throw new Error('两次输入的新密码不一致')
      if (/\s/.test(next.value) || next.value.length < 8) throw new Error('密码至少 8 位，不能包含空格')
      if (!(await confirmAction('修改当前账户密码并撤销旧会话？'))) return
      await desktop().ChangePassword(current.value, next.value)
    } else if (which === 'create' || which === 'reset') {
      if (
        which === 'reset' &&
        !(await confirmAction('为 ' + a.username + ' 重新生成设置码？该账户需要使用新代码设置密码。'))
      )
        return
      const result =
        which === 'create' ? await api(base, { username: name.value }) : await api(p + '/setup-code', {})
      setupCode.value = result.setup_code
      expires.value = result.setup_code_expires_at
      item.value = result.account
      modal.value = 'code'
      await reload()
      return
    } else if (which === 'rename') await api(p + '/username', { username: name.value }, 'PUT')
    else if (which === 'access') await api(p + '/model-access', { model_allowlist: lines(access.value) }, 'PUT')
    else if (which === 'alias') await api(base + '/owner/login-alias', { login_alias: alias.value || null }, 'PUT')
    else if (which === 'active') {
      if (
        !(await confirmAction(
          a.is_active
            ? '停用 ' + a.username + '？正在运行的任务会被取消。'
            : '恢复 ' + a.username + ' 的访问权限？'
        ))
      )
        return
      await api(p, { is_active: !a.is_active }, 'PATCH')
    } else if (which === 'delete') {
      if (!(await confirmAction('永久删除 ' + a.username + ' 及该账户的数据？此操作无法恢复。'))) return
      await api(p, undefined, 'DELETE')
    }
    close()
    notify('账户已更新')
    await reload()
  })
}
</script>
<template>
  <div class="stack">
    <div class="between">
      <h2>账户与权限</h2>
      <button class="icon" title="刷新" @click="reload">
        <RefreshCw :size="15" :class="{ spin: loading }" />
      </button>
    </div>
    <p class="failure" v-if="error">{{ error }}</p>
    <section class="panel stack" v-if="self">
      <div class="between">
        <div class="row fill">
          <UserRound :size="18" />
          <b class="truncate">{{ self.username }}</b>
          <span class="badge tinted">{{ self.role === 'owner' ? '管理员' : '成员' }}</span>
        </div>
        <button class="secondary" @click="open('password')">修改密码</button>
      </div>
      <p class="hint break">{{ engine?.config.remote ? '远程服务' : '本机服务' }} · {{ engine?.origin }}</p>
      <label v-if="self.role === 'owner'">
        管理员登录别名
        <div class="row">
          <input placeholder="留空使用默认用户名" v-model.trim="alias" />
          <button class="secondary" :disabled="busy" @click="save('alias')">保存别名</button>
        </div>
      </label>
    </section>
    <section class="panel stack" v-if="self?.role === 'owner'">
      <div class="between">
        <h2>成员账户</h2>
        <button class="primary" @click="open('create')">
          <Plus :size="14" />
          添加成员
        </button>
      </div>
      <p class="hint">成员账户有独立的工作区。启用多账户后，部分需要完全访问的工具和免密访问会受到服务端限制。</p>
      <div class="list">
        <div class="between" v-for="a in accounts.filter((x) => x.role !== 'owner')" :key="a.account_id">
          <div class="col fill">
            <b class="truncate">{{ a.username }}</b>
            <span class="hint">
              {{ !a.is_active ? '已停用' : a.setup_code_pending ? '等待设置密码' : '已启用' }} ·
              {{ a.model_allowlist?.length ? a.model_allowlist.length + ' 条模型规则' : '所有模型' }}
            </span>
          </div>
          <div class="tools">
            <button class="secondary" @click="open('access', a)">模型权限</button>
            <button @click="save('active', a)" :disabled="busy">{{ a.is_active ? '停用' : '启用' }}</button>
            <button class="icon" @click="open('rename', a)" title="重命名"><Pencil :size="15" /></button>
            <button class="icon" @click="save('reset', a)" :disabled="busy" title="新设置码">
              <KeyRound :size="15" />
            </button>
            <button class="icon danger" @click="save('delete', a)" :disabled="busy" title="删除成员">
              <Trash2 :size="15" />
            </button>
          </div>
        </div>
      </div>
      <p class="callout" v-if="!accounts.some((x) => x.role !== 'owner')">当前只有管理员账户</p>
    </section>
    <Sheet v-if="modal === 'password'" title="修改登录密码" :busy="busy" @close="close">
      <form class="stack" @submit.prevent="save('password')">
        <p v-if="engine?.managedLogin" class="callout">
          本机管理员的密码会同步保存到 BQTrain 专用目录的 local.key，供下次自动登录使用。
        </p>
        <label v-else>
          当前密码
          <input type="password" v-model="current" required autocomplete="current-password" />
        </label>
        <label>
          新密码
          <input
            type="password"
            v-model="next"
            required
            minlength="8"
            autocomplete="new-password"
            placeholder="至少 8 位，不含空格"
          />
        </label>
        <label>
          再次输入
          <input type="password" v-model="verify" required autocomplete="new-password" />
        </label>
        <div class="end"><button class="primary" :disabled="busy">更改密码</button></div>
      </form>
    </Sheet>
    <Sheet
      v-if="modal === 'create' || modal === 'rename'"
      :title="modal === 'create' ? '添加成员' : '重命名成员'"
      :busy="busy"
      @close="close"
    >
      <form class="stack" @submit.prevent="save(modal, item)">
        <label>
          用户名
          <input v-model.trim="name" required autofocus />
        </label>
        <div class="end">
          <button class="primary" :disabled="!name || busy">
            {{ modal === 'create' ? '创建并获取设置码' : '保存' }}
          </button>
        </div>
      </form>
    </Sheet>
    <Sheet v-if="modal === 'access'" title="设置模型权限" :busy="busy" @close="close">
      <form class="stack" @submit.prevent="save('access', item)">
        <p class="hint">
          允许 {{ item.username }} 使用以下模型。每行填写模型 ID 或组织通配符，例如 unsloth/*。留空允许所有模型。
        </p>
        <textarea v-model="access" rows="7" class="mono" placeholder="所有模型"></textarea>
        <div class="end"><button class="primary" :disabled="busy">保存权限</button></div>
      </form>
    </Sheet>
    <Sheet v-if="modal === 'code'" title="成员设置码" @close="close">
      <div class="stack">
        <p>
          {{ item.username }} 可用此代码登录并设置新密码。请通过可信渠道交付，代码在 {{ date(expires) }} 到期。
        </p>
        <div class="row">
          <input type="password" readonly :value="setupCode" />
          <button class="secondary" @click="copy(setupCode)">
            <Copy :size="14" />
            复制代码
          </button>
        </div>
        <div class="end"><button class="primary" @click="close">完成</button></div>
      </div>
    </Sheet>
  </div>
</template>
