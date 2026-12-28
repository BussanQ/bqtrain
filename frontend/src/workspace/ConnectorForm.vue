<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { Cable, ExternalLink, Loader2 } from 'lucide-vue-next'
import { nativeOwner, api, confirmAction, external, download, notify, pick, copy } from '../api'
import { esc, lines, useAction } from './common'
import Sheet from './Sheet.vue'
const props = defineProps<{ server?: any; catalog?: any; builtin?: any; draft?: any; accounts?: any[] }>()
const emit = defineEmits<{ close: []; saved: [server?: any, oauth?: boolean] }>()
const native = computed(() => nativeOwner())
const old = props.server,
  app = props.catalog,
  builtin = props.builtin,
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
  scopes = ref((old?.oauth_scopes || draft?.oauth_scopes || []).join('\n'))
const callbackHost = ref(old?.oauth_callback_host || '127.0.0.1'),
  resource = ref(old?.oauth_resource || draft?.oauth_resource || '')
const issuer = ref(old?.oauth_issuer || '')
const portOAuth = ref<number | undefined>(old?.oauth_callback_port || undefined)
const clearClientSecret = ref(false)
const clientJSON = ref('')
const source = ref('')
const revealSecret = ref(false),
  revealToken = ref(false)
const donor = computed(() => props.accounts?.find((s) => s.id === source.value))
const related = computed(() => props.accounts?.filter((s) => s.oauth_client_id === old?.oauth_client_id) || [])
function replaceClient() {
  void perform(async () => {
    if (!old || !app || !clientID.value.trim() || !related.value.length) return
    if (
      !(await confirmAction(
        '将更换以下连接的客户端 ID 和密钥，清除原登录和工具权限。之后需逐个重新登录。未填写密钥时会移除原密钥。\n' +
          related.value.map((s) => s.display_name).join('\n'),
        '更换同组 Google 客户端？'
      ))
    )
      return
    const report = await api(
      base + '/google-client',
      {
        confirmed: true,
        previous_client_id: old.oauth_client_id,
        client_id: clientID.value.trim(),
        client_secret: clearClientSecret.value ? '' : secret.value,
        targets: related.value.map((s) => ({ id: s.id, if_updated_at: s.updated_at })),
      },
      'PUT'
    )
    secret.value = ''
    notify('已更换 ' + report.updated + ' 个连接的客户端，请重新登录')
    emit('saved')
  })
}
function importClient() {
  try {
    const json = JSON.parse(clientJSON.value)
    const data = json.installed || json.web || json
    if (typeof data.client_id !== 'string' || !data.client_id) throw new Error()
    clientID.value = data.client_id
    clearClientSecret.value = false
    secret.value = typeof data.client_secret === 'string' ? data.client_secret : ''
    clientJSON.value = ''
    notify('已读取客户端 ID 和密钥，保存后生效')
  } catch {
    notify('没有识别到有效的客户端 JSON', 'error')
  }
}
const slack = ref<string[]>(old?.slack_permissions || [])
const slackOptions = { private: '私有频道', messages: '私信', send: '发送消息', upload: '上传文件' }
const maps = ref((old?.image_input_mappings || []).length ? JSON.stringify(old.image_input_mappings, null, 2) : '')
const blender = builtin?.builtin_id === 'blender'
const editorMode = ref(builtin?.editor_mode || 'mcp')
const editorPath = ref(builtin?.mcp_path || '/mcp')
const editorRoot = base + '/builtins/' + (builtin?.builtin_id || '')
function getAdapter() {
  void perform(async () => {
    await download(editorRoot + '/adapter.zip', 'BQTrain-' + builtin.builtin_id + '.zip')
  })
}
function installAdapter() {
  void perform(async () => {
    if (!location.value) throw new Error('请先选择项目目录')
    if (
      !(await confirmAction(
        '将 BQTrain 场景扩展写入 ' +
          location.value +
          '。不会覆盖同名文件。启用后扩展会随编辑器项目加载，预览和场景操作需另行配对。',
        '安装到此项目？'
      ))
    )
      return
    const report = await api(editorRoot + '/install', { project_path: location.value, consent: true })
    notify('已准备扩展文件 ' + report.files.join('、'))
  })
}
function launchBlender() {
  void perform(async () => {
    if (
      !(await confirmAction(
        '启动 ' + (location.value || '自动检测的 Blender 程序') + '？请确认可执行文件来源可信。'
      ))
    )
      return
    await api(editorRoot + '/launch', { consent: true, blender_path: location.value })
    notify('已请求启动 Blender')
  })
}
const location = ref(builtin?.blender_path || builtin?.project_path || ''),
  port = ref(builtin?.port || null)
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
  () => builtin?.display_name || (old ? '编辑连接器' : app ? '连接 ' + app.name : '添加 MCP 服务器')
)
const fixedPort = computed(
  () => portOAuth.value || (clientID.value && app?.category !== 'Google' ? 41719 : undefined)
)
const callback = computed(
  () => 'http://' + callbackHost.value + ':' + (fixedPort.value || '自动端口') + base + '/oauth/callback'
)
const local = computed(() => !builtin && protocol.value === 'stdio')
const canSave = computed(
  () => !busy.value && (builtin || (name.value.trim() && (local.value ? cmd.value.trim() : url.value.trim())))
)
onMounted(async () => {
  if (builtin) {
    enabled.value = !!builtin.is_enabled
    return
  }
  if (local.value && url.value) {
    const parts = await api(base + '/stdio/decode', { url: url.value })
    cmd.value = parts.command
    args.value = parts.arguments.join('\n')
  }
})
const notice = computed(() =>
  local.value && native.value
    ? '可信程序以当前用户身份运行，不在代码沙盒内。参数明文保存，密钥请写入环境变量。'
    : local.value
      ? '本地命令会在运行 BQTrain 的电脑上启动程序，请先核对命令、参数和环境变量。'
      : ''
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
    if (builtin) {
      const id = builtin.builtin_id
      const body = {
        port: port.value || undefined,
        editor_mode: editorMode.value,
        mcp_path: editorPath.value,
        if_updated_at: builtin.updated_at,
        ...(blender ? { blender_path: location.value } : { project_path: location.value }),
      }
      if (
        (!save || enabled.value) &&
        !(await confirmAction('允许 BQTrain 连接 ' + builtin.display_name + ' 并与指定的本地应用交互？'))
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
      legacy_sse: !local.value && !app?.direct && legacy.value,
      connector_id: app?.id,
      slack_permissions: app?.id === 'slack' ? slack.value : undefined,
      headers: parseHeader(),
      use_oauth,
      oauth_client_id: use_oauth && !donor.value ? clientID.value : undefined,
      google_client_source:
        use_oauth && donor.value ? { id: donor.value.id, if_updated_at: donor.value.updated_at } : undefined,
      oauth_client_secret:
        use_oauth && !donor.value && !clearClientSecret.value ? secret.value || undefined : undefined,
      oauth_callback_host: use_oauth ? callbackHost.value : undefined,
      oauth_callback_port: use_oauth ? portOAuth.value || null : undefined,
      oauth_issuer: use_oauth && !app ? issuer.value.trim() : undefined,
      oauth_scopes: use_oauth && !app ? lines(scopes.value) : undefined,
      oauth_resource: use_oauth && !app ? resource.value.trim() : undefined,
      clear_oauth_secret: use_oauth && clearClientSecret.value,
    }
    if (!save) {
      await inspect({ ...values, server_id: old?.id })
      return
    }
    if (!old && app?.auth === 'token' && !token.value.trim()) throw new Error('请输入访问令牌')
    if (!old && app?.needs_client && !clientID.value && !donor.value) throw new Error('请填写 OAuth 客户端 ID')
    if (old && old.url !== values.url && Object.keys(old.headers || {}).length && values.headers === undefined)
      throw new Error('地址已变化，请重新填写或清除已保存的请求头')
    const payload = {
      ...values,
      if_updated_at: old?.updated_at,
      display_name: name.value.trim(),
      is_enabled: enabled.value,
      oauth_flow: use_oauth ? 'web' : undefined,
      image_input_mappings: maps.value.trim() ? JSON.parse(maps.value) : [],
      ...(old
        ? {}
        : {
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
      <template v-if="builtin">
        <p v-if="builtin.unavailable_reason && editorMode === 'mcp'" class="callout">
          {{ builtin.unavailable_reason }}
        </p>
        <p class="hint">
          {{ builtin.hint }}
          <button type="button" @click="external(builtin.docs_url)">
            配置说明
            <ExternalLink :size="12" />
          </button>
        </p>
        <label v-if="builtin.has_bridge">
          连接方式
          <select v-model="editorMode">
            <option value="mcp">{{ builtin.builtin_id === 'roblox' ? '官方本机 MCP' : '本机 HTTP MCP' }}</option>
            <option value="bridge">BQTrain 场景扩展</option>
          </select>
        </label>
        <p v-if="editorMode === 'bridge'" class="callout">
          保存并启用后，打开编辑器预览获取一次性配对码。配对期间可以查看当前场景、增改基本物体和控制视角。
        </p>
        <label v-if="builtin.port && editorMode === 'mcp'">
          端口
          <input v-model.number="port" type="number" min="1024" max="65535" required />
        </label>
        <label v-if="builtin.port && editorMode === 'mcp'">
          服务路径
          <select v-model="editorPath">
            <option>/mcp</option>
            <option>/</option>
          </select>
        </label>
        <label v-if="!['figma', 'roblox'].includes(builtin.builtin_id)">
          {{ blender ? 'Blender 可执行文件' : '项目目录' }}
          <div class="row">
            <input v-model.trim="location" placeholder="自动检测" />
            <button
              type="button"
              class="secondary"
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
        <div class="tools">
          <button type="button" class="secondary" v-if="builtin.has_bridge" @click="getAdapter">
            下载场景扩展
          </button>
          <button
            type="button"
            class="secondary"
            v-if="['godot', 'unity', 'unreal'].includes(builtin.builtin_id)"
            :disabled="!location || busy"
            @click="installAdapter"
          >
            安装到项目
          </button>
          <button v-if="blender" type="button" class="secondary" @click="launchBlender">启动 Blender</button>
        </div>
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
            <input v-model.trim="cmd" required :placeholder="'可信可执行文件的绝对路径'" />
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
          <label v-if="!app?.direct" class="check">
            <input type="checkbox" v-model="legacy" />
            兼容旧版 HTTP + SSE（默认使用 Streamable HTTP）
          </label>
          <label v-if="!app" class="check">
            <input type="checkbox" v-model="oauth" />
            使用 OAuth 登录
          </label>
          <template v-if="oauth">
            <label v-if="app?.category === 'Google' && !old && accounts?.length">
              OAuth 应用
              <select v-model="source">
                <option value="">使用新客户端</option>
                <option v-for="s in accounts" :key="s.id" :value="s.id">复用 {{ s.display_name }} 的客户端</option>
              </select>
            </label>
            <p v-if="donor" class="hint">仅复用应用 ID 和密钥。账户和权限需要单独授权。</p>
            <template v-else>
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
                  :type="revealSecret ? 'text' : 'password'"
                  autocomplete="new-password"
                  v-model.trim="secret"
                  :disabled="clearClientSecret"
                  :placeholder="old?.has_oauth_client_secret ? '已设置，留空保留' : '可选'"
                />
              </label>
              <label class="check" v-if="secret">
                <input type="checkbox" v-model="revealSecret" />
                显示输入的密钥
              </label>
              <label class="check" v-if="old?.has_oauth_client_secret">
                <input type="checkbox" v-model="clearClientSecret" />
                清除客户端密钥
              </label>
              <p class="hint" v-if="app?.client_hint">{{ app.client_hint }}</p>
              <details v-if="app?.category === 'Google'">
                <summary>从 Google 桌面客户端 JSON 填写</summary>
                <p class="hint">
                  请先在 Google Cloud 启用此应用的 API。粘贴下载的客户端配置，仅在此处读取 ID 和密钥。
                </p>
                <div class="row">
                  <input
                    type="password"
                    v-model="clientJSON"
                    autocomplete="new-password"
                    placeholder="粘贴客户端 JSON"
                  />
                  <button type="button" class="secondary" :disabled="!clientJSON.trim()" @click="importClient">
                    读取配置
                  </button>
                </div>
              </details>
              <button
                type="button"
                class="secondary"
                v-if="app?.category === 'Google' && old?.oauth_client_id && related.length > 1"
                :disabled="busy || !clientID"
                @click="replaceClient"
              >
                将客户端更改应用到同组 {{ related.length }} 个连接
              </button>
            </template>
            <div v-if="app?.scopes?.length">
              <p class="hint">登录会申请以下权限</p>
              <p class="hint mono" v-for="name in app.scopes" :key="name">{{ name }}</p>
            </div>
            <div class="row">
              <label class="fill">
                回调地址
                <select v-model="callbackHost">
                  <option>127.0.0.1</option>
                  <option>localhost</option>
                </select>
              </label>
              <label class="fill">
                端口
                <input
                  type="number"
                  min="1024"
                  max="65535"
                  v-model.number="portOAuth"
                  :placeholder="String(fixedPort || '自动分配')"
                />
              </label>
            </div>
            <button
              v-if="fixedPort"
              class="mono address"
              type="button"
              title="复制回调地址"
              @click="copy(callback)"
            >
              {{ callback }}
            </button>
            <p v-else class="hint">登录时自动选择空闲端口。需要预先登记回调地址的应用，请填写固定端口。</p>
            <div class="tools" v-if="app?.id === 'slack'">
              <label class="check" v-for="(l, k) in slackOptions">
                <input type="checkbox" v-model="slack" :value="k" />
                {{ l }}
              </label>
            </div>
            <template v-if="!app">
              <label>
                授权机构地址
                <input v-model.trim="issuer" placeholder="留空，自动发现 HTTPS 发行方" />
              </label>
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
                :type="revealToken ? 'text' : 'password'"
                autocomplete="new-password"
                v-model="token"
                :placeholder="old ? '留空保留现有设置' : app?.token_hint || '可选，默认使用 Bearer 认证'"
                :disabled="clear"
              />
            </label>
            <label class="check" v-if="token">
              <input type="checkbox" v-model="revealToken" />
              显示输入的令牌
            </label>
            <button v-if="app?.token_url" type="button" @click="external(app.token_url)">
              获取令牌
              <ExternalLink :size="13" />
            </button>
          </template>
        </template>
        <details :open="!!draft && !!Object.keys(draft.headers || {}).length">
          <summary>{{ local ? '环境变量' : '自定义请求头' }}{{ app?.direct ? '' : '与图片输入' }}</summary>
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
            <label v-if="!app?.direct">
              图片输入映射 JSON
              <span class="hint">
                映射后仅可发送本条消息中唯一的图片，每次都需确认。输入字段须为字符串，编码为 base64 或 data_url。
              </span>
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
            ? (test.verified === false ? '已验证授权状态，未读取云端文件。可用工具数为 ' : '连接成功，发现 ') +
              test.tool_count +
              (test.verified === false ? '' : ' 个工具')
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
        {{ !builtin && !local && !old && oauth ? '保存并登录' : '保存连接' }}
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
