<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { Cable, ExternalLink, Loader2 } from 'lucide-vue-next'
import { studioConnected, api, confirmAction, engine, external, notify, pick, copy } from '../api'
import { esc, lines, useAction } from './common'
import Sheet from './Sheet.vue'
const props = defineProps<{ server?: any; catalog?: any; builtin?: any; draft?: any }>()
const emit = defineEmits<{ close: []; saved: [server?: any, oauth?: boolean] }>()
const native = computed(() => !studioConnected())
const old = props.server,
  app = props.catalog,
  studio = props.builtin,
  draft = props.draft
const base = '/api/mcp/servers'
const name = ref(old?.display_name || app?.name || draft?.name || ''),
  url = ref(old?.url || app?.url || draft?.url || '')
const enabled = ref<boolean>(old?.is_enabled ?? !draft?.turned_off)
const protocol = ref(old?.program || draft?.local ? 'stdio' : 'http'),
  cmd = ref(''),
  args = ref('')
const legacy = ref(old?.legacy_sse === true)
const oauth = ref(old?.use_oauth ?? (app?.auth === 'oauth' || !!draft?.use_oauth))
const token = ref(''),
  headers = ref(draft?.headers ? JSON.stringify(draft.headers, null, 2) : ''),
  clear = ref(false)
const clientID = ref(old?.oauth_client_id || draft?.client_id || ''),
  secret = ref(draft?.client_secret || ''),
  scopes = ref((draft?.oauth_scopes || []).join('\n'))
const callbackHost = ref(old?.oauth_callback_host || '127.0.0.1'),
  resource = ref(draft?.oauth_resource || '')
const slack = ref<string[]>(old?.slack_permissions || [])
const slackOptions = { private: '私有频道', messages: '私信', send: '发送消息', upload: '上传文件' }
const maps = ref((old?.image_input_mappings || []).length ? JSON.stringify(old.image_input_mappings, null, 2) : '')
const blender = studio?.builtin_id === 'blender'
const location = ref(studio?.blender_path || studio?.project_path || ''),
  port = ref(studio?.port || null)
const test = ref<any>(),
  { busy, perform } = useAction()
const probing = shallowRef<AbortController>()
onBeforeUnmount(() => probing.value?.abort())
async function inspect(values: unknown) {
  const controller = new AbortController()
  probing.value = controller
  const timeout = window.setTimeout(() => controller.abort('timeout'), 120000)
  try {
    let probe = await api(base + '/test', values, 'POST', undefined, controller.signal)
    while (probe.probe_id && !probe.ok && !probe.error && !probe.sign_in_required && !probe.needs_token) {
      await new Promise((r) => setTimeout(r, 1000))
      if (controller.signal.aborted) break
      probe = await api(base + '/probes/' + esc(probe.probe_id), undefined, 'GET', undefined, controller.signal)
    }
    if (!controller.signal.aborted) test.value = probe
  } catch (e) {
    if (!controller.signal.aborted) throw e
  } finally {
    clearTimeout(timeout)
    if (controller.signal.reason === 'timeout')
      test.value = { error: '测试等待超过两分钟，请确认服务状态后重试。' }
    probing.value = undefined
  }
}
const title = computed(
  () => studio?.display_name || (old ? '编辑连接器' : app ? '连接 ' + app.name : '添加 MCP 服务器')
)
const callback = computed(() => engine.value?.origin + base + '/oauth/callback')
const local = computed(() => !studio && protocol.value === 'stdio')
const canSave = computed(
  () => !busy.value && (studio || (name.value.trim() && (local.value ? cmd.value.trim() : url.value.trim())))
)
onMounted(async () => {
  if (studio) {
    enabled.value = !!studio.is_enabled
    return
  }
  if (local.value && url.value) {
    const parts = await api(base + '/stdio/decode', { url: url.value })
    cmd.value = parts.command
    args.value = parts.arguments.join('\n')
  }
})
const notice = computed(() =>
  local.value && native.value ? '可信程序以当前用户身份运行，不在代码沙盒内。参数明文保存，密钥请写入环境变量。' : local.value ? '本地命令会在运行 Studio 的电脑上启动程序，请先核对命令、参数和环境变量。' : ''
)
function parseHeader() {
  if (clear.value) return null
  const dict = headers.value.trim() ? JSON.parse(headers.value) : {}
  if (
    !dict ||
    typeof dict !== 'object' ||
    Array.isArray(dict) ||
    Object.values(dict).some((v) => typeof v !== 'string')
  )
    throw new Error('请求头或环境变量须为 JSON 字符串字典')
  if (token.value)
    dict[app?.token_header || 'Authorization'] = (app?.token_prefix ?? 'Bearer ') + token.value.trim()
  return Object.keys(dict).length ? dict : undefined
}
async function address() {
  if (!local.value) return url.value.trim()
  return (
    await api(base + '/stdio/encode', {
      command: cmd.value.trim(),
      arguments: args.value ? args.value.split(/\r?\n/) : [],
    })
  ).url
}
async function run(save: boolean) {
  perform(async () => {
    test.value = null
    if (studio) {
      const id = studio.builtin_id
      const body = {
        port: port.value || undefined,
        ...(blender ? { blender_path: location.value } : { project_path: location.value }),
      }
      if (
        (!save || enabled.value) &&
        !(await confirmAction('允许 Studio 连接 ' + studio.display_name + ' 并与指定的本地应用交互？'))
      )
        return
      const result = await api(
        base + '/builtins/' + esc(id) + (save ? '' : '/test'),
        { ...body, consent: true, ...(save ? { is_enabled: enabled.value } : {}) },
        save ? 'PUT' : 'POST'
      )
      if (save) {
        notify('连接设置已保存')
        emit('saved')
      } else test.value = result
      return
    }
    if (
      local.value &&
      !(await confirmAction(
        notice.value +
          '\n' +
          cmd.value +
          ' ' +
          args.value.replace(/\n/g, ' ') +
          '\n确认' +
          (save ? '保存此命令' : '执行测试') +
          '？'
      ))
    )
      return
    if (!local.value && !/^https?:\/\//i.test(url.value.trim()))
      throw new Error('请选择 HTTP(S) 地址，或切换到本地命令模式')
    const use_oauth = !local.value && oauth.value
    const values = {
      url: await address(),
      legacy_sse: native.value ? !local.value && legacy.value : undefined,
      headers: parseHeader(),
      use_oauth,
      oauth_client_id: use_oauth ? clientID.value || undefined : undefined,
      oauth_client_secret: use_oauth ? secret.value || undefined : undefined,
      oauth_callback_host: use_oauth ? callbackHost.value : undefined,
    }
    if (!save) {
      await inspect({ ...values, server_id: old?.id })
      return
    }
    if (!old && app?.auth === 'token' && !token.value.trim()) throw new Error('请输入访问令牌')
    if (!old && app?.needs_client && !clientID.value) throw new Error('请填写 OAuth 客户端 ID')
    if (old && old.url !== values.url && Object.keys(old.headers || {}).length && values.headers === undefined)
      throw new Error('地址已变化，请重新填写或清除已保存的请求头')
    const payload = {
      ...values,
      if_updated_at: native.value ? old?.updated_at : undefined,
      display_name: name.value.trim(),
      is_enabled: enabled.value,
      oauth_flow: use_oauth ? 'web' : undefined,
      image_input_mappings: maps.value.trim() ? JSON.parse(maps.value) : [],
      slack_permissions: app?.id === 'slack' ? slack.value : undefined,
      ...(old
        ? {}
        : {
            connector_id: app?.id,
            oauth_scopes: lines(scopes.value).length ? lines(scopes.value) : undefined,
            oauth_resource: resource.value || undefined,
            allowed_tools: draft?.allowed_tools,
            disabled_tools: draft?.disabled_tools || [],
          }),
    }
    const r = await api(base + '/' + (old ? esc(old.id) : ''), payload, old ? 'PUT' : 'POST')
    secret.value = token.value = headers.value = ''
    notify('已保存连接器')
    emit('saved', r, !old && use_oauth)
  })
}
</script>
<template>
  <Sheet :title="title" :width="610" :busy="busy" @close="emit('close')">
    <form id="connector-form" class="stack" @submit.prevent="run(true)">
      <template v-if="studio">
        <p v-if="studio.unavailable_reason" class="callout">{{ studio.unavailable_reason }}</p>
        <label v-if="studio.port">
          端口
          <input v-model.number="port" type="number" min="1" max="65535" required />
        </label>
        <label v-if="!['figma', 'roblox'].includes(studio.builtin_id)">
          {{ blender ? 'Blender 可执行文件' : '项目目录' }}
          <div class="row">
            <input v-model.trim="location" placeholder="自动检测" />
            <button
              type="button"
              class="secondary"
              v-if="!engine?.config.remote"
              @click="
                pick(blender ? 'file' : 'directory').then((x) => {
                  if (x) location = x
                })
              "
            >
              选择
            </button>
          </div>
        </label>
      </template>
      <template v-else>
        <div class="callout" v-if="app">
          {{ app.description }}
          <button v-if="app.docs_url" type="button" @click="external(app.docs_url)">
            配置说明
            <ExternalLink :size="12" />
          </button>
        </div>
        <label>
          连接器名称
          <input v-model="name" required autofocus />
        </label>
        <div class="tools" v-if="!app">
          <label class="check">
            <input type="radio" value="http" v-model="protocol" />
            HTTP
          </label>
          <label class="check">
            <input type="radio" value="stdio" v-model="protocol" />
            本地命令（stdio）
          </label>
        </div>
        <template v-if="local">
          <p class="callout">{{ notice }}</p>
          <label>
            可执行程序
            <input v-model.trim="cmd" required :placeholder="native ? '可信可执行文件的绝对路径' : '例如 uvx 或 npx'"  />
          </label>
          <label>
            启动参数
            <textarea rows="3" class="mono" v-model="args" placeholder="每行一个参数，保留顺序"></textarea>
          </label>
        </template>
        <template v-else>
          <label>
            服务器地址
            <input type="url" required v-model="url" :readonly="!!app" placeholder="https://example.org/mcp" />
          </label>
          <label v-if="native" class="check">
            <input type="checkbox" v-model="legacy" />
            兼容旧版 HTTP + SSE（默认使用 Streamable HTTP）
          </label>
          <label v-if="!app && !native" class="check">
            <input type="checkbox" v-model="oauth" />
            使用 OAuth 登录
          </label>
          <template v-if="oauth">
            <label>
              OAuth 客户端 ID
              <input
                v-model.trim="clientID"
                :required="!!app?.needs_client"
                :placeholder="app?.needs_client ? '输入应用 ID' : '可选，支持动态注册的服务可留空'"
              />
            </label>
            <label>
              客户端密钥
              <input
                type="password"
                autocomplete="new-password"
                v-model.trim="secret"
                :placeholder="old?.has_oauth_client_secret ? '已设置，留空保留' : '可选'"
              />
            </label>
            <p class="hint" v-if="app?.client_hint">{{ app.client_hint }}</p>
            <div>
              <p class="hint">登录回调地址</p>
              <button class="mono address" type="button" @click="copy(callback)">{{ callback }}</button>
            </div>
            <div class="tools" v-if="app?.id === 'slack'">
              <label class="check" v-for="(l, k) in slackOptions">
                <input type="checkbox" v-model="slack" :value="k" />
                {{ l }}
              </label>
            </div>
            <template v-if="!app && !old">
              <label>
                作用域
                <textarea v-model="scopes" placeholder="每行一个，可选"></textarea>
              </label>
              <label>
                资源地址
                <input v-model.trim="resource" placeholder="可选" />
              </label>
            </template>
          </template>
          <template v-else>
            <label>
              访问令牌
              <input
                type="password"
                autocomplete="new-password"
                v-model="token"
                :placeholder="old ? '留空保留现有设置' : app?.token_hint || '可选，默认使用 Bearer 认证'"
                :disabled="clear"
              />
            </label>
            <button v-if="app?.token_url" type="button" @click="external(app.token_url)">
              获取令牌
              <ExternalLink :size="13" />
            </button>
          </template>
        </template>
        <details :open="!!draft && !!Object.keys(draft.headers || {}).length">
          <summary>{{ local ? '环境变量' : '自定义请求头' }}{{ native ? '' : '与图片输入' }}</summary>
          <div class="stack">
            <label v-if="old" class="check">
              <input type="checkbox" v-model="clear" />
              清除保存的{{ local ? '环境变量' : '请求头' }}
            </label>
            <label>
              {{ local ? '环境变量' : '请求头' }} JSON
              <textarea
                class="mono"
                autocomplete="off"
                spellcheck="false"
                v-model="headers"
                :disabled="clear"
                rows="3"
                :placeholder="old ? '留空保留现有值，填写将整组替换' : '{}'"
              ></textarea>
            </label>
            <label v-if="!native">
              图片输入映射 JSON
              <textarea
                class="mono"
                v-model="maps"
                placeholder='[{"tool":"tool_name","field":"image","encoding":"base64"}]'
              ></textarea>
            </label>
          </div>
        </details>
      </template>
      <label class="check">
        <input type="checkbox" v-model="enabled" />
        启用连接器
      </label>
      <div v-if="test" :class="test.ok ? 'callout positive' : 'failure'">
        {{
          test.ok
            ? '连接成功，发现 ' + test.tool_count + ' 个工具'
            : test.error ||
              test.editor_error ||
              test.blender_error ||
              (test.sign_in_required ? '需要先登录' : '连接失败')
        }}
      </div>
    </form>
    <template #footer>
      <button type="button" v-if="probing" class="secondary" @click="probing.abort()">停止等待</button>
      <button type="button" v-else class="secondary" :disabled="!canSave" @click="run(false)">
        <Cable :size="15" />
        测试连接
      </button>
      <button class="primary" form="connector-form" :disabled="!canSave">
        <Loader2 class="spin" v-if="busy" :size="15" />
        {{ !studio && !local && !old && oauth ? '保存并登录' : '保存连接' }}
      </button>
    </template>
  </Sheet>
</template>
<style scoped>
.address {
  white-space: normal;
  text-align: left;
  color: var(--accent);
  padding: 5px 0;
}
</style>
