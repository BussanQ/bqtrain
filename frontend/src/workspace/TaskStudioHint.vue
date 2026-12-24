<script setup lang="ts">
import { computed } from 'vue'
import { engine, startStudio, studioConnected, studioStarting } from '../api'

const props = defineProps<{ reason: string; busy: boolean; queued?: boolean }>()
const emit = defineEmits<{ configure: [] }>()
const switching = computed(() => studioStarting.value || engine.value?.studioStarting || engine.value?.studioStopping)
const configure = computed(() => engine.value?.studioLogin || !engine.value?.python)
async function activate() {
  if (props.busy || switching.value || studioConnected() || engine.value?.config.remote) return
  if (configure.value) emit('configure')
  else await startStudio()
}
</script>

<template>
  <div class="callout tools" role="status">
    <span class="fill">
      {{ reason }}
      <template v-if="engine?.studioLogin">请在运行环境登录或重设密码。</template>
      <template v-else-if="!engine?.python">请在运行环境选择或安装 Python 解释器。</template>
      <template v-else>{{ queued ? '任务已排队，启动后会继续执行。' : '启动后会继续处理等待中的任务。' }}</template>
    </span>
    <button type="button" class="secondary" :disabled="busy || switching" @click="activate">
      {{ engine?.studioStopping ? '正在停止' : switching ? '正在启动' : configure ? '运行环境' : '启动 Studio' }}
    </button>
  </div>
</template>
