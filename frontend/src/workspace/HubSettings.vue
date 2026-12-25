<script setup lang="ts">
import { onDeactivated, ref } from 'vue'
import { ExternalLink, FolderOpen } from 'lucide-vue-next'
import { api, confirmAction, engine, external, navigate, notify, pick } from '../api'
import { bytes } from './common'
import { settingsBase, useSettings } from './settings'
import SettingsHead from './SettingsHead.vue'
const locations = [
  {
    key: 'hugging-face-cache',
    field: 'cache_home',
    title: 'Hugging Face 缓存',
    desc: '缓存路径变更后需重新加载模型。原有文件会保留。',
  },
  { key: 'projects-home', field: 'projects_home', title: '项目默认目录', desc: '用于创建新的项目工作区。' },
  ...(engine.value?.config.remote || (engine.value?.pid && !engine.value?.managedLogin)
    ? [{ key: 'llama-cpp-path', field: 'path', title: 'llama.cpp 目录', desc: '选择包含 llama-server 的目录。' }]
    : []),
]
const {
  state: s,
  errors,
  loading,
  reload,
  busy,
  perform,
  commit,
  fetchSetting,
} = useSettings([
  'hub',
  'hugging-face-token',
  'download-speed-limit',
  'download-transport',
  ...locations.map((x) => x.key),
])
const token = ref('')
onDeactivated(() => (token.value = ''))
async function delKey() {
  if (await confirmAction('删除 Studio 中保存的 Hugging Face 令牌？'))
    await commit('hugging-face-token', undefined, 'DELETE')
}
function saveHub() {
  perform(async () => {
    const h = s.hub
    const { hf_endpoint, datasets_server_follows_endpoint, source } = h
    await api(settingsBase + 'hub', { hf_endpoint: hf_endpoint.trim(), fallback_endpoint: h.fallback_endpoint?.trim(), datasets_server_follows_endpoint }, 'PUT')
    if (source !== h.active_source) await api(settingsBase + 'hub/source', { source }, 'PUT')
    await fetchSetting('hub')
    notify('模型源已保存')
  })
}
function updatePath(p: (typeof locations)[number], reset = false) {
  perform(async () => {
    if (!(await confirmAction('更改' + p.title + '？新路径在服务端生效，已有文件不会自动搬移。'))) return
    const data = await api(
      settingsBase + p.key,
      { [p.field]: reset ? null : s[p.key][p.field]?.trim() || null },
      'PUT'
    )
    s[p.key] = data
    notify('路径已更新')
  })
}
</script>
<template>
  <div class="stack">
    <SettingsHead title="模型源与路径" :loading="loading" :errors="errors" @refresh="reload" />
    <form v-if="s.hub" class="panel stack" @submit.prevent="saveHub">
      <h2>模型和数据集来源</h2>
      <div class="tools">
        <label class="check">
          <input type="radio" v-model="s.hub.source" value="huggingface" />
          Hugging Face
        </label>
        <label class="check">
          <input type="radio" v-model="s.hub.source" value="modelscope" />
          ModelScope 魔搭
        </label>
      </div>
      <template v-if="s.hub.source === 'huggingface'">
        <label>
          自定义端点
          <input type="url" v-model="s.hub.hf_endpoint" placeholder="https://huggingface.co" />
        </label>
        <label class="check">
          <input type="checkbox" v-model="s.hub.datasets_server_follows_endpoint" />
          数据集预览服务器跟随端点
        </label>
        <template v-if="s.hub.fallback_endpoint !== undefined">
          <label>备用下载镜像（可选）<input type="url" v-model="s.hub.fallback_endpoint" placeholder="https://huggingface.co" /></label>
          <p class="hint">文件传输连续失败时，用备用镜像下载相同提交的文件并核对摘要。备用镜像不接收令牌。切换主端点后，如需凭据请重新保存令牌。</p>
        </template>
        <p v-if="s.hub.hf_endpoint" class="callout">请确认自定义端点可信，模型请求可能附带凭据。</p>
      </template>
      <div class="between">
        <p class="hint">当前使用 {{ s.hub.active_source === 'huggingface' ? 'Hugging Face' : 'ModelScope' }}</p>
        <button class="primary" :disabled="busy">保存来源</button>
      </div>
    </form>
    <form
      class="panel stack"
      v-if="s['hugging-face-token']"
      @submit.prevent="commit('hugging-face-token', { token: token.trim() }, 'PUT', () => (token = ''))"
    >
      <div class="between">
        <h2>Hugging Face 访问令牌</h2>
        <span class="badge" :class="{ tinted: s['hugging-face-token'].has_token }">
          {{ s['hugging-face-token'].has_token ? '已设置' : '未设置' }}
        </span>
      </div>
      <input type="password" v-model.trim="token" placeholder="hf_…" autocomplete="new-password" required />
      <div class="tools">
        <button type="button" @click="external('https://huggingface.co/settings/tokens')">
          获取令牌
          <ExternalLink :size="13" />
        </button>
        <div class="fill" />
        <button
          v-if="s['hugging-face-token'].has_token"
          type="button"
          class="danger"
          @click="delKey"
          :disabled="busy"
        >
          移除
        </button>
        <button class="primary" :disabled="!token || busy">保存令牌</button>
      </div>
    </form>
    <div class="panel stack" v-if="s['download-transport'] || s['download-speed-limit']">
      <h2>下载偏好</h2>
      <div v-if="s['download-transport']" class="stack">
        <div class="between">
          <h3>传输方式</h3>
          <select
            :disabled="busy"
            v-model="s['download-transport'].mode"
            @change="commit('download-transport', { mode: s['download-transport'].mode })"
          >
            <option value="auto">自动选择</option>
            <option value="http">HTTP</option>
            <option value="xet" :disabled="!s['download-transport'].xet_available">Xet</option>
          </select>
        </div>
        <p class="hint">
          自动模式使用 {{ s['download-transport'].auto_resolves_to?.toUpperCase() }}。{{
            s['download-transport'].xet_unavailable_reason
          }}
        </p>
      </div>
      <form
        v-if="s['download-speed-limit']"
        class="tools"
        @submit.prevent="commit('download-speed-limit', { mbps: s['download-speed-limit'].mbps || null })"
      >
        <span>限速</span>
        <input
          v-model.number="s['download-speed-limit'].mbps"
          type="number"
          min="0"
          step="any"
          placeholder="不限"
        />
        <span class="hint">Mbps</span>
        <div class="fill" />
        <button class="secondary" :disabled="busy">保存限速</button>
      </form>
    </div>
    <section class="panel stack">
      <h2>存储路径</h2>
      <template v-for="p in locations" :key="p.key">
        <div class="stack" v-if="s[p.key]">
          <div>
            <h3>{{ p.title }}</h3>
            <p class="hint">{{ p.desc }}</p>
          </div>
          <div class="row">
            <input
              class="mono"
              :aria-label="p.title"
              :title="s[p.key][p.field]"
              v-model="s[p.key][p.field]"
              :readonly="!s[p.key].editable"
              placeholder="使用默认路径"
            />
            <button
              class="icon"
              title="选择目录"
              v-if="s[p.key].editable && !engine?.config.remote"
              @click="
                pick('directory', p.title).then((dir) => {
                  if (dir) s[p.key][p.field] = dir
                })
              "
            >
              <FolderOpen :size="16" />
            </button>
          </div>
          <div v-if="s[p.key].editable" class="end">
            <button
              :disabled="busy || !(s[p.key].is_custom || s[p.key].source === 'studio')"
              @click="updatePath(p, true)"
            >
              恢复默认
            </button>
            <button class="secondary" @click="updatePath(p)" :disabled="busy">保存路径</button>
          </div>
          <p v-else class="hint">
            当前路径由运行环境指定。
            <button class="flat-btn" v-if="!engine?.config.remote" @click="navigate('runtime')">
              前往运行环境修改
            </button>
          </p>
          <p class="hint" v-if="s[p.key].free_bytes != null">剩余 {{ bytes(s[p.key].free_bytes) }}</p>
        </div>
      </template>
    </section>
  </div>
</template>
