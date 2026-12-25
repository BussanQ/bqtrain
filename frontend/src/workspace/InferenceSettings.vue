<script setup lang="ts">
import { computed, ref } from 'vue'
import { Pencil, Plus, Settings2, Trash2 } from 'lucide-vue-next'
import { api, route, engine, studioConnected, confirmAction, navigate, notify, startStudio } from '../api'

import { settingsBase, useSettings } from './settings'
import SettingsHead from './SettingsHead.vue'
import NativeRuntime from './NativeRuntime.vue'
import Sheet from './Sheet.vue'
const nativeOnly = computed(
  () => !studioConnected()
)
const {
  state: s,
  errors,
  busy,
  perform,
  loading,
  reload,
  commit,
} = useSettings(() =>
  nativeOnly.value
    ? ['multi-model', 'model-memory', 'vram-budget', 'first-token-timeout']
    : [
        'openai-auto-switch',
        'multi-model',
        'model-memory',
        'vram-budget',
        'tool-result-limit',
        'upload-limit',
        'first-token-timeout',
        'ml-warmup',
        'helper-precache',
        'model-aliases',
        'developer-mode',
      ]
)
const autoswitch = computed(() => s['openai-auto-switch'])
const features = {
  hardware: '硬件检测',
  text: '文本模型',
  datasets: '数据处理',
  media: '多媒体',
  quantization: '量化',
}
const limits = [
  {
    key: 'first-token-timeout',
    field: 'minutes',
    min: 1,
    max: 'max_minutes',
    label: '首个令牌超时',
    unit: '分钟',
  },
  {
    key: 'upload-limit',
    field: 'max_upload_size_mb',
    min: 'min_upload_size_mb',
    max: 'max_allowed_upload_size_mb',
    label: '上传大小限制',
    unit: 'MB',
  },
  {
    key: 'tool-result-limit',
    field: 'max_chars',
    min: 'min_chars',
    max: 'max_allowed_chars',
    label: '单次工具输出',
    unit: '字符',
  },
]
const autoFields = {
  enabled: '按请求切换本地模型',
  auto_download_model: '允许自动下载尚未缓存的模型',
  auto_unload_keep_kv: '自动卸载时保留 KV 缓存',
  auto_unload_api_only: '仅自动卸载通过 API 载入的模型',
  media_auto_switch_model: '允许按请求切换媒体模型',
}
const aliases = computed(() => s['model-aliases'])
const aliasID = ref(-1),
  name = ref(''),
  model = ref(''),
  extra = ref(''),
  editing = ref(false),
  catalog = ref<string[]>([])
async function loadCatalog() {
  catalog.value = (await api('/api/inference/models')).data
    .filter((m: any) => m.loaded !== undefined)
    .map((m: any) => m.id)
}
function alias(i: number) {
  const a = aliases.value.aliases[i]
  name.value = a?.name || ''
  model.value = a?.model || ''
  extra.value = a?.load_settings ? JSON.stringify(a.load_settings, null, 2) : ''
  aliasID.value = i
  editing.value = true
  if (!catalog.value.length) void loadCatalog().catch(() => {})
}
function updateAliases(remove?: number) {
  perform(async () => {
    const data = [...aliases.value.aliases]
    if (remove !== undefined) {
      if (!(await confirmAction('移除模型别名 ' + data[remove].name + '？原模型将保留。'))) return
      data.splice(remove, 1)
    } else {
      const entry = {
        name: name.value,
        model: model.value,
        load_settings: extra.value.trim() ? JSON.parse(extra.value) : null,
      }
      if (aliasID.value < 0) data.push(entry)
      else data[aliasID.value] = entry
    }
    s['model-aliases'] = await api(
      settingsBase + 'model-aliases',
      { aliases: data, revision: aliases.value.revision },
      'PUT'
    )
    editing.value = false
    notify('模型别名已更新')
  })
}
async function saveAuto() {
  const v = autoswitch.value
  if (v.auto_download_model && !(await confirmAction('允许 API 请求触发模型下载？可能使用较多带宽和磁盘空间。')))
    return
  const props = [...Object.keys(autoFields), 'auto_unload_idle_seconds', 'media_auto_unload_idle_seconds']
  await commit('openai-auto-switch', Object.fromEntries(props.map((k) => [k, v[k]])))
}
</script>
<template>
  <div class="stack">
    <SettingsHead title="推理与资源" :errors="errors" :loading="loading" @refresh="reload" />
    <NativeRuntime v-if="route.page === 'settings' && engine && !engine.config.remote && !engine.ownerLocked && (!studioConnected() || engine.managedLogin)" :key="engine.base" />
    <div v-if="nativeOnly" class="panel between">
      <p class="hint">Studio API 切换、模型别名、工具限制和预热由 Studio 管理。</p>
      <button
        class="secondary"
        :disabled="loading"
        @click="
          startStudio().then((ok) => {
            if (ok) void reload()
          })
        "
      >
        启动 Studio 并显示全部设置
      </button>
    </div>
    <form v-if="autoswitch" class="panel stack" @submit.prevent="saveAuto">
      <div class="between">
        <h2>API 模型切换</h2>
        <button type="button" class="flat-btn" @click="navigate('settings', { tab: 'keys' })">管理密钥</button>
      </div>
      <label class="check" v-for="(v, k) in autoFields">
        <input type="checkbox" v-model="autoswitch[k]" />
        {{ v }}
      </label>
      <div class="grid2">
        <label>
          空闲卸载时间（秒）
          <input type="number" min="0" required v-model.number="autoswitch.auto_unload_idle_seconds" />
        </label>
        <label>
          媒体空闲卸载时间（秒）
          <input type="number" min="0" required v-model.number="autoswitch.media_auto_unload_idle_seconds" />
        </label>
      </div>
      <div class="between">
        <p class="hint">填 0 关闭对应的自动卸载。</p>
        <button class="primary" :disabled="busy">保存切换策略</button>
      </div>
    </form>
    <section v-if="aliases" class="panel stack">
      <div class="between">
        <h2>模型别名</h2>
        <button class="secondary" @click="alias(-1)">
          <Plus :size="14" />
          添加别名
        </button>
      </div>
      <p class="hint">在 API 请求中使用固定名称，映射到真实模型与指定的加载参数。</p>
      <div class="list" v-if="aliases.aliases.length">
        <div class="between" v-for="(a, i) of aliases.aliases" :key="a.name">
          <div class="fill">
            <b>{{ a.name }}</b>
            <p class="hint mono">{{ a.model }}</p>
          </div>
          <button class="icon" title="编辑别名" @click="alias(Number(i))"><Pencil :size="15" /></button>
          <button class="icon danger" :disabled="busy" title="删除别名" @click="updateAliases(Number(i))">
            <Trash2 :size="15" />
          </button>
        </div>
      </div>
    </section>
    <section class="panel stack">
      <h2>模型驻留与显存</h2>
      <div v-if="s['multi-model']" class="between">
        <h3>同时加载多个模型</h3>
        <select
          :value="s['multi-model'].mode"
          :disabled="busy"
          @change="commit('multi-model', { mode: ($event.target as HTMLSelectElement).value })"
        >
          <option value="off">关闭</option>
          <option value="fit">内存足够时</option>
          <option value="always">总是允许</option>
        </select>
      </div>
      <form
        v-if="s['model-memory']"
        class="stack"
        @submit.prevent="
          commit('model-memory', {
            keep_resident: s['model-memory'].keep_resident,
            no_ram_reserve: s['model-memory'].no_ram_reserve,
          })
        "
      >
        <label class="check">
          <input
            type="checkbox"
            v-model="s['model-memory'].keep_resident"
            :disabled="!s['model-memory'].mlock_applicable"
          />
          尽量让模型留在物理内存中
        </label>
        <label class="check">
          <input type="checkbox" v-model="s['model-memory'].no_ram_reserve" />
          取消系统内存预留
        </label>
        <p class="callout" v-if="s['model-memory'].no_ram_reserve">
          使用全部内存可能导致系统响应变慢或模型加载失败。
        </p>
        <div class="between">
          <span class="hint">更改在下次加载模型时生效</span>
          <button class="secondary" :disabled="busy">保存内存设置</button>
        </div>
      </form>
      <form
        class="stack"
        v-if="s['vram-budget']"
        @submit.prevent="commit('vram-budget', { fraction: s['vram-budget'].fraction })"
      >
        <div class="between">
          <h3>显存预算</h3>
          <b>{{ Math.round(100 * s['vram-budget'].fraction) }}%</b>
        </div>
        <input
          aria-label="显存预算"
          type="range"
          v-model.number="s['vram-budget'].fraction"
          :min="s['vram-budget'].min_fraction"
          :max="s['vram-budget'].max_fraction"
          step="0.01"
        />
        <div class="end">
          <button type="button" @click="commit('vram-budget', { fraction: null })">恢复默认</button>
          <button class="secondary" :disabled="busy">应用显存预算</button>
        </div>
      </form>
      <button class="secondary" @click="navigate('models')">
        <Settings2 :size="15" />
        在模型库配置单个模型
      </button>
    </section>
    <section class="panel stack">
      <h2>请求限制</h2>
      <template v-for="o in limits" :key="o.key">
        <form v-if="s[o.key]" class="tools" @submit.prevent="commit(o.key, { [o.field]: s[o.key][o.field] })">
          <h3 class="fill">{{ o.label }}</h3>
          <input
            type="number"
            v-model.number="s[o.key][o.field]"
            :min="typeof o.min === 'number' ? o.min : s[o.key][o.min]"
            :max="s[o.key][o.max]"
            style="max-width: 120px; min-width: 84px"
            :aria-label="o.label"
            :disabled="s[o.key].locked_by_environment"
            required
          />
          <span class="hint">{{ o.unit }}</span>
          <button class="secondary" :disabled="busy || s[o.key].locked_by_environment">保存</button>
        </form>
      </template>
    </section>
    <section class="panel stack" v-if="s['ml-warmup']">
      <h2>启动预热</h2>
      <p class="hint">
        提前加载选中的依赖，可以缩短首次使用的等待时间。{{
          s['ml-warmup'].disabled_by_env ? '运行环境已禁用预热。' : ''
        }}
      </p>
      <div class="tools">
        <label class="check" v-for="(v, k) in features">
          <input
            type="checkbox"
            v-model="s['ml-warmup'].features"
            :value="k"
            :disabled="s['ml-warmup'].disabled_by_env"
          />
          {{ v }}
        </label>
      </div>
      <div class="end">
        <button
          class="secondary"
          :disabled="busy || s['ml-warmup'].disabled_by_env"
          @click="commit('ml-warmup', { features: s['ml-warmup'].features })"
        >
          保存预热选项
        </button>
      </div>
      <label v-if="s['helper-precache']" class="check">
        <input
          type="checkbox"
          :disabled="busy || s['helper-precache'].disabled_by_env"
          :checked="s['helper-precache'].enabled"
          @click.prevent="commit('helper-precache', { enabled: !s['helper-precache'].enabled })"
        />
        提前缓存辅助模型文件
      </label>
      <details v-if="s['developer-mode']">
        <summary>开发者选项</summary>
        <div class="stack">
          <label class="check">
            <input
              type="checkbox"
              :disabled="busy || !s['developer-mode'].video_cpu_applicable"
              :checked="s['developer-mode'].video_cpu_setting"
              @click.prevent="commit('developer-mode', { video_cpu: !s['developer-mode'].video_cpu_setting })"
            />
            允许 CPU 视频推理
          </label>
          <label class="check">
            <input
              type="checkbox"
              :disabled="busy || !s['developer-mode'].claude_agent_applicable"
              :checked="s['developer-mode'].claude_agent_setting"
              @click.prevent="
                commit('developer-mode', { claude_agent: !s['developer-mode'].claude_agent_setting })
              "
            />
            启用 Claude Agent 连接
          </label>
        </div>
      </details>
    </section>
    <Sheet v-if="editing" title="模型别名" :busy="busy" @close="editing = false">
      <form class="stack" @submit.prevent="updateAliases()">
        <label>
          别名
          <input required v-model.trim="name" autofocus />
        </label>
        <label>
          模型 ID
          <input required v-model.trim="model" list="alias-models" />
          <datalist id="alias-models"><option v-for="id in catalog" :value="id" /></datalist>
        </label>
        <label>
          加载参数 JSON（可选）
          <textarea class="mono" rows="5" v-model="extra" placeholder="{}"></textarea>
        </label>
        <div class="end"><button class="primary" :disabled="busy">保存别名</button></div>
      </form>
    </Sheet>
  </div>
</template>
