<script setup lang="ts">
import { computed, ref } from 'vue'
import { ArrowDown, ArrowUp } from 'lucide-vue-next'
import { api } from '../api'
import { label } from '../words'
import { readDeviceLayout, updateDeviceLayout, type DeviceCommand } from './launchDevices'
type Device = { index: number; name: string; total_gb?: number }
const props = defineProps<{ weights?: boolean }>()
const ids = defineModel<string>('ids', { required: true })
const shares = defineModel<string>('shares', { required: true })
const rows = computed(() => readDeviceLayout(ids.value, props.weights ? shares.value : ''))
const total = computed(() => rows.value?.reduce((n, r) => n + (r.weight ?? 1), 0) ?? 0)
const cards = ref<Device[]>(),
  busy = ref(false),
  error = ref('')
async function list() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const response = await api<{ gpus?: Device[] }>('/api/train/parallel/capabilities')
    cards.value = response.gpus || []
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}
function change(command: DeviceCommand) {
  if (!rows.value) return
  const layout = updateDeviceLayout(rows.value, command)
  ids.value = layout.ids
  shares.value = layout.shares
}
function toggle(e: Event) {
  if ((e.target as HTMLDetailsElement).open && !cards.value) void list()
}
</script>
<template>
  <details class="device-order" @toggle="toggle">
    <summary>选择 GPU 和调整顺序</summary>
    <div class="row">
      <button type="button" @click="list" :disabled="busy">刷新设备</button>
      <button
        type="button"
        @click="
          () => {
            ids = ''
            shares = ''
          }
        "
      >
        自动选择设备
      </button>
      <button type="button" v-if="weights" :disabled="!shares" @click="shares = ''">重置分配比例</button>
    </div>
    <p v-if="error" class="error-box">{{ error }}</p>
    <p v-else-if="!rows" class="note">请先检查手填的设备编号和分配比例，或恢复自动选择。</p>
    <template v-else>
      <p class="hint" v-if="busy">正在读取设备列表…</p>
      <p class="hint" v-else-if="!cards?.length">没有检测到可列出的计算卡。可保留自动选择或手动填写。</p>
      <label class="row device" v-for="card in cards" :key="card.index">
        <input
          type="checkbox"
          :checked="rows.some((r) => r.id === card.index)"
          @change="change({ select: card.index })"
        />
        <span class="truncate">GPU {{ card.index }} · {{ card.name }}</span>
        <small v-if="card.total_gb">{{ card.total_gb }} GiB</small>
      </label>
      <p class="hint" v-if="rows.length">按以下顺序使用设备。移动设备时会保留对应的权重。</p>
      <div class="device-row" v-for="(item, i) in rows" :key="item.id">
        <span>GPU {{ item.id }}</span>
        <button
          type="button"
          :aria-label="label('上移设备') + ' ' + item.id"
          class="icon"
          :disabled="!i"
          @click="change({ move: item.id, offset: -1 })"
        >
          <ArrowUp :size="14" />
        </button>
        <button
          type="button"
          :aria-label="label('下移设备') + ' ' + item.id"
          class="icon"
          :disabled="i === rows.length - 1"
          @click="change({ move: item.id, offset: 1 })"
        >
          <ArrowDown :size="14" />
        </button>
        <template v-if="weights && rows.length > 1">
          <label>
            {{ label('权重') }}
            <input
              type="number"
              :aria-label="label('设备分配权重') + ' ' + item.id"
              step="any"
              min="0"
              :value="item.weight ?? ''"
              placeholder="自动"
              @change="change({ id: item.id, weight: Number(($event.target as HTMLInputElement).value || 1) })"
            />
          </label>
          <span v-if="item.weight != null && total">{{ ((item.weight / total) * 100).toFixed(1) }}%</span>
        </template>
      </div>
    </template>
  </details>
</template>
<style scoped>
.device-order {
  grid-column: 1/-1;
  padding: 6px 0;
  min-width: 0;
}
.device-order summary {
  cursor: pointer;
  font-weight: 550;
  font-size: 13px;
}
.device-row,
.device-order .row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 12px;
  margin-top: 7px;
}
.device small {
  margin-left: auto;
}
.device-row label {
  margin-left: auto;
}
.device-row input {
  max-width: 78px;
  padding: 5px;
}
.device-row span {
  min-width: 52px;
  text-align: right;
  font-variant-numeric: tabular-nums;
}
.device-order .hint {
  margin-top: 10px;
}
</style>
