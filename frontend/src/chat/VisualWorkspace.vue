<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref, watch } from 'vue'
import {
  ArrowDownToLine,
  ArrowUp,
  Box,
  CheckCheck,
  Folder,
  Image,
  ImagePlus,
  ListPlus,
  LoaderCircle,
  Plus,
  Power,
  PowerOff,
  RefreshCw,
  Sparkles,
  Square,
  Video,
  X,
} from 'lucide-vue-next'
import { alertError, blob, blobURL, download, navigate, notify, pick } from '../api'
import { bytes } from './protocol'
import { dataURL } from './attachments'
import RemoteCode from '../training/RemoteCode.vue'
import { assetPath, extension, mediumLabel, phaseLabels, type MediaRecord } from './media'
import { useVisual } from './useVisual'
import Gallery from './Gallery.vue'
import { user, restricted, remote } from '../web'
import VisualTokens from './VisualTokens.vue'
import VisualTuning from './VisualTuning.vue'
import VisualPresets from './VisualPresets.vue'
import VisualGrid from './VisualGrid.vue'
import CosmosGuard from './CosmosGuard.vue'
import VisualAssistant from './VisualAssistant.vue'

const props = defineProps<{ kind: 'image' | 'video' }>()
const video = props.kind === 'video'
const kind = props.kind
const label = mediumLabel[kind]
const v = useVisual(kind)
const assistant = ref<InstanceType<typeof VisualAssistant>>()
function segments(items: { id: string; name: string }[]) {
  v.segmenters = items
  if (!items.some((m) => m.id === v.detailer.model)) v.detailer.model = items[0]?.id || ''
}
const sizes = video
  ? [
      [864, 480],
      [1280, 720],
      [720, 1280],
      [1024, 576],
    ]
  : [
      [1024, 1024],
      [1216, 832],
      [832, 1216],
      [1344, 768],
      [768, 1344],
      [512, 512],
    ]
const modelList = 'catalog-' + kind
const chooser = ref<HTMLInputElement>()
const slot = ref<'first' | 'last' | 'control' | 'images' | 'videos' | 'audios' | 'continuation'>('first')
const adapter = ref('')
const current = ref(0)
watch(
  () => v.results,
  () => {
    current.value = 0
  }
)
const result = computed(() => v.results[current.value] || v.results[0])
const previewURL = computed(() => {
  const value = v.progress.preview
  if (!value) return ''
  if (/^data:image\/(png|jpeg|webp);base64,/i.test(value)) return value
  return /^[A-Za-z0-9+/=]+$/.test(value) ? 'data:image/jpeg;base64,' + value : ''
})
const sources = computed(() => {
  const slots = v.references
  return [
    ...(slots.first ? [{ k: 'first' as const, label: video ? '首帧' : '原图', url: slots.first, i: 0 }] : []),
    ...(slots.last ? [{ k: 'last' as const, label: video ? '尾帧' : '蒙版', url: slots.last, i: 0 }] : []),
    ...(slots.control ? [{ k: 'control' as const, label: '控制图', url: slots.control, i: 0 }] : []),
    ...(slots.continuation ? [{ k: 'continuation' as const, label: '续写视频', url: '', i: 0 }] : []),
    ...slots.images.map((url, i) => ({ k: 'images' as const, label: '参考图 ' + (i + 1), url, i })),
    ...slots.audios.map((_, i) => ({ k: 'audios' as const, label: '参考音频 ' + (i + 1), url: '', i })),
    ...slots.videos.map((_, i) => ({ k: 'videos' as const, label: '参考视频 ' + (i + 1), url: '', i })),
  ]
})
const slots = video
  ? ([
      ['first', '首帧'],
      ['last', '尾帧'],
      ['images', '参考图'],
      ['videos', '参考视频'],
      ['audios', '参考音频'],
      ['continuation', '续写视频'],
    ] as const)
  : ([
      ['first', '原图'],
      ['last', '蒙版'],
      ['images', '参考图'],
      ['control', '控制图'],
    ] as const)
const allowedSlots = computed(() =>
  slots.filter(([k]) => {
    if (v.online) return video ? k === 'first' : k !== 'control'
    if (!v.pipeline || !v.family || !video) return true
    if (v.h3 && v.h3Task === 'ref2va') return ['images', 'videos', 'audios'].includes(k)
    if (k === 'continuation') return v.family.startsWith('cosmos3-')
    if (k === 'last') return v.h3 || /wan2\.2-(ti2v|i2v)/.test(v.family)
    if (k === 'first') return v.h3 || /^(cosmos3-|ltx-|wan2\.2-(ti2v|i2v))/.test(v.family)
    return false
  })
)
async function sound(e: Event, i: number) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  const item = v.references.videos[i]
  try {
    if (file.size > 24 * 1024 * 1024) throw new Error('替换音轨不能超过 24 MB')
    item.audio = await dataURL(file)
  } catch (error) {
    alertError(error)
  }
}
function choose(name: typeof slot.value) {
  const el = chooser.value
  if (!el) return
  slot.value = name
  el.accept =
    name === 'videos' || name === 'continuation'
      ? 'video/*'
      : name === 'audios'
        ? 'audio/*'
        : 'image/png,image/webp,image/jpeg'
  el.multiple = ['images', 'videos', 'audios'].includes(name)
  el.click()
}
function removeSource(name: typeof slot.value, index: number) {
  if (name === 'images' || name === 'videos' || name === 'audios') v.references[name].splice(index, 1)
  else {
    v.references[name] = ''
    if (name === 'first' && !video) v.references.last = ''
  }
}
async function addSource(e: Event) {
  const el = e.target as HTMLInputElement
  const files = Array.from(el.files || [])
  el.value = ''
  const name = slot.value
  try {
    for (const file of files) {
      if (file.size > 96 * 1024 * 1024) throw new Error('参考素材过大，请选择小于 96 MB 的文件。')
      const data = await dataURL(file)
      if (name === 'videos') v.references.videos.push({ video: data })
      else if (name === 'images' || name === 'audios') v.references[name].push(data)
      else {
        if (name === 'first' && !video && v.references.first && v.references.first !== data) v.references.last = ''
        v.references[name] = data
      }
    }
  } catch (error) {
    alertError(error)
  }
}
async function browse() {
  try {
    const path =
      v.native && v.engine !== 'diffusers'
        ? await pick('file', '选择模型权重')
        : await pick('directory', '选择模型目录')
    if (path) {
      v.model = path
      v.file = ''
    }
  } catch (e) {
    alertError(e)
  }
}
function addLora() {
  const id = adapter.value.trim()
  if (!id || v.loras.some((row) => row.id === id)) return
  v.loras.push({ id, weight: v.adapters.find((item) => item.id === id)?.weight_default ?? 1 })
  adapter.value = ''
}
async function useAsset(record: MediaRecord) {
  try {
    if (video && v.online) throw new Error('在线视频只支持首帧，请先在视频工具中导出单帧。')
    const media = await blob(assetPath(kind, record.id))
    if (media.size > 96 * 1024 * 1024) throw new Error('输入素材超过 96 MB。')
    if (video) {
      if (v.pipeline && !v.family?.startsWith('cosmos3-')) throw new Error('请先选用支持续写的 Cosmos 3 模型。')
      v.references.continuation = await dataURL(media)
    } else {
      v.references.first = await dataURL(media)
      v.references.last = ''
    }
    notify(video ? '已设置续写视频' : '已设为原图')
  } catch (e) {
    alertError(e)
  }
}
function save(record: MediaRecord) {
  void download(assetPath(kind, record.id), record.id + extension[kind]).catch(alertError)
}
function refresh() {
  if (v.online) void v.readLocalModels()
  void v.sync().catch(alertError)
  void v.refreshQueue()
  v.revision++
}
function cancelAvailable() {
  return v.task === 'benchmark' || v.task === 'load' || (v.task === 'generate' && (!video || !!v.videoId))
}
</script>
<template>
  <div class="media-workspace">
    <form
      class="panel controls"
      @submit.prevent="
        () => {
          current = 0
          v.generate()
        }
      "
    >
      <fieldset :disabled="v.working">
        <div class="between">
          <h3>{{ video ? '视频模型' : '图片模型' }}</h3>
          <button type="button" class="icon" title="刷新状态" @click="refresh"><RefreshCw :size="14" /></button>
        </div>
        <select
          v-if="(!video || v.native) && v.providers.length"
          v-model="v.providerId"
          aria-label="服务来源"
          @change="v.switchProvider"
        >
          <option value="">本地推理</option>
          <option v-for="p in v.providers" :key="p.id" :value="p.id">{{ p.display_name }}</option>
        </select>
        <select
          v-if="v.online && v.provider"
          :aria-label="video ? '视频模型' : '生图模型'"
          :value="v.providerModels.includes(v.model) ? v.model : ''"
          @change="v.model = ($event.target as HTMLSelectElement).value"
        >
          <option v-for="id in v.providerModels" :key="id" :value="id">{{ id }}</option>
          <option value="">{{ v.readingModels ? '正在读取模型…' : '手动输入模型 ID' }}</option>
        </select>
        <small v-if="v.online && v.provider && !v.readingModels && !v.providerModels.length">
          暂无可选的{{ video ? '视频' : '生图' }}模型，请在提供商中读取并勾选，或手动输入模型 ID。
        </small>
        <div v-if="!v.online || !v.providerModels.includes(v.model)" class="row">
          <input
            v-model.trim="v.model"
            :list="modelList"
            aria-label="模型名称"
            required
            :placeholder="v.provider ? '模型 ID' : '选择模型或输入仓库 ID'"
            autocomplete="off"
          />
          <button
            v-if="!v.provider"
            type="button"
            class="icon secondary"
            :title="v.native ? '本地权重文件' : '本地模型目录'"
            @click="browse"
          >
            <Folder :size="15" />
          </button>
        </div>
        <datalist :id="modelList">
          <template v-if="v.provider"><option v-for="id in v.provider.models" :key="id" :value="id" /></template>
          <template v-else>
            <option v-for="m in v.catalog" :key="m.id" :value="m.id">
              {{ m.id === 'Comfy-Org/Wan_2.1_ComfyUI_repackaged' ? translateUI(m.display_name) : m.display_name }}
            </option>
          </template>
        </datalist>
        <div v-if="!v.provider" class="row catalog">
          <select
            aria-label="推荐模型"
            :value="v.picked?.id || ''"
            @change="
              ($event) => {
                v.model = ($event.target as HTMLSelectElement).value
                v.file = ''
              }
            "
          >
            <option value="" disabled>推荐模型（{{ v.catalog.length }}）</option>
            <option v-for="m in v.catalog" :key="m.id" :value="m.id">
              {{ m.id === 'Comfy-Org/Wan_2.1_ComfyUI_repackaged' ? translateUI(m.display_name) : m.display_name }}
              {{ m.size_bytes ? '· ' + bytes(m.size_bytes) : '' }}
            </option>
          </select>
        </div>
        <RemoteCode
          v-if="!v.provider && (v.family === 'moss-image' || /moss.image/i.test(v.model))"
          v-model="v.trustFingerprint"
          :name="v.model"
          token=""
        />
        <div v-if="video && v.pipeline && v.blockedCPU" class="callout">
          本机需要 CPU 生成视频，请由本机管理员在开发者模式中确认并开启。
          <button
            v-if="!remote && !restricted && user?.owner !== false"
            type="button"
            @click="navigate('settings', { tab: 'developer' })"
          >
            开发者模式
          </button>
        </div>
        <CosmosGuard v-if="v.pipeline && v.family?.startsWith('cosmos3-')" />
        <label v-if="v.h3" class="field">
          H3 模型分区
          <select v-model="v.h3Task">
            <option value="fl2va">文生视频与首尾帧</option>
            <option value="ref2va">多素材参考（图像、视频、音频）</option>
          </select>
          <small>只下载所选的 Transformer 分区。更换后请重新选用模型。</small>
        </label>
        <details v-if="!v.provider">
          <summary>模型加载选项</summary>
          <div class="stack">
            <label class="field">
              单文件权重（可选）
              <input v-model="v.file" placeholder="仓库中的 .gguf / .safetensors 路径" />
            </label>
            <label class="field">
              显存策略
              <select v-model="v.memory">
                <option value="auto">自动</option>
                <option value="fast">速度优先</option>
                <option value="balanced">均衡</option>
                <option value="low_vram">低显存</option>
              </select>
            </label>
            <label class="field">
              推理引擎
              <select v-model="v.engine">
                <option value="auto">自动选择</option>
                <option value="diffusers">Diffusers</option>
                <option value="sd_cpp">stable-diffusion.cpp</option>
              </select>
            </label>
            <VisualTuning v-if="v.pipeline" :tuning="v.tuning" :family="v.family" :status="v.status" />
            <label class="field" v-else>
              附加参数（JSON）
              <textarea
                v-model="v.extraLoad"
                rows="2"
                spellcheck="false"
                :placeholder="v.native ? '{}' : '{&quot;speed_mode&quot;:&quot;eager&quot;}'"
              ></textarea>
              <small>{{ v.advanced.load.join('、') }}</small>
            </label>
          </div>
        </details>
        <div v-if="!v.provider" class="button-row">
          <button type="button" class="secondary" :disabled="!v.model" @click="v.check">
            <CheckCheck :size="15" />
            检查依赖
          </button>
          <button type="button" class="secondary" :disabled="!v.model" @click="v.load">
            <Power :size="15" />
            {{ v.native ? (v.canGenerate ? '更新设置' : '选用模型') : v.canGenerate ? '重新加载' : '加载模型' }}
          </button>
          <button
            v-if="v.status.loaded"
            type="button"
            class="icon"
            :title="v.native ? '取消选用' : '卸载模型'"
            @click="v.unload"
          >
            <PowerOff :size="15" />
          </button>
        </div>
        <small v-if="v.pendingSettings">加载设置已变更，请重新选用模型后生成。</small>
        <small v-if="v.provider">
          提示词与参考图将发往 {{ v.provider.display_name }}。请选择支持{{ translateUI(label) }}生成的连接。
          <span v-if="v.native && video">只支持首帧参考，停止本机任务后提供商仍可能继续生成。</span>
          <span v-else-if="v.native">提供商需要返回 b64_json 格式的图片。</span>
        </small>
        <small v-else-if="v.native && !v.status.loaded">
          选择本机权重、模型仓库或提供商。Diffusers 使用完整目录，sd-cli 使用单文件。下载前会显示大小。
        </small>
        <small v-else-if="!v.status.loaded">缺少的模型文件会在加载时下载。可先检查依赖和大小。</small>
        <div v-else class="loaded">
          <i />
          {{ v.status.display_repo_id || v.status.repo_id }} · {{ v.status.engine || v.status.device }}
          {{ v.status.resident_mib ? bytes(v.status.resident_mib * 1024 * 1024) : '' }}
        </div>
        <div v-if="v.plan" class="plan">
          <p v-if="v.plan.incompatible_reason || v.plan.plan_failed" class="danger">
            {{ v.plan.incompatible_reason || '未能确定所需文件。' }}
          </p>
          <p v-else>总计 {{ bytes(v.plan.required_bytes) }} · 待下载 {{ bytes(v.plan.total_bytes) }}</p>
          <p v-if="v.plan.memory" :class="{ danger: v.plan.memory.exceeds }">
            {{ v.plan.memory.source }}可用预算 {{ bytes(v.plan.memory.available_bytes) }} ·
            估算仅含文件大小，实际峰值可能更高
          </p>
          <small v-for="(entry, i) in v.plan.entries" :key="i">
            {{ entry.repo_id }} · {{ bytes(entry.bytes) }}
          </small>
        </div>
        <VisualPresets :kind="kind" :visual="v" v-if="v.native && !v.online" />
        <label class="field">
          提示词
          <textarea
            v-model="v.prompt"
            rows="4"
            required
            :placeholder="
              v.status.prompt_hint || (video ? '描述动作、运镜、场景与节奏' : '描述主体、构图、光线与风格')
            "
          ></textarea>
        </label>
        <VisualAssistant
          ref="assistant"
          @segments="segments"
          v-if="v.native && user?.owner !== false && !restricted"
          :kind="kind"
          :prompt="v.prompt"
          :image="v.references.first"
          :mask="v.references.last"
          :refs="v.references.images"
          @available="v.upscalers = $event"
          @enlarged="
            ($event) => {
              v.results = [$event]
              v.revision++
            }
          "
          @choose="choose('first')"
          @prompt="v.prompt = $event"
          @mask="v.references.last = $event"
        />
        <label v-if="!v.online" class="field">
          负面提示词
          <textarea v-model="v.negative" rows="2" placeholder="希望避免的内容（可选）"></textarea>
        </label>
        <details>
          <summary>参考素材{{ sources.length ? ' · ' + sources.length : '' }}</summary>
          <input ref="chooser" type="file" hidden @change="addSource" />
          <div class="stack">
            <div class="button-row">
              <button
                v-for="opt in allowedSlots"
                :key="opt[0]"
                type="button"
                class="secondary"
                @click="choose(opt[0])"
              >
                <Plus :size="13" />
                {{ translateUI(opt[1]) }}
              </button>
            </div>
            <div v-if="sources.length" class="button-row">
              <button
                v-for="item in sources"
                :key="item.k + item.i"
                type="button"
                class="source"
                @click="removeSource(item.k, item.i)"
              >
                <img v-if="item.url" :src="item.url" alt="" />
                {{ translateUI(item.label) }}
                <X :size="13" />
              </button>
            </div>
            <label class="field" v-if="video && v.references.continuation && !v.online">
              续写起点
              <select v-model="v.scene.keep">
                <option value="last">保留结尾</option>
                <option value="first">保留开头</option>
              </select>
              <small v-if="v.pipeline">从不超过 15 秒的短片中按目标帧率保留 5 帧，居中裁剪到目标尺寸。</small>
            </label>
            <template v-if="v.h3 && v.h3Task === 'ref2va'">
              <small>每段视频最多使用 15 秒。可指定起止时间和新的音轨，留空时使用原声。</small>
              <div class="stack" v-for="(item, i) in v.references.videos" :key="i">
                <b>参考视频 {{ i + 1 }}</b>
                <div class="columns">
                  <label class="field">
                    起点（秒）
                    <input type="number" v-model.number="item.trim_start_seconds" min="0" step=".01" />
                  </label>
                  <label class="field">
                    终点（秒）
                    <input type="number" v-model.number="item.trim_end_seconds" min=".01" step=".01" />
                  </label>
                </div>
                <label class="field">
                  替换音轨
                  <input type="file" accept="audio/*" @change="sound($event, i)" />
                </label>
                <button type="button" v-if="item.audio" @click="item.audio = undefined">恢复原声</button>
              </div>
              <label class="field" v-if="v.references.images.length">
                参考图尺寸
                <select v-model="v.scene.refSize">
                  <option value="match">匹配生成画布</option>
                  <option value="max">短边 2048</option>
                </select>
              </label>
            </template>
            <template v-if="!video && !v.online">
              <label v-if="v.references.first" class="field">
                工作流
                <select v-model="v.workflow">
                  <option value="">图生图 / 局部重绘</option>
                  <option value="edit">编辑</option>
                  <option value="reference">参考</option>
                  <option value="outpaint">扩图</option>
                  <option value="upscale">放大后重绘</option>
                </select>
                <small v-if="v.native && v.workflow === 'outpaint'">
                  宽高请设为大于原图的目标画布，自动保留居中的原图。
                </small>
                <small v-if="v.native && v.workflow === 'reference'">参考模式需要支持参考图的模型。</small>
              </label>
              <label v-if="v.workflow === 'edit' && v.references.last" class="field">
                定位图层
                <select v-model="v.localized">
                  <option value="">重绘蒙版</option>
                  <option value="paint">将选区涂白</option>
                  <option value="mask">作为第二张参考图</option>
                  <option value="annotate">叠加透明标注 PNG</option>
                </select>
                <small>标注 PNG 通过“蒙版”按钮导入，请使用与原图同尺寸的透明图层。</small>
              </label>
              <label class="field" v-if="v.family === 'qwen-image-2.1'">
                参考分辨率
                <select v-model.number="v.referenceSize">
                  <option :value="undefined">自动</option>
                  <option v-for="n in [512, 1024, 2048]" :key="n" :value="n">{{ n }}</option>
                </select>
              </label>
              <template v-if="v.references.last && v.pipeline && !(v.workflow === 'edit' && v.localized)">
                <label class="field">
                  蒙版羽化（像素）
                  <input type="number" v-model.number="v.scene.maskBlur" min="0" max="128" />
                </label>
                <label class="row">
                  <input type="checkbox" v-model="v.scene.localFill" />
                  仅在选区周围重绘
                </label>
                <label v-if="v.scene.localFill" class="field">
                  选区外扩（像素）
                  <input type="number" v-model.number="v.scene.padding" min="0" max="1024" />
                </label>
              </template>
              <label v-if="v.references.first && (!v.workflow || v.workflow === 'upscale')" class="field">
                重绘强度 {{ v.strength }}
                <input v-model.number="v.strength" type="range" min="0.01" max="1" step=".01" />
              </label>
              <template v-if="v.references.control">
                <label class="field">
                  ControlNet
                  <input
                    v-model="v.controlId"
                    list="controlnets"
                    required
                    :placeholder="v.native ? '控制模型文件路径' : '控制模型 ID'"
                  />
                </label>
                <datalist id="controlnets">
                  <option v-for="n in v.controlnets" :key="n.id" :value="n.id">{{ n.display_name }}</option>
                </datalist>
                <div class="columns">
                  <label class="field">
                    预处理
                    <select v-model="v.controlType">
                      <option value="canny">Canny 边缘</option>
                      <option value="passthrough">原图</option>
                    </select>
                  </label>
                  <label class="field">
                    控制强度
                    <input v-model.number="v.controlStrength" type="number" min="0" max="2" step=".05" />
                  </label>
                </div>
              </template>
            </template>
            <small>支持的素材类型与数量取决于当前模型。</small>
          </div>
        </details>
        <VisualTokens
          v-if="v.pipeline && (v.family === 'sd15' || v.family === 'sdxl')"
          v-model:items="v.embeddings"
          v-model:weights="v.promptWeighting"
          @insert="(word) => (v.prompt = (v.prompt + ' ' + word).trim())"
        />
        <details v-if="!v.online" :open="v.loras.length > 0">
          <summary>LoRA 适配器{{ v.loras.length ? ' · ' + v.loras.length : '' }}</summary>
          <div class="stack">
            <div class="row">
              <input
                v-model="adapter"
                :list="'adapters-' + kind"
                :placeholder="v.native ? '选择或输入 LoRA 文件路径' : '选择或输入 LoRA ID'"
                @keydown.enter.prevent="addLora"
              />
              <button type="button" class="icon secondary" title="添加 LoRA" @click="addLora">
                <Plus :size="15" />
              </button>
            </div>
            <datalist :id="'adapters-' + kind">
              <option v-for="a in v.adapters" :key="a.id" :value="a.id">{{ a.display_name }}</option>
            </datalist>
            <div v-for="(l, i) in v.loras" :key="l.id" class="adapter row">
              <span class="truncate" :title="l.id">{{ l.id }}</span>
              <input v-model.number="l.weight" aria-label="LoRA 权重" type="number" min="0" max="2" step=".01" />
              <button type="button" class="icon" title="移除" @click="v.loras.splice(i, 1)">
                <X :size="14" />
              </button>
            </div>
            <small>{{ video ? '视频适配器在加载时应用，更改后请重新加载。' : '图片适配器在生成时应用。' }}</small>
          </div>
        </details>
        <div class="columns">
          <label class="field">
            宽度
            <input
              v-model.number="v.width"
              type="number"
              :min="video ? 32 : 256"
              :step="v.online ? 1 : video ? v.status.defaults?.resolution_multiple || 1 : 16"
              :max="video ? 2048 : 6272"
              placeholder="自动"
            />
          </label>
          <label class="field">
            高度
            <input
              v-model.number="v.height"
              type="number"
              :min="video ? 32 : 256"
              :step="v.online ? 1 : video ? v.status.defaults?.resolution_multiple || 1 : 16"
              :max="video ? 2048 : 6272"
              placeholder="自动"
            />
          </label>
        </div>
        <div class="button-row sizes">
          <button
            v-for="size in !v.online && v.status.defaults?.resolution_presets?.length
              ? v.status.defaults.resolution_presets
              : sizes"
            :key="size.join('x')"
            type="button"
            :class="{ active: size[0] === v.width && size[1] === v.height }"
            @click="
              () => {
                v.width = size[0]
                v.height = size[1]
              }
            "
          >
            {{ size[0] }} × {{ size[1] }}
          </button>
        </div>
        <div class="columns">
          <label v-if="video && v.online" class="field">
            时长（秒）
            <input v-model.number="v.seconds" type="number" min="1" max="120" placeholder="自动" />
          </label>
          <template v-else-if="video">
            <label class="field">
              总帧数
              <input
                v-model.number="v.frames"
                type="number"
                :min="v.status.defaults?.min_num_frames || 1"
                :max="v.status.defaults?.max_num_frames || 1024"
                :step="v.status.defaults?.frame_step || 1"
                placeholder="自动"
              />
            </label>
            <label class="field">
              帧率
              <input v-model.number="v.fps" type="number" :disabled="v.h3" min="1" max="120" placeholder="自动" />
            </label>
          </template>
          <label v-if="!v.online" class="field">
            采样步数
            <input v-model.number="v.steps" type="number" min="1" max="100" placeholder="自动" />
          </label>
          <label v-if="!v.online" class="field">
            引导强度 CFG
            <input v-model.number="v.guidance" type="number" min="0" max="20" step=".01" placeholder="自动" />
          </label>
          <label v-if="!video && (!v.grid.enabled || v.online)" class="field">
            批次数量
            <input v-model.number="v.batch" type="number" min="1" max="32" required />
          </label>
          <label v-if="!v.online" class="field">
            种子（-1 随机）
            <input v-model.number="v.seed" type="number" min="-1" max="9007199254740991" step="1" />
          </label>
        </div>
        <details v-if="!video && !v.online && user?.owner !== false && !restricted">
          <summary>细节修复{{ v.detailer.enabled ? ' · 开启' : '' }}</summary>
          <div class="stack">
            <div class="row">
              <label class="row">
                <input type="checkbox" v-model="v.detailer.enabled" />
                生成后局部修复
              </label>
              <button type="button" class="secondary" @click="assistant?.manage()">管理选区模型</button>
            </div>
            <template v-if="v.detailer.enabled">
              <label class="field">
                选区模型
                <select v-model="v.detailer.model" required>
                  <option value="" disabled>请先下载选区模型</option>
                  <option v-for="model in v.segmenters" :key="model.id" :value="model.id">{{ model.name }}</option>
                </select>
              </label>
              <label class="field">
                修复目标
                <input v-model="v.detailer.targets" placeholder="face, hand:2" required />
                <small>按逗号分隔，数字限制修复数量。每个目标默认最多 8 处，合计最多 20 处。每处单独重绘。</small>
              </label>
              <label class="field">
                修复提示词
                <textarea v-model="v.detailer.prompt" rows="2" placeholder="留空沿用主提示词" />
              </label>
              <label class="field">
                修复负面提示词
                <textarea v-model="v.detailer.negative_prompt" rows="2" placeholder="留空沿用原值" />
              </label>
              <div class="columns">
                <label class="field">
                  置信度
                  <input type="number" v-model.number="v.detailer.confidence" min=".01" max=".99" step=".01" />
                </label>
                <label class="field">
                  降噪
                  <input type="number" v-model.number="v.detailer.denoise" min=".01" max="1" step=".01" />
                </label>
                <label class="field">
                  裁剪倍数
                  <input type="number" v-model.number="v.detailer.crop_factor" min="1" max="10" step=".1" />
                </label>
                <label class="field">
                  短边基准
                  <select v-model="v.detailer.guide_size_for">
                    <option value="bbox">目标框</option>
                    <option value="crop_region">裁剪后区域</option>
                  </select>
                </label>
                <label class="field">
                  引导尺寸
                  <input type="number" v-model.number="v.detailer.guide_size" min="64" max="2048" />
                </label>
                <label class="field">
                  最大尺寸
                  <input type="number" v-model.number="v.detailer.max_size" min="64" max="2048" />
                </label>
                <label class="field">
                  选区扩张
                  <input type="number" v-model.number="v.detailer.dilation" min="-128" max="128" />
                </label>
                <label class="field">
                  羽化
                  <input type="number" v-model.number="v.detailer.feather" min="0" max="100" />
                </label>
                <label class="field">
                  忽略小于（像素）
                  <input type="number" v-model.number="v.detailer.drop_size" min="1" max="1024" />
                </label>
                <label class="field">
                  修复步数
                  <input type="number" v-model.number="v.detailer.steps" min="1" max="100" placeholder="沿用" />
                </label>
                <label class="field">
                  修复引导强度
                  <input
                    type="number"
                    v-model.number="v.detailer.guidance"
                    min="0"
                    max="50"
                    step=".1"
                    placeholder="沿用"
                  />
                </label>
              </div>
            </template>
          </div>
        </details>
        <VisualGrid
          v-if="!video && !v.online"
          v-model="v.grid.enabled"
          :x="v.grid.x"
          :y="v.grid.y"
          :pipeline="v.pipeline"
          :loras="v.loras"
        />
        <details v-if="!v.online">
          <summary>高级生成参数</summary>
          <div class="stack">
            <label v-if="!v.native || !video || v.pipeline" class="row">
              <input v-model="v.preview" type="checkbox" />
              {{
                v.pipeline
                  ? '显示去噪预览（支持逐步回调的模型）'
                  : v.native
                    ? '预览批量任务中的已完成图片'
                    : '实时预览'
              }}
            </label>
            <div class="stack" v-if="v.pipeline && !v.grid.enabled && (!video || v.family?.startsWith('wan'))">
              <label class="row">
                <input type="checkbox" v-model="v.together" />
                {{ video ? '合并条件与无条件引导计算' : '合并图片批次（2 到 16 张）' }}
              </label>
              <small>{{ video ? 'Wan 引导强度需大于 1。' : '用于纯文字生成。' }}合并可能增加峰值内存。</small>
              <button
                type="button"
                v-if="user?.owner !== false"
                class="secondary"
                :disabled="!v.canGenerate || !v.prompt.trim()"
                @click="v.compare"
              >
                实测两种方式
              </button>
              <small v-if="v.score">
                本次 {{ v.score.samples }} {{ video ? '帧' : '张' }}，基准
                {{ v.score.baseline.toFixed(3) }} 秒，合并 {{ v.score.candidate.toFixed(3) }} 秒，相对速度
                {{ v.score.speedup.toFixed(2) }}×。缩略图平均像素差
                {{ (v.score.mean_absolute_error * 100).toFixed(3) }}%。
                <span v-if="v.score.candidate_peak">
                  峰值 {{ bytes(v.score.baseline_peak || 0) }} → {{ bytes(v.score.candidate_peak) }}。
                </span>
              </small>
            </div>
            <label v-if="v.sonic" class="row">
              <input type="checkbox" v-model="v.scene.sound" />
              保留生成音轨
            </label>
            <label v-if="v.family?.endsWith('-a14b')" class="field">
              低噪声阶段 CFG
              <input
                type="number"
                v-model.number="v.scene.guidance2"
                min="0"
                max="20"
                step=".1"
                placeholder="跟随第一阶段"
              />
            </label>
            <label v-if="video && v.pipeline" class="field">
              视频调度偏移
              <input
                type="number"
                v-model.number="v.scene.flow"
                min=".001"
                max="100"
                step="any"
                placeholder="模型默认"
              />
            </label>
            <label v-if="v.h3" class="field">
              音频调度偏移
              <input
                type="number"
                v-model.number="v.scene.audioFlow"
                min=".001"
                max="100"
                step="any"
                placeholder="模型默认"
              />
            </label>
            <label v-if="v.family === 'qwen-layered'" class="field">
              图层数
              <input type="number" v-model.number="v.scene.layers" min="1" max="12" />
            </label>
            <template v-if="!video">
              <label class="field">
                采样器
                <select v-model="v.sampler">
                  <option value="default">默认</option>
                  <option v-for="n in ['euler', 'euler_a', 'dpmpp_2m', 'dpmpp_2m_sde', 'unipc_2m']" :key="n">
                    {{ n }}
                  </option>
                </select>
              </label>
              <label class="field">
                调度器
                <select v-model="v.schedule">
                  <option value="">自动</option>
                  <option v-for="n in ['uniform', 'karras', 'exponential']" :key="n">{{ n }}</option>
                </select>
              </label>
              <label class="row" v-if="v.workflow !== 'upscale'">
                <input v-model="v.hires" type="checkbox" />
                高分辨率修复
              </label>
              <div v-if="v.hires || v.workflow === 'upscale'" class="columns">
                <label class="field">
                  放大算法
                  <select v-model="v.upscaler">
                    <option value="lanczos">Lanczos</option>
                    <option v-for="item in v.upscalers" :key="item.id" :value="item.id">{{ item.name }}</option>
                  </select>
                </label>
                <label class="field">
                  放大倍数
                  <input v-model.number="v.scale" type="number" step=".05" min="1" max="4" />
                </label>
                <label class="field" v-if="v.workflow !== 'upscale'">
                  修复步数
                  <input v-model.number="v.hiresSteps" type="number" min="1" max="100" placeholder="沿用" />
                </label>
                <label class="field" v-if="v.workflow !== 'upscale'">
                  修复引导强度
                  <input
                    v-model.number="v.hiresGuidance"
                    type="number"
                    min="0"
                    max="20"
                    step=".1"
                    placeholder="沿用"
                  />
                </label>
                <label class="field" v-if="v.workflow !== 'upscale'">
                  降噪
                  <input v-model.number="v.denoise" type="number" step=".01" min="0" max="1" />
                </label>
              </div>
            </template>
            <label class="field" v-if="v.advanced.generate.length">
              附加参数（JSON）
              <textarea v-model="v.extraGenerate" rows="3" spellcheck="false" placeholder="{}"></textarea>
              <small>{{ v.advanced.generate.join('、') }}</small>
            </label>
          </div>
        </details>
        <div class="button-row">
          <button class="primary submit" :disabled="!v.prompt.trim() || !v.canGenerate">
            <Sparkles :size="16" />
            {{ video ? '生成视频' : '生成图片' }}
          </button>
          <button
            v-if="v.native || (!video && !v.providerId)"
            type="button"
            class="secondary"
            :disabled="!v.prompt.trim() || !v.canGenerate"
            @click="v.generate(true)"
          >
            <ListPlus :size="15" />
            加入队列
          </button>
        </div>
      </fieldset>
    </form>

    <div class="viewer">
      <div v-if="v.failed" class="issue">{{ v.failed }}</div>
      <section class="output">
        <template v-if="v.working">
          <img v-if="previewURL" class="render" :src="previewURL" alt="生成进度预览" />
          <LoaderCircle v-else class="spin" :size="28" />
          <h3>{{ v.activity }}</h3>
          <progress :value="v.fraction || undefined" max="1"></progress>
          <p v-if="v.fraction || v.progress.total_steps">
            <span v-if="v.progress.grid_total">
              组合 {{ v.progress.grid_index }} / {{ v.progress.grid_total }} ·
            </span>
            {{ Math.round(v.fraction * 100) }}%
            {{ v.progress.total_steps ? ' · ' + v.progress.step + ' / ' + v.progress.total_steps + ' 步' : '' }}
            {{ v.progress.eta_seconds ? ' · 预计剩余 ' + Math.ceil(v.progress.eta_seconds) + ' 秒' : '' }}
          </p>
          <button
            v-if="v.progress.can_end_sequence"
            :disabled="v.ending || v.progress.end_requested"
            class="secondary"
            @click="v.endSequence()"
          >
            完成本张后停止
          </button>
          <button v-if="cancelAvailable()" class="secondary" :disabled="v.stopping" @click="v.cancel">
            <Square :size="14" />
            停止
          </button>
        </template>
        <template v-else-if="result">
          <video v-if="video" class="render" :src="blobURL(assetPath(kind, result.id))" playsinline controls />
          <img v-else class="render" :src="blobURL(assetPath(kind, result.id))" alt="生成结果" />
          <small v-if="result.detail_count !== undefined">
            {{ result.detail_count ? '已修复 ' + result.detail_count + ' 处' : '未发现目标，保留了原始结果' }}
          </small>
          <div class="button-row result-actions">
            <select v-if="v.results.length > 1" v-model.number="current">
              <option v-for="(r, i) in v.results" :key="r.id" :value="i">
                {{
                  r.workflow === 'xy'
                    ? '对照总览'
                    : r.layer_index
                      ? '图层 ' + r.layer_index
                      : r.cell
                        ? '组合 ' +
                          (r.cell.index + 1) +
                          ' · ' +
                          r.cell.x +
                          (r.cell.y != null ? ' / ' + r.cell.y : '')
                        : '第 ' + (i + 1) + ' 张'
                }}
              </option>
            </select>
            <button @click="useAsset(result)">
              <ImagePlus :size="15" />
              作为输入
            </button>
            <button class="secondary" @click="save(result)">
              <ArrowDownToLine :size="15" />
              保存
            </button>
          </div>
        </template>
        <template v-else>
          <span class="empty-icon"><component :is="video ? Video : Image" :size="25" /></span>
          <h3>
            {{
              v.canGenerate ? (video ? '准备生成视频' : '准备生成图片') : video ? '选择视频模型' : '选择图片模型'
            }}
          </h3>
          <p>
            {{
              v.canGenerate
                ? '填写提示词并开始生成，结果将在这里显示。'
                : v.native
                  ? video
                    ? '选用本机权重或配置支持视频生成的模型提供商。'
                    : '选用本机权重或配置支持图片生成的模型提供商。'
                  : video
                    ? '选择一个推荐模型或填写本地路径，加载后即可生成视频。'
                    : '选择一个推荐模型或填写本地路径，加载后即可生成图片。'
            }}
          </p>
          <button
            v-if="v.native && !v.canGenerate"
            class="secondary"
            @click="navigate('settings', { tab: 'providers' })"
          >
            配置模型提供商
          </button>
          <button v-if="!v.canGenerate" class="secondary" @click="navigate('models')">
            <Box :size="15" />
            浏览模型
          </button>
        </template>
      </section>
      <section v-if="v.queue.length" class="panel queue">
        <div class="between">
          <h3>生成队列</h3>
          <button class="icon" title="刷新队列" @click="v.refreshQueue"><RefreshCw :size="14" /></button>
        </div>
        <div v-for="(job, i) in v.queue" :key="job.video_id || job.id" class="job row">
          <div class="fill col">
            <span class="truncate" :title="job.prompt">{{ job.prompt || job.video_id }}</span>
            <small v-if="job.error && job.status === 'failed'" class="danger">{{ job.error }}</small>
          </div>
          <small class="muted">{{ phaseLabels[job.status] || job.status }}</small>
          <button
            v-if="job.can_end_sequence"
            class="secondary"
            :disabled="job.end_requested"
            @click="v.endSequence(job.id)"
          >
            完成本张后停止
          </button>
          <button
            v-if="(!video || v.native) && i && job.status === 'queued'"
            class="icon"
            title="移至队首"
            @click="v.queueAction(job, 0)"
          >
            <ArrowUp :size="14" />
          </button>
          <button
            v-if="['running', 'queued', 'starting'].includes(job.status)"
            class="icon"
            title="取消任务"
            @click="v.queueAction(job)"
          >
            <X :size="14" />
          </button>
        </div>
      </section>
      <Gallery :kind="kind" :revision="v.revision" @reuse="v.reuse" @use="useAsset" />
    </div>
  </div>
</template>
<style scoped>
.catalog select {
  color: var(--muted);
  font-size: 12px;
}
.loaded {
  display: flex;
  gap: 7px;
  align-items: center;
  color: var(--accent);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.loaded i {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex: none;
}
.plan {
  padding: 12px;
  background: var(--soft);
  border-radius: 9px;
  display: grid;
  gap: 7px;
}
.adapter span,
.job span {
  flex: 1;
}
.adapter input {
  width: 76px;
}
.source {
  font-size: 12px;
  background: var(--soft);
  padding: 5px;
}
.source img {
  width: 30px;
  height: 26px;
  object-fit: cover;
  border-radius: 4px;
}
.controls .sizes {
  gap: 4px;
}
.controls .sizes button {
  font-size: 11px;
  padding: 4px 6px;
  color: var(--muted);
  background: var(--soft);
}
.controls .sizes button.active {
  color: var(--accent);
  background: var(--tint);
}
.queue {
  max-height: 260px;
  overflow: auto;
}
.job {
  margin-top: 8px;
  font-size: 13px;
  border-top: 1px solid var(--border);
  padding-top: 8px;
}
.render {
  width: 100%;
  max-height: 55vh;
  object-fit: contain;
  border-radius: 10px;
}
.result-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 13px;
}
.result-actions select {
  width: 105px;
}
</style>
