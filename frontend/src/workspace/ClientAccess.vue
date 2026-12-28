<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { remote } from '../web'
import { api, confirmAction, notify } from '../api'
import { useAction, useLoad, lines, bytes } from './common'

type Resident = { api_id: string; display_name: string; engine: string; pid: number }
type Tuning = { context?: number; cache?: string; speculative?: string }
type SwitchEntry = {
  path: string
  engine: string
  context: number
  variant?: string
  overrides?: { max_seq_length?: number; speculative_type?: string; cache_type_kv?: string; mlx_kv_quant?: string }
}
type Candidate = SwitchEntry & { id: string; stamp: string; label: string; repo: string; saved: Tuning }
const endpoint = '/api/settings/client-access'
const originText = ref(''),
  keyless = ref(false),
  managedURLs = ref(false),
  autoSwitch = ref(false)
const loaded = ref<Resident[]>([]),
  registry = ref<Record<string, SwitchEntry>>({})
const serveMedia = ref(false),
  mediaSwitch = ref(false),
  mediaTTL = ref(0),
  releaseChat = ref(false)
const mediaSelections = ref<Array<{ id: string; kind: string; users: number }>>([])
const savedMedia = ref({ serve: false, auto: false, release: false })
const ttlError = computed(
  () =>
    serveMedia.value &&
    mediaSwitch.value &&
    mediaTTL.value !== 0 &&
    (!Number.isInteger(mediaTTL.value) || mediaTTL.value < 60 || mediaTTL.value > 604800)
)
const keepKV = ref(false),
  savedKV = ref(false),
  kvSize = ref(0)
const allLocal = ref(false),
  download = ref(false),
  apiOnly = ref(false),
  aliases = ref<Record<string, string>>({})
const candidates = ref<Candidate[]>([]),
  selection = ref(''),
  alias = ref(''),
  tuning = ref<Tuning>({})
const candidate = computed(
  () =>
    candidates.value.find(
      (m) =>
        m.id === selection.value ||
        m.path === selection.value ||
        (m.repo && m.variant && m.repo + ':' + m.variant === selection.value)
    ) ||
    (candidates.value.filter((m) => m.repo && m.repo === selection.value).length === 1
      ? candidates.value.find((m) => m.repo === selection.value)
      : undefined)
)
const llama = computed(() => candidate.value?.engine === 'llama.cpp')
const cacheTypes = computed(() =>
  llama.value
    ? ['f32', 'f16', 'bf16', 'q8_0', 'q4_0', 'q4_1', 'q5_0', 'q5_1', 'iq4_nl']
    : candidate.value?.engine.startsWith('mlx-')
      ? ['off', '2', '3', '4', '5', '6', '8', 'tq2', 'tq3', 'tq3.5', 'tq4']
      : []
)
watch(candidate, (c) => {
  const current = c && registry.value[c.id]
  alias.value = c ? aliases.value[c.id] || '' : ''
  tuning.value = {
    context: current?.overrides?.max_seq_length ?? (current && !current.overrides ? current.context : 0),
    cache: current?.overrides?.cache_type_kv || current?.overrides?.mlx_kv_quant || '',
    speculative: current?.overrides?.speculative_type || '',
  }
})
function useSaved() {
  const v = candidate.value?.saved
  tuning.value = {
    context: v?.context || 0,
    cache: cacheTypes.value.includes(v?.cache || '') ? v!.cache : '',
    speculative: v?.speculative && v.speculative !== 'auto' ? v.speculative : '',
  }
}
const { busy, perform } = useAction()
const { reload, error } = useLoad(async () => {
  const [policy, status] = await Promise.all([
    api(endpoint + '?candidates=true'),
    api('/api/settings/native-runtime?residents_only=true'),
  ])
  originText.value = policy.origins.join('\n')
  keyless.value = !!policy.keyless
  managedURLs.value = !!policy.managed_urls
  autoSwitch.value = !!policy.auto_switch
  allLocal.value = !!policy.all_local
  download.value = !!policy.download_gguf
  apiOnly.value = !!policy.idle_api_only
  keepKV.value = savedKV.value = !!policy.keep_kv
  serveMedia.value = !!policy.serve_media
  mediaSwitch.value = !!policy.media_switch
  releaseChat.value = !!policy.release_chat_for_media
  savedMedia.value = { serve: serveMedia.value, auto: mediaSwitch.value, release: releaseChat.value }
  mediaTTL.value = policy.media_idle_seconds || 0
  mediaSelections.value = policy.media_selections || []
  kvSize.value = policy.kv_bytes || 0
  aliases.value = policy.aliases || {}
  candidates.value = policy.candidates || []
  registry.value = policy.models
  loaded.value = status.models.filter((m: { stopping: boolean }) => !m.stopping)
})
function clearCache() {
  perform(async () => {
    if (
      !(await confirmAction(
        '将删除本机保存的所有聊天 KV 缓存，现有模型重新加载后才能再次保存。对话记录保留。',
        '清除 KV 缓存？'
      ))
    )
      return
    await api(endpoint, { action: 'clear_slots', confirmed: true }, 'POST')
    kvSize.value = 0
    notify('已清除 KV 缓存')
  })
}
function save() {
  perform(async () => {
    if (
      keyless.value &&
      !(await confirmAction('允许其他本机进程无需密钥进行推理。浏览器来源和 MCP 仍需密钥。', '允许本机免密推理？'))
    )
      return
    if (
      managedURLs.value &&
      !(await confirmAction(
        '允许工作区成员连接服务端能访问的自定义网址，包括本机和局域网。请仅对可信成员启用。',
        '允许自定义服务地址？'
      ))
    )
      return
    if (
      autoSwitch.value &&
      allLocal.value &&
      !(await confirmAction(
        '符合密钥授权范围的已下载模型都会出现在 API 列表中，包括以后下载的模型。',
        '允许切换全部本地模型？'
      ))
    )
      return
    if (
      autoSwitch.value &&
      download.value &&
      !(await confirmAction(
        '持有有效密钥的客户端可以下载其权限范围内的 GGUF 权重，占用本机磁盘和网络带宽。仅向可信客户端授权。',
        '允许 API 自动下载？'
      ))
    )
      return
    if (
      keepKV.value &&
      !savedKV.value &&
      !(await confirmAction(
        '缓存中可能包含完整的对话内容，将以本地二进制文件保存，最多占用 10 GiB。关闭此功能时会删除缓存。',
        '允许保存聊天上下文？'
      ))
    )
      return
    const changedMedia =
      (serveMedia.value && (!savedMedia.value.serve || (mediaSwitch.value && !savedMedia.value.auto))) ||
      (releaseChat.value && !savedMedia.value.release)
    if (
      changedMedia &&
      !(await confirmAction(
        '授权的客户端可以使用已开放的本机图像和视频模型。开启释放选项后，本机生成媒体时可卸载空闲聊天模型。',
        '确认媒体推理策略？'
      ))
    )
      return
    await api(
      endpoint,
      {
        serve_media: serveMedia.value,
        media_switch: mediaSwitch.value,
        media_idle_seconds: serveMedia.value && mediaSwitch.value ? mediaTTL.value : 0,
        release_chat_for_media: releaseChat.value,
        confirm_media: changedMedia,
        keep_kv: keepKV.value,
        confirm_kv: keepKV.value,
        origins: lines(originText.value),
        keyless: keyless.value,
        confirm_keyless: keyless.value,
        auto_switch: autoSwitch.value,
        managed_urls: managedURLs.value,
        all_local: allLocal.value,
        idle_api_only: apiOnly.value,
        download_gguf: download.value,
        confirm_download: download.value,
      },
      'PUT'
    )
    notify('访问策略已保存')
    await reload()
  })
}
function registerLocal() {
  const model = candidate.value
  if (!model) return
  perform(async () => {
    const data = await api(endpoint, {
      action: 'register',
      id: model.id,
      engine: model.engine,
      stamp: model.stamp,
      alias: alias.value.trim(),
      ...tuning.value,
      context: Number(tuning.value.context || 0),
    })
    registry.value = data.models
    aliases.value = data.aliases || {}
    selection.value = ''
    notify('已保存按需加载配置')
  })
}
function register(id: string, pid?: number) {
  perform(async () => {
    const data = await api(endpoint, { id, pid, remove: pid === undefined })
    registry.value = data.models
    notify(pid === undefined ? '已取消按需加载' : '已记住当前本机权重')
  })
}
</script>
<template>
  <section class="panel stack">
    <div class="between">
      <h2>客户端访问策略</h2>
      <button :disabled="busy" @click="reload()">刷新</button>
    </div>
    <p v-if="error" class="failure">{{ error }}</p>
    <label class="check">
      <input type="checkbox" v-model="keyless" />
      允许非浏览器本机客户端免密推理
    </label>
    <label class="check">
      <input type="checkbox" v-model="managedURLs" />
      允许受管账户使用自定义服务地址
    </label>
    <label>
      允许跨域访问的浏览器来源
      <textarea rows="3" v-model.trim="originText" placeholder="每行一个 HTTPS 来源或回环 HTTP 来源" />
    </label>
    <p class="hint">跨域客户端仍需提供 Bearer 密钥。留空会拒绝所有跨域来源。</p>
    <label class="check">
      <input type="checkbox" v-model="autoSwitch" />
      允许 API 按需加载下列模型
    </label>
    <template v-if="autoSwitch">
      <label class="check">
        <input type="checkbox" v-model="allLocal" />
        同时允许切换全部已下载的聊天模型
      </label>
      <label class="check">
        <input type="checkbox" v-model="download" :disabled="remote" />
        允许密钥持有人下载缺失的 GGUF 模型
      </label>
      <p class="hint" v-if="download">
        请求使用
        <code>org/model-GGUF:Q4_K_M</code>
        。密钥需有对应仓库权限，免密请求不能发起下载。下载可能占用大量带宽和磁盘空间。
      </p>
    </template>
    <label class="check">
      <input type="checkbox" v-model="apiOnly" />
      空闲超时仅卸载由 API 加载的模型
    </label>
    <label class="check">
      <input type="checkbox" v-model="keepKV" :disabled="remote" />
      卸载后保留聊天上下文
    </label>
    <p class="hint" v-if="keepKV">
      下次加载 llama.cpp 模型时生效。空闲或切换前最多保存 10 GiB 的 KV
      缓存。仅限本机已保存的普通对话。处理过临时对话、成员或客户端请求的进程，以及加载了 LoRA 的进程会跳过保存。
    </p>
    <div class="between" v-if="savedKV">
      <span>已缓存 {{ bytes(kvSize) }}</span>
      <button :disabled="busy || remote" @click="clearCache">清除 KV 缓存</button>
    </div>
    <h3>图像和视频模型</h3>
    <label class="check">
      <input type="checkbox" v-model="serveMedia" :disabled="remote" />
      通过 API 提供已选择的本机图像和视频模型
    </label>
    <template v-if="serveMedia">
      <p class="hint">
        请求需提供密钥，只能使用授权范围内的模型。图像通过
        <code>/v1/images/generations</code>
        和
        <code>/v1/images/edits</code>
        返回，视频任务通过
        <code>/v1/videos</code>
        管理，结果保留一小时。
      </p>
      <label class="check">
        <input type="checkbox" v-model="mediaSwitch" :disabled="remote" />
        根据 API 请求切换已下载的图像和视频模型
      </label>
      <template v-if="mediaSwitch">
        <label class="between">
          图像和视频空闲卸载秒数
          <input type="number" v-model.number="mediaTTL" min="0" max="604800" step="1" />
        </label>
        <p class="failure" v-if="ttlError">请输入 0，或 60 到 604800 之间的整数。</p>
        <p class="hint">0 表示保留已选模型。按次启动的引擎在任务结束时就会释放显存。</p>
        <div v-for="item in mediaSelections" :key="item.kind" class="between">
          <code>{{ item.id }}</code>
          <span>{{ item.users ? '生成中' : '空闲' }}</span>
        </div>
      </template>
    </template>
    <label class="check">
      <input type="checkbox" v-model="releaseChat" :disabled="remote" />
      本机生成图像或视频前，释放空闲的聊天模型
    </label>
    <div class="row"><button :disabled="busy || ttlError" class="primary" @click="save">保存访问策略</button></div>
    <h3>按需加载列表</h3>
    <p class="hint">
      可直接登记已下载的模型，也可使用下方正在运行的模型。已有对话运行时不会强制卸载，参数更改会在下次加载时生效。
    </p>
    <form class="stack model-registration" @submit.prevent="registerLocal">
      <div class="grid2">
        <label>
          选择或输入模型 ID
          <input
            type="text"
            list="api-candidates"
            v-model.trim="selection"
            placeholder="本机模型 ID、路径或仓库与量化版本"
          />
        </label>
        <datalist id="api-candidates">
          <option v-for="m in candidates" :key="m.id" :value="m.id">
            {{ m.label }} · {{ m.engine }} {{ m.variant }}
          </option>
        </datalist>
        <label>
          API 别名
          <input type="text" v-model.trim="alias" placeholder="可选的简短名称" maxlength="96" />
        </label>
      </div>
      <p class="hint" v-if="!candidates.length">尚无可登记的本地聊天模型。</p>
      <p v-else-if="selection && !candidate" class="hint">
        请选择列表中的模型。多个量化版本共用仓库时，请同时指定版本。
      </p>
      <template v-if="candidate">
        <code>{{ candidate.path }}</code>
        <div class="between">
          <span>{{ candidate.engine }} · {{ candidate.variant }}</span>
          <button type="button" class="secondary" @click="useSaved">从已保存的加载设置填入</button>
        </div>
        <label class="between">
          上下文长度
          <input type="number" min="0" max="16777216" step="1" v-model.number="tuning.context" />
        </label>
        <label v-if="cacheTypes.length" class="between">
          KV 缓存类型
          <select v-model="tuning.cache">
            <option value="">自动</option>
            <option v-for="k in cacheTypes" :key="k">{{ k }}</option>
          </select>
        </label>
        <label v-if="llama" class="between">
          推测解码
          <select v-model="tuning.speculative">
            <option value="">自动</option>
            <option v-for="k in ['off', 'ngram', 'mtp', 'mtp+ngram', 'dflash', 'dspark', 'eagle3']" :key="k">
              {{ k }}
            </option>
          </select>
        </label>
        <p class="hint">
          上下文填 0，各选项选择自动时，优先采用该模型的加载设置。使用草稿权重的模式须先在模型库配置。
        </p>
        <div class="end">
          <button type="button" @click="selection = ''">取消</button>
          <button class="primary" :disabled="busy">保存按需配置</button>
        </div>
      </template>
    </form>
    <div class="between" v-for="m in loaded.filter((m) => !registry[m.api_id])" :key="m.api_id">
      <div>
        <b>{{ m.display_name }}</b>
        <p class="hint">{{ m.engine }}</p>
      </div>
      <button class="secondary" :disabled="busy" @click="register(m.api_id, m.pid)">登记模型</button>
    </div>
    <div class="between" v-for="(model, id) in registry" :key="id">
      <div class="fill" style="overflow-wrap: anywhere">
        <b v-if="aliases[id]">{{ aliases[id] }} ·</b>
        <code>{{ id }}</code>
        <p class="hint">{{ model.path }} · {{ model.engine }} · {{ model.context }} 词元</p>
      </div>
      <button v-if="candidates.some((m) => m.id === id)" :disabled="busy" @click="selection = String(id)">
        编辑配置
      </button>
      <button :disabled="busy" @click="register(String(id))">移除</button>
    </div>
  </section>
</template>
