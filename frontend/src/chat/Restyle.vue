<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { Boxes, Download, Film, Images, Loader2, RefreshCw, Square, WandSparkles } from 'lucide-vue-next'
import { api, blob, blobURL, confirmAction, download, nativeOwner, notify, route } from '../api'
import { bytes, duration, errorText, useAction, useLoad } from '../workspace/common'
import { assetPath, mediaLoopback, type Plan } from './media'
import CosmosGuard from './CosmosGuard.vue'
import type { Provider } from './protocol'

type Job = {
  id?: string
  active: boolean
  phase: string
  pending?: boolean
  step?: number
  total?: number
  seed?: number
  num_frames?: number
  error?: string
  video?: { id: string }
  eta_seconds?: number
  bytes_total?: number
  bytes_done?: number
}
type Environment = {
  available: boolean
  can_setup?: boolean
  local?: boolean
  local_weights?: boolean
  guard_ready?: boolean
  missing?: string[]
  weights?: string
  refusal?: string
  reason?: string
  vram_gib?: number
  setup: Job
}
type Preview = {
  frames: number
  seconds: number
  source_seconds?: number
  width: number
  height: number
  frame_jpeg: string
  edges_jpeg: string
}
const native = nativeOwner()
const providers = ref<Provider[]>([])
const providerId = ref('')
const localModel = computed(() => providerId.value === '@local')
const generative = computed(() => !!providerId.value)
const path = '/api/inference/video/restyle'
const phases: Record<string, string> = {
  engine: '安装引擎',
  download: '下载权重',
  merge: '合并权重',
  vae: '准备解码器',
  quantize: '量化',
  edges: '计算边缘',
  loading: '加载模型',
  generate: '迁移风格',
  decode: '解码',
  export: '导出视频',
  done: '已完成',
  cancelled: '已取消',
  error: '运行失败',
}
const clips = { input: '输入', control: '边缘', output: '结果' }
const channel = ref<keyof typeof clips>('output')
const status = ref<Environment>(),
  job = ref<Job>(),
  input = ref<HTMLInputElement>(),
  sequence = ref<HTMLInputElement>()
const files = shallowRef<File[]>([]),
  clip = ref(true),
  preview = ref<Preview>(),
  problem = ref('')
const prompt = ref(''),
  seed = ref<number | ''>(''),
  installing = ref(false),
  upload = shallowRef<AbortController>()
const setup = computed(() => status.value?.setup)
const { busy, perform } = useAction()
const locked = computed(
  () => busy.value || job.value?.active || job.value?.pending || setup.value?.active || !!upload.value
)
const videoPath = computed(
  () => path + '/' + encodeURIComponent(job.value?.id || '') + '/' + channel.value + '.mp4'
)
const { reload, loading, error } = useLoad(async () => {
  const [state, task, sources] = await Promise.all([
    api<Environment>(path + '/status'),
    api<Job>(path + '/progress'),
    native && !job.value?.active ? api<Provider[]>('/api/inference/media/providers').catch(() => []) : null,
  ])
  if (sources) providers.value = sources.filter((p) => p.is_enabled && mediaLoopback(p))
  if (job.value?.active && !task.active && task.phase === 'done') {
    channel.value = 'output'
    notify(task.video ? '风格迁移完成，视频已加入生成记录' : '风格迁移完成，请及时保存视频')
  }
  status.value = state
  job.value = task
}, 0)
let timer = 0
watch([() => !!job.value?.active, () => !!setup.value?.active, () => !!job.value?.pending, loading], () => {
  clearTimeout(timer)
  if (!loading.value && (job.value?.active || setup.value?.active || job.value?.pending))
    timer = window.setTimeout(reload, 1500)
})
onBeforeUnmount(() => {
  clearTimeout(timer)
  upload.value?.abort()
})
function payload() {
  const data = new FormData()
  for (const f of files.value) data.append(clip.value ? 'video' : 'frames', f)
  return data
}
async function readFiles(selected: File[], isClip: boolean) {
  if (!selected.length || locked.value) return
  preview.value = undefined
  problem.value = ''
  files.value = []
  if (!isClip && (selected.length < 5 || selected.length > 121)) {
    problem.value = '请选择 5 至 121 张连续帧。'
    return
  }
  if (selected.reduce((n, f) => n + f.size, 0) > 512 * 1024 * 1024) {
    problem.value = '源文件合计不能超过 512 MiB。'
    return
  }
  files.value = selected
  clip.value = isClip
  const ctrl = (upload.value = new AbortController())
  try {
    preview.value = await api<Preview>(path + '/preview', payload(), 'POST', undefined, ctrl.signal)
  } catch (e) {
    if (!ctrl.signal.aborted) problem.value = errorText(e)
  } finally {
    upload.value = undefined
  }
}
function select(el: HTMLInputElement | undefined, isClip: boolean) {
  if (!el?.files?.length) return
  const selected = Array.from(el.files)
  el.value = ''
  void readFiles(selected, isClip)
}
watch(
  () => route.key,
  async (_, __, cleanup) => {
    if (route.page !== 'media' || route.params.type !== 'restyle' || !route.params.video || locked.value) return
    let alive = true
    cleanup(() => (alive = false))
    try {
      const data = await blob(assetPath('video', route.params.video))
      if (alive) await readFiles([new File([data], '视频生成记录.mp4', { type: 'video/mp4' })], true)
    } catch (e) {
      if (alive) problem.value = errorText(e)
    }
  },
  { immediate: true }
)
function command(action: 'setup' | 'setup/cancel' | 'generate' | 'cancel' | 'unload') {
  perform(async () => {
    if (action === 'setup') {
      const plan = await api<Plan>(path + '/setup/plan', {})
      if (
        !(await confirmAction(
          '为本机风格迁移下载 Cosmos 3 Nano，预计 ' +
            bytes(plan.total_bytes) +
            '。仓库版本 ' +
            (plan.revision?.slice(0, 12) || '已缓存') +
            '。继续？'
        ))
      )
        return
      installing.value = true
      const check = window.setInterval(() => void reload(), 1500)
      try {
        await api(path + '/setup', {
          confirmed: true,
          download_files: plan.entries[0]?.files,
          revision: plan.revision,
          hub_source: plan.hub_source,
        })
        notify('已准备本机风格迁移模型')
      } finally {
        clearInterval(check)
        installing.value = false
        await reload()
      }
    } else if (action === 'generate') {
      if (localModel.value && !(await confirmAction('风格迁移需要占用 GPU，服务可能会卸载其他模型。继续运行？')))
        return
      const data = payload()
      if (generative.value) {
        if (localModel.value) data.set('filter', 'diffusers')
        else data.set('provider_id', providerId.value)
        data.set('prompt', prompt.value.trim())
        if (seed.value !== '') data.set('seed', String(seed.value))
      } else data.set('filter', 'ink')
      job.value = await api<Job>(path, data)
      channel.value = 'output'
    } else {
      if (
        action === 'unload' &&
        !(await confirmAction(native ? '清除输入和边缘预览？保留视频记录。' : '卸载风格迁移模型并释放显存？'))
      )
        return
      await api(path + '/' + action, {})
      notify(action === 'unload' ? (native ? '已清除预览' : '已卸载模型') : '已请求取消')
    }
    await reload()
  })
}
</script>
<template>
  <div class="media-workspace restyle">
    <div class="controls panel">
      <div class="between">
        <h3>视频风格迁移</h3>
        <button class="icon" title="刷新状态" @click="reload">
          <RefreshCw :size="15" :class="{ spin: loading }" />
        </button>
      </div>
      <p class="hint">
        上传视频或按文件名排序的一组图像，用画面边缘保留原来的构图和动作。最多处理 121 帧，输出为 30 fps
        的无声短片。
      </p>
      <input hidden type="file" ref="input" accept="video/*" @change="select(input, true)" />
      <input
        hidden
        type="file"
        multiple
        ref="sequence"
        accept="image/png,image/jpeg,image/webp"
        @change="select(sequence, false)"
      />
      <div class="button-row">
        <button class="secondary" :disabled="locked" @click="input?.click()">
          <Film :size="15" />
          选择视频
        </button>
        <button class="secondary" :disabled="locked" @click="sequence?.click()">
          <Images :size="15" />
          图像序列
        </button>
      </div>
      <div class="source" v-if="files.length">
        <div class="truncate">{{ clip ? files[0].name : files.length + ' 张图像' }}</div>
        <small>{{ bytes(files.reduce((n, f) => n + f.size, 0)) }}</small>
      </div>
      <div class="row" v-if="upload">
        <Loader2 class="spin" :size="14" />
        正在预览
        <button @click="upload.abort()">取消</button>
      </div>
      <p class="danger" v-if="problem">{{ problem }}</p>
      <label v-if="native" class="field">
        处理方式
        <select v-model="providerId" :disabled="locked">
          <option value="">本机线稿滤镜</option>
          <option value="@local" v-if="status?.local">本机 Cosmos 3 Nano · Diffusers</option>
          <option v-for="p of providers" :key="p.id" :value="p.id">Cosmos3 · {{ p.display_name }}</option>
        </select>
        <small v-if="!providerId">
          提取边缘并导出黑白线稿。可在配置计算环境后使用本机 Cosmos 3，或连接本机 sd-server。
        </small>
        <small v-else-if="localModel">本机按边缘迁移风格，可填写文字描述或完整的 JSON 场景描述。</small>
        <small v-else>提示词与控制边缘会发送给选定的本机 sd-server。</small>
      </label>
      <CosmosGuard v-if="localModel" />
      <label v-if="generative" class="field">
        新画面描述
        <textarea
          rows="5"
          v-model="prompt"
          :disabled="locked"
          placeholder="描述目标风格、场景、光线与材质"
        ></textarea>
      </label>
      <label v-if="generative" class="field">
        随机种子
        <input
          type="number"
          v-model.number="seed"
          placeholder="随机"
          min="0"
          max="2147483647"
          :disabled="locked"
        />
      </label>
      <button
        class="primary"
        :disabled="
          locked ||
          !preview ||
          !status?.available ||
          (localModel && !status?.local_weights) ||
          (generative &&
            (!prompt.trim() || (seed !== '' && (!Number.isInteger(seed) || seed < 0 || seed > 2147483647))))
        "
        @click="command('generate')"
      >
        <WandSparkles :size="16" />
        开始迁移
      </button>
      <div class="engine">
        <div class="row">
          <Boxes :size="16" />
          <b>{{ native ? '本机视频处理' : 'Cosmos3 Nano' }}</b>
          <span class="badge">{{ status?.available ? '已就绪' : status ? '缺少组件' : '检查中' }}</span>
        </div>
        <small v-if="status?.weights">{{ status.weights }} · 可用显存 {{ status.vram_gib }} GiB</small>
        <p class="hint" v-if="status?.refusal || status?.reason">
          {{ translateUI(status?.refusal || status?.reason || '') }}
        </p>
        <template v-if="setup?.active">
          <p>
            {{ translateUI(phases[setup.phase] || '正在准备') }}
            <small v-if="setup.bytes_total">{{ bytes(setup.bytes_done) }} / {{ bytes(setup.bytes_total) }}</small>
          </p>
          <progress :value="setup.bytes_total ? (setup.bytes_done || 0) / setup.bytes_total : undefined" max="1" />
          <button
            class="secondary"
            @click="
              api(path + '/setup/cancel', {})
                .then(reload)
                .catch((e) => (problem = errorText(e)))
            "
          >
            取消安装
          </button>
        </template>
        <template v-else-if="localModel && status?.can_setup">
          <button :disabled="locked" class="secondary" @click="command('setup')">
            <Download :size="15" />
            {{ installing ? '正在下载模型' : '检查并下载模型' }}
          </button>
        </template>
        <button
          v-else-if="status?.available && (!native || job?.id)"
          class="secondary"
          :disabled="locked"
          @click="command('unload')"
        >
          {{ native ? '清除预览' : '卸载模型' }}
        </button>
        <p class="danger" v-if="setup?.error || error">{{ setup?.error || error }}</p>
      </div>
    </div>
    <div class="viewer">
      <div v-if="preview" class="panel stack">
        <div class="between">
          <h3>控制预览</h3>
          <span class="hint">
            {{ preview.width }} × {{ preview.height }} · {{ preview.frames }} 帧 · {{ duration(preview.seconds) }}
          </span>
        </div>
        <div class="pair">
          <figure>
            <img :src="'data:image/jpeg;base64,' + preview.frame_jpeg" alt="原画面" />
            <figcaption>原画面</figcaption>
          </figure>
          <figure>
            <img :src="'data:image/jpeg;base64,' + preview.edges_jpeg" alt="控制边缘" />
            <figcaption>控制边缘</figcaption>
          </figure>
        </div>
        <small v-if="preview.source_seconds && preview.source_seconds - preview.seconds > 0.2" class="hint">
          原视频长 {{ duration(preview.source_seconds) }}，仅处理前 {{ duration(preview.seconds) }}。
        </small>
      </div>
      <div class="output">
        <template v-if="job?.active || job?.pending">
          <Loader2 class="spin" :size="26" />
          <h3>{{ translateUI(phases[job.phase] || '准备中') }}</h3>
          <progress :value="job.total ? job.step : undefined" :max="job.total || 1" />
          <p v-if="job.total">
            {{ job.step }} / {{ job.total }}
            <span v-if="job.eta_seconds">· 预计剩余 {{ duration(job.eta_seconds) }}</span>
          </p>
          <button v-if="job.id" :disabled="busy" class="secondary" @click="command('cancel')">
            <Square :size="14" />
            取消任务
          </button>
        </template>
        <template v-else-if="job?.phase === 'done' && job.id">
          <div class="row">
            <button v-for="(name, k) of clips" :class="{ primary: channel === k }" @click="channel = k">
              {{ name }}
            </button>
          </div>
          <video :src="blobURL(videoPath)" controls playsinline preload="metadata"></video>
          <p>
            <span v-if="job.seed != null">种子 {{ job.seed }} ·</span>
            {{ job.num_frames }} 帧
          </p>
          <button class="secondary" @click="download(videoPath, channel + '-' + job.id + '.mp4')">
            <Download :size="14" />
            保存{{ clips[channel] }}
          </button>
        </template>
        <p v-else-if="job?.error" class="danger">{{ job.error }}</p>
        <template v-else>
          <Film :size="31" />
          <h3>{{ job?.phase === 'cancelled' ? '已取消' : '风格迁移结果' }}</h3>
          <p>先预览画面和控制边缘，再开始处理。</p>
        </template>
      </div>
    </div>
  </div>
</template>
<style scoped>
.restyle {
  overflow-wrap: anywhere;
}
.engine {
  display: grid;
  gap: 12px;
  border-top: 1px solid var(--border);
  padding-top: 16px;
}
.source {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.source small {
  white-space: nowrap;
}
.engine progress,
video {
  width: 100%;
}
video {
  max-height: 50vh;
}
.pair {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}
figure {
  margin: 0;
  text-align: center;
  color: var(--muted);
  font-size: 12px;
}
img {
  width: 100%;
  border-radius: 8px;
}
</style>
