<script setup lang="ts">
import { ref } from 'vue'
import { Link } from 'lucide-vue-next'
import { api, alertError, copy, navigate } from '../api'
import Sheet from '../workspace/Sheet.vue'
import { date } from '../workspace/common'
const props = defineProps<{ run: string; sample?: string; chat?: boolean; checkpoint?: boolean }>()
const open = ref(false),
  busy = ref(false),
  enabled = ref(false),
  origin = ref(''),
  hours = ref(24)
const mode = ref('metrics')
const issued = ref<{ url: string; expiresAt: number }>()
const path = '/api/access/previews'
async function show() {
  try {
    const data = await api(path)
    enabled.value = data.enabled
    origin.value = data.origin
    mode.value = 'metrics'
    issued.value = undefined
    open.value = true
  } catch (e) {
    alertError(e)
  }
}
async function issue() {
  busy.value = true
  try {
    issued.value = await api(path, {
      run: props.run,
      sample: props.sample,
      hours: hours.value,
      mode: mode.value === 'metrics' ? 'metrics' : 'chat',
      checkpoint: mode.value === 'checkpoint',
    })
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <button class="icon" title="分享只读预览" @click="show"><Link :size="15" /></button>
  <Sheet v-if="open" title="分享只读预览" :busy="busy" @close="open = false">
    <div class="stack">
      <template v-if="!enabled || !origin">
        <p>请在账户与权限中开启网页服务和公开训练预览。</p>
        <button
          @click="
            () => {
              open = false
              navigate('settings', { tab: 'accounts' })
            }
          "
        >
          前往设置
        </button>
      </template>
      <template v-else-if="issued">
        <code style="word-break: break-all">{{ issued.url }}</code>
        <p>链接将于 {{ date(issued.expiresAt) }} 失效。可在「账户与权限」中提前撤销。</p>
        <button class="secondary" @click="copy(issued.url)">复制预览链接</button>
      </template>
      <template v-else>
        <label v-if="chat">
          分享内容
          <select v-model="mode">
            <option value="metrics">训练指标</option>
            <option value="chat">对话试用 · 训练结果</option>
            <option v-if="checkpoint" value="checkpoint">对话试用 · 最后一个检查点</option>
          </select>
        </label>
        <p v-if="mode !== 'metrics'">
          签发时会加载本地权重。任何持有链接的用户都可向此模型发送文本并占用推理资源。每次最多生成 1024
          个令牌，卸载后暂停试用。
        </p>
        <p v-else>
          持有链接的用户无需登录即可查看{{
            sample ? '这张训练样张' : '本次训练的状态与损失指标'
          }}。请确认所选内容适合分享。
        </p>
        <code>{{ origin }}</code>
        <label>
          有效期（小时）
          <input v-model.number="hours" type="number" step="1" min="1" max="168" />
        </label>
      </template>
    </div>
    <template #footer>
      <button @click="open = false">关闭</button>
      <button
        v-if="enabled && origin && !issued"
        class="primary"
        @click="issue"
        :disabled="busy || !Number.isInteger(hours) || hours < 1 || hours > 168"
      >
        生成链接
      </button>
    </template>
  </Sheet>
</template>
