<script setup lang="ts">
import { ref, watch } from 'vue'
import { ShieldCheck, ShieldAlert } from 'lucide-vue-next'
import { alertError, api, confirmAction } from '../api'
const fingerprint = defineModel<string>({ required: true })
const props = defineProps<{ name: string; token: string; path?: string }>()
type Report = {
  requires_trust_remote_code?: boolean
  fingerprint?: string
  approvable?: boolean
  security_blocked?: boolean
  reason?: string
  block_cause?: string
  max_severity?: string
  findings?: unknown[]
  unsafe_files?: unknown[]
}
const result = ref<Report>()
const loading = ref(false)
let seq = 0
watch(
  () => [props.name, props.path, props.token],
  () => {
    seq++
    result.value = undefined
    fingerprint.value = ''
    loading.value = false
  }
)
async function scan() {
  const s = ++seq
  loading.value = true
  result.value = undefined
  fingerprint.value = ''
  try {
    const response = await api<Report>('/api/models/remote-code-scan', {
      model_name: props.name,
      hf_token: props.token || undefined,
      prefer_local_cache: !!props.path,
      model_local_path: props.path || undefined,
    })
    if (s === seq) result.value = response
  } catch (e) {
    alertError(e)
  } finally {
    if (s === seq) loading.value = false
  }
}
async function approve() {
  const report = result.value
  if (!report?.approvable || report.security_blocked || !report.fingerprint) return
  if (
    (await confirmAction(
      '该模型可能执行自定义 Python 代码，并以当前用户身份访问文件和网络。仅当你信任模型作者与当前版本时继续。',
      '允许此版本的模型代码？'
    )) &&
    result.value === report
  ) {
    try {
      const approved = await api('/api/models/remote-code-approval', {
        fingerprint: report.fingerprint,
        confirm: true,
      })
      if (result.value === report) fingerprint.value = approved.fingerprint
    } catch (e) {
      alertError(e)
    }
  }
}
async function revoke() {
  const key = fingerprint.value
  fingerprint.value = ''
  try {
    await api('/api/models/remote-code-approval', { fingerprint: key }, 'DELETE')
  } catch (e) {
    alertError(e)
  }
}
</script>
<template>
  <div class="ft-column remote">
    <div class="ft-split">
      <span class="ft-caption">
        <ShieldCheck :size="16" />
        {{ fingerprint ? '已允许此版本的自定义代码（检查后 1 小时内有效）' : '默认禁止模型自定义代码' }}
      </span>
      <button v-if="fingerprint" class="ft-link" @click="revoke">撤销本次允许</button>
      <button v-else class="secondary" :disabled="!name || loading" @click="scan">
        {{ loading ? '扫描中…' : '检查代码' }}
      </button>
    </div>
    <p class="ft-note">检查时可能从模型源下载配置与脚本。扫描结果不能保证代码安全。</p>
    <div v-if="result" class="ft-column ft-info">
      <p v-if="!result.requires_trust_remote_code">没有检测到需要授权的自定义代码。</p>
      <template v-else>
        <span class="ft-caption">
          <ShieldAlert :size="16" />
          {{ result.reason || result.block_cause || '检测到自定义代码' }} · {{ result.max_severity }}
        </span>
        <pre v-if="result.findings?.length || result.unsafe_files?.length" class="ft-code">{{
          JSON.stringify({ findings: result.findings, unsafe_files: result.unsafe_files }, null, 2)
        }}</pre>
        <button
          v-if="result.approvable && !result.security_blocked && result.fingerprint && !fingerprint"
          class="secondary"
          @click="approve"
        >
          允许此版本运行
        </button>
        <p v-if="!result.approvable || result.security_blocked" class="ft-bad">服务已阻止此来源，无法授权。</p>
      </template>
    </div>
  </div>
</template>
<style scoped>
.remote {
  font-size: 13px;
  gap: 6px;
}
</style>
