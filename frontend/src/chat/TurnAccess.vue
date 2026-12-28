<script setup lang="ts">
import { ref } from 'vue'
import { ShieldAlert } from 'lucide-vue-next'
import { browserMode } from '../web'
import Dialog from './Dialog.vue'
import type { Chat } from './useChat'
const { chat } = defineProps<{ chat: Chat }>()
const secret = ref<HTMLInputElement>()
function finish(confirmed = false) {
  const value = secret.value?.value || ''
  if (secret.value) secret.value.value = ''
  chat.turnAccess.answer(confirmed ? value : undefined)
}
</script>
<template>
  <aside v-if="chat.turnAccess.next || chat.primary.job?.turnMode" class="notice row" role="status">
    <ShieldAlert :size="16" />
    <strong v-if="(chat.primary.job?.turnMode || chat.turnAccess.next) === 'full'">完全访问</strong>
    <strong v-else-if="(chat.primary.job?.turnMode || chat.turnAccess.next) === 'software'">仅软件防护</strong>
    <strong v-else>本轮自动运行</strong>
    <template v-if="chat.primary.job?.turnMode">
      <span>授权只在这一轮生效</span>
      <button type="button" class="secondary" @click="chat.stop()">停止并撤销</button>
    </template>
    <template v-else>
      <span>发送前需确认，限下一条本机文字消息</span>
      <button type="button" class="secondary" @click="chat.turnAccess.reset">取消授权申请</button>
    </template>
  </aside>
  <Dialog v-if="chat.turnAccess.review" title="确认本轮工具权限" @close="finish()">
    <form class="stack" @submit.prevent="finish(true)">
      <b class="break">{{ chat.turnAccess.review.model }}</b>
      <p v-if="chat.turnAccess.review.mode === 'automatic'">
        只为本轮自动批准所选工具。系统沙盒保持开启。联网工具和 MCP 可能向外发送数据。
      </p>
      <p v-else-if="chat.turnAccess.review.mode === 'software'">
        本轮 Python 和终端将在系统沙盒外运行，每条命令仍会询问。命令可以访问本机账号的文件和网络。
      </p>
      <p v-else class="danger">
        完全访问会让模型在系统沙盒外自动执行本轮命令。它可读取、删除或外发账号能访问的文件。恶意提示可能造成数据丢失或泄露。
      </p>
      <div class="break">
        <b>本轮工具</b>
        · {{ chat.turnAccess.review.tools.join(', ') }}
        <span v-if="chat.turnAccess.review.connections">MCP × {{ chat.turnAccess.review.connections }}</span>
      </div>
      <p class="hint">
        项目写入、受信任文件夹写入、待办修改和要求审批的 MCP 调用仍需单独确认。不能转后台，最长 30
        分钟，停止后已执行的操作不会回滚。
      </p>
      <label v-if="browserMode" class="stack">
        输入本机属主密码确认
        <input ref="secret" type="password" required maxlength="512" autocomplete="current-password" autofocus />
      </label>
      <div class="row end">
        <button type="button" class="secondary" @click="finish()">取消</button>
        <button type="submit" :class="chat.turnAccess.review.mode === 'full' ? 'danger' : 'primary'">
          确认并发送本轮
        </button>
      </div>
    </form>
  </Dialog>
</template>
<style scoped>
.notice {
  align-items: center;
  justify-content: center;
  flex-wrap: wrap;
  gap: 6px;
  border: 1px solid var(--line);
  background: var(--panel);
  color: var(--text);
  padding: 6px 10px;
  border-radius: 10px;
  font-size: 12px;
  margin: 0 auto 6px;
}
.notice strong {
  color: var(--danger);
}
.notice button {
  font-size: 12px;
  padding: 3px 6px;
}
.break {
  overflow-wrap: anywhere;
}
.end {
  justify-content: flex-end;
}
</style>
