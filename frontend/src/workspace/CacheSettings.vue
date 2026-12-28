<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref } from 'vue'
import { HardDrive, RefreshCw, Trash2 } from 'lucide-vue-next'
import { api, confirmAction, navigate, notify } from '../api'
import { bytes, esc, useAction, useLoad } from './common'
import Sheet from './Sheet.vue'
const root = '/api/settings/caches'
const info = ref<any>(),
  selected = ref<string[]>([]),
  detail = ref<any>(),
  view = ref(''),
  issues = ref<string[]>([])
const { busy, perform } = useAction()
const { reload, error, loading } = useLoad(async () => {
  info.value = await api(root + '?refresh=true')
})
const names: Record<string, string> = {
  uv: 'uv 包',
  pip: 'pip 包',
  npm: 'npm 包',
  bun: 'Bun 包',
  torch_inductor: 'Torch Inductor',
  torch_extensions: 'Torch 扩展',
  triton: 'Triton',
  cuda: 'CUDA',
  numba: 'Numba',
  matplotlib: 'Matplotlib',
  vllm: 'vLLM',
  unsloth_compiled: 'Unsloth 编译产物',
  hf_xet: 'Xet 分块',
  hf_assets: 'Hub 资源',
  hf_datasets: 'Hub 数据集',
  hf_hub: 'Hub 模型和文件',
  npu_models: 'NPU 模型',
}
const total = computed(() =>
  info.value?.caches
    .filter((x: any) => selected.value.includes(x.key))
    .reduce((t: number, x: any) => t + (x.clear_size_bytes || 0), 0)
)
async function details(c: any) {
  detail.value = await api(root + '/' + esc(c.key) + '/breakdown')
  view.value = translateUI(names[c.key] || c.key)
}
function purge() {
  perform(async () => {
    const keys = selected.value
    if (
      !keys.length ||
      !(await confirmAction(
        '清理 ' +
          keys.map((k) => names[k] || k).join('、') +
          '，预计释放 ' +
          bytes(total.value) +
          '？此操作会删除缓存文件，共享目录内的其他应用也可能要重新下载或编译。',
        '确认清理缓存'
      ))
    )
      return
    const r = await api(root + '/purge', { keys })
    info.value = r.inventory
    issues.value = r.results.flatMap((x: any) => x.errors)
    selected.value = []
    notify('已释放 ' + bytes(r.freed_bytes))
  })
}
</script>
<template>
  <div class="stack">
    <div class="between">
      <h2>存储空间</h2>
      <button class="icon" title="重新计算" @click="reload" :disabled="loading || busy">
        <RefreshCw :size="15" :class="{ spin: loading }" />
      </button>
    </div>
    <p class="failure" v-if="error">{{ error }}</p>
    <template v-if="info">
      <div class="panel stack">
        <div class="between">
          <div class="row">
            <HardDrive :size="19" />
            <b>可用 {{ bytes(info.free_bytes) }}</b>
          </div>
          <span class="hint">共 {{ bytes(info.total_disk_bytes) }}</span>
        </div>
        <progress :max="info.total_disk_bytes || 1" :value="info.total_disk_bytes - info.free_bytes" />
        <div class="between">
          <span>缓存总量 {{ bytes(info.total_bytes) }}</span>
          <span class="positive">可清理 {{ bytes(info.reclaimable_bytes) }}</span>
        </div>
        <div class="tools">
          <button class="secondary" @click="navigate('models')">管理模型</button>
          <button class="secondary" @click="navigate('library')">管理资源</button>
          <button @click="navigate('settings', { tab: 'hub' })">更改路径</button>
        </div>
      </div>
      <div class="between">
        <h3>缓存明细</h3>
        <button class="secondary danger" @click="purge" :disabled="busy || !selected.length">
          <Trash2 :size="14" />
          清理选中项 {{ bytes(total) }}
        </button>
      </div>
      <p class="callout">请核对每项的实际目录。系统包缓存与模型可能由多个应用共用。</p>
      <p v-for="msg in issues" class="failure">{{ msg }}</p>
      <div class="panel list">
        <div v-for="c of info.caches" :key="c.key" class="between">
          <input
            type="checkbox"
            v-model="selected"
            :disabled="busy || !c.purgeable || !c.present"
            :value="c.key"
            :aria-label="translateUI(names[c.key] || c.key)"
          />
          <div class="col fill">
            <b>{{ translateUI(names[c.key] || c.key) }}</b>
            <p class="hint mono" v-for="p in c.paths">{{ p }}</p>
            <p class="hint" v-if="c.blocked_reason">{{ translateUI(c.blocked_reason) }}</p>
          </div>
          <button class="flat-btn" :disabled="!c.present" @click="details(c)">{{ bytes(c.size_bytes) }}</button>
        </div>
      </div>
    </template>
    <Sheet v-if="view" :title="view" @close="view = ''">
      <pre class="code">{{ JSON.stringify(detail, null, 2) }}</pre>
    </Sheet>
  </div>
</template>
<style scoped>
progress {
  width: 100%;
  height: 10px;
}
</style>
