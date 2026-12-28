<script setup lang="ts">
import { temperature } from '../formatting.ts'
import { Cpu, Gauge, Thermometer, Zap } from 'lucide-vue-next'
import type { Hardware } from './config'
import { fmt, pct } from './metrics'
defineProps<{ hardware?: Hardware; name?: string; device: string; free?: number }>()
</script>
<template>
  <section class="panel ft-column device">
    <div class="ft-split">
      <h3 class="ft-caption">
        <Cpu :size="16" />
        计算设备
      </h3>
      <span class="badge">{{ (device || hardware?.backend || '检测中').toUpperCase() }}</span>
    </div>
    <div v-if="hardware?.devices?.length" class="ft-column">
      <div v-for="gpu in hardware.devices" :key="gpu.index" class="single">
        <strong>
          {{
            (hardware.devices.length > 1 ? 'GPU ' + gpu.index + ' · ' : '') +
            (gpu.name || gpu.gpu_name || name || device.toUpperCase())
          }}
        </strong>
        <template v-if="gpu.vram_total_gb">
          <div class="ft-split ft-note">
            <span>{{ device === 'mlx' ? '图形内存' : '显存' }}</span>
            <span>{{ fmt(gpu.vram_used_gb, 1) }} / {{ fmt(gpu.vram_total_gb, 1) }} GiB</span>
          </div>
          <div class="ft-meter"><i :style="{ width: pct(gpu.vram_used_gb, gpu.vram_total_gb) + '%' }" /></div>
        </template>
        <div v-if="device === 'mlx' && free != null" class="ft-note">可用统一内存约 {{ fmt(free, 1) }} GiB</div>
        <div class="ft-wrap ft-note stats">
          <span v-if="gpu.gpu_utilization_pct != null" title="GPU 利用率">
            <Gauge :size="14" />
            {{ fmt(gpu.gpu_utilization_pct, 1) }}%
          </span>
          <span v-if="gpu.temperature_c != null" title="温度">
            <Thermometer :size="14" />
            {{ temperature(gpu.temperature_c) }}
          </span>
          <span v-if="gpu.power_draw_w != null" title="功率">
            <Zap :size="14" />
            {{ fmt(gpu.power_draw_w, 1) }} W
          </span>
        </div>
      </div>
    </div>
    <p v-else class="ft-note">
      {{ name || (device === 'cpu' ? '当前服务使用 CPU 计算。' : '设备数据暂不可用。') }}
    </p>
  </section>
</template>
<style scoped>
.single {
  display: grid;
  gap: 7px;
}
.single strong {
  font-weight: 500;
  font-size: 13px;
  overflow-wrap: anywhere;
}
.single + .single {
  border-top: 1px solid var(--border);
  padding-top: 11px;
}
.stats {
  gap: 12px;
}
.stats span {
  display: inline-flex;
  gap: 4px;
  align-items: center;
}
</style>
