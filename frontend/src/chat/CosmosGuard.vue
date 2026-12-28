<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ShieldCheck, LoaderCircle } from 'lucide-vue-next'
import { api, confirmAction, external } from '../api'
import { remote, user } from '../web'
import { bytes, humanError } from './protocol'

type Status = {
  ready: boolean
  version: string
  busy: boolean
  can_install: boolean
  installed: boolean
  wheels: string[]
  models: { id: string; repo: string; downloaded: boolean }[]
}
const base = '/api/inference/video/cosmos-guardrail'
const state = ref<Status>()
const running = ref(''),
  error = ref('')
async function refresh() {
  if (remote.value || user.value?.owner === false) return
  try {
    state.value = await api<Status>(base)
  } catch (e) {
    error.value = humanError(e)
  }
}
onMounted(refresh)
async function setup(id?: string) {
  if (!state.value || running.value) return
  const { version, wheels } = state.value
  running.value = '正在检查'
  error.value = ''
  try {
    if (id) {
      const plan = await api<{ bytes: number; repo: string; revision: string; files: string[] }>(base + '/plan', {
        id,
      })
      if (
        !(await confirmAction(
          '从 Hugging Face 下载 ' +
            plan.repo +
            ' 的 ' +
            plan.files.length +
            ' 个文件，共 ' +
            bytes(plan.bytes) +
            '，版本 ' +
            plan.revision.slice(0, 10) +
            '。继续？'
        ))
      )
        return
      running.value = '正在下载，可在下载管理中查看进度'
      await api(base + '/download', { ...plan, confirmed: true })
    } else {
      if (
        !(await confirmAction(
          '通过 uv 将以下包安装到工作区的独立目录，供 Cosmos 检查使用。继续？\n' + wheels.join('、')
        ))
      )
        return
      running.value = '正在安装和验证组件'
      await api(base + '/install', { version, confirmed: true })
    }
  } catch (e) {
    error.value = humanError(e)
  } finally {
    running.value = ''
    await refresh()
  }
}
</script>
<template>
  <details class="guard" :open="!state?.ready">
    <summary>
      <ShieldCheck :size="14" />
      Cosmos 安全检查 · {{ state?.ready ? '已就绪' : '需要配置' }}
    </summary>
    <div class="stack">
      <small>
        生成前检查提示词，生成后处理人脸。NVIDIA 权重需自行获取访问权限，在模型库配置有权限的 Hugging Face 令牌。
      </small>
      <template v-if="state">
        <div class="row">
          <span>cosmos-guardrail {{ state.version }}</span>
          <span v-if="state.installed">已安装</span>
          <button
            type="button"
            class="secondary"
            v-else-if="state.can_install"
            :disabled="!!running || state.busy"
            @click="setup()"
          >
            安装组件
          </button>
          <small v-else>请先在本机配置 uv 和计算环境。</small>
        </div>
        <div v-for="model in state.models" class="row" :key="model.id">
          <button
            type="button"
            class="link"
            @click="external('https://huggingface.co/' + model.repo).catch((e) => (error = humanError(e)))"
          >
            {{ model.repo }}
          </button>
          <span v-if="model.downloaded">已下载</span>
          <button
            class="secondary"
            type="button"
            v-else
            :disabled="!!running || state.busy"
            @click="setup(model.id)"
          >
            检查下载
          </button>
        </div>
        <div class="row" v-if="running || state.busy">
          <LoaderCircle :size="15" class="spin" />
          {{ running || '准备中' }}
          <button
            type="button"
            @click="
              api(base + '/cancel', {})
                .then(refresh)
                .catch((e) => (error = humanError(e)))
            "
          >
            取消
          </button>
        </div>
        <button
          type="button"
          class="secondary"
          :disabled="!!running"
          @click="
            () => {
              error = ''
              refresh()
            }
          "
        >
          刷新状态
        </button>
      </template>
      <small v-else-if="remote || user?.owner === false">请在本机由所有者配置安全检查组件。</small>
      <div v-if="error" class="failure">{{ error }}</div>
    </div>
  </details>
</template>
<style scoped>
.guard {
  font-size: 12px;
}
.guard .row {
  flex-wrap: wrap;
  justify-content: space-between;
}
.guard small {
  color: var(--muted);
  line-height: 1.7;
}
.guard button.link {
  color: var(--accent);
  background: none;
  padding: 0;
  overflow-wrap: anywhere;
  max-width: 100%;
}
</style>
