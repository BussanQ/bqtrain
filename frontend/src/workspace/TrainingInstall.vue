<script setup lang="ts">
import { computed, ref, watch, nextTick } from 'vue'
import { Download, Wrench } from 'lucide-vue-next'
import { route, external, type TrainingInstallPlan } from '../api'
import { label } from '../words'
import { bytes } from './common'
const props = defineProps<{
  plan?: TrainingInstallPlan
  available: boolean
  busy: boolean
  choice: string
  options: { id: string; name: string }[]
}>()
const emit = defineEmits<{ install: []; repair: [] }>()
const panel = ref<HTMLElement>()
function name(id: string) {
  return label(props.options.find((o) => o.id === id)?.name || id.toUpperCase())
}
const selected = computed(() => (props.choice === 'auto' ? props.plan?.detected || 'auto' : props.choice))
watch(
  [() => route.key, panel],
  async () => {
    if (route.page === 'runtime' && route.params.section === 'install') {
      await nextTick()
      panel.value?.scrollIntoView({ block: 'center' })
    }
  },
  { immediate: true }
)
</script>
<template>
  <div class="training-install" ref="panel">
    <div class="install-head">
      <h3>{{ plan?.existing ? '安装和修复' : '启用完整训练环境' }}</h3>
      <small v-if="plan?.free_bytes">工作区可用空间 {{ bytes(plan.free_bytes) }}</small>
    </div>
    <p v-if="plan?.broken" class="warn">已配置的解释器缺失或与当前系统不兼容。可修复安装，也可选择其他解释器。</p>
    <p v-if="plan?.existing">
      {{
        plan.managed ? '当前使用 BQTrain 安装的独立环境。' : '当前使用外部解释器，修复时不会改动它。'
      }}
      修复会新建并验证一个环境，成功后切换。旧环境、会话、模型和设置都会保留。
    </p>
    <p v-else>添加 PyTorch 或 MLX 后可训练和导出模型。安装可能需要数 GB 空间。原有模型与会话会保留。</p>
    <p v-if="selected === 'cpu'" class="hint">CPU 训练通常耗时较长，建议先使用小模型和短序列。</p>
    <p v-if="plan?.free_bytes && plan.free_bytes < 5 * 1024 ** 3" class="warn">
      工作区可用空间不足 5 GiB。安装前建议释放磁盘空间。
    </p>
    <div class="actions" v-if="available">
      <button v-if="plan?.existing" class="secondary" :disabled="busy" @click="emit('repair')">
        <Wrench :size="15" />
        修复安装 · {{ name(plan.repair) }}
      </button>
      <button :class="plan?.existing ? 'secondary' : 'primary'" :disabled="busy" @click="emit('install')">
        <Download :size="15" />
        {{ plan?.existing ? '安装独立环境' : '安装完整环境' }} · {{ name(selected) }}
      </button>
    </div>
    <div v-else class="actions">
      <span>安装 uv 后可创建独立训练环境。</span>
      <button class="secondary" @click="external('https://docs.astral.sh/uv/getting-started/installation/')">
        获取 uv
      </button>
    </div>
  </div>
</template>
<style scoped>
.training-install {
  display: grid;
  gap: 9px;
  padding: 14px;
  border: 1px solid var(--border);
  border-radius: 12px;
  background: var(--soft);
}
.install-head,
.actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.install-head {
  justify-content: space-between;
}
h3,
p {
  margin: 0;
}
p,
small {
  color: var(--muted);
  font-size: 13px;
  line-height: 1.6;
}
.warn {
  color: var(--danger);
}
.actions button {
  white-space: normal;
  min-height: 32px;
  height: auto;
}
</style>
