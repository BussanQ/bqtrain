<script setup lang="ts">
import { computed, ref, nextTick, watch } from 'vue'
import { appearance as style, season, calendarDay, savedStyle } from '../appearance'
import { packFor, seasonPacks, type Season } from '../seasons'
import SeasonGlobe from '../SeasonGlobe.vue'
import { route } from '../api'
import { label } from '../words'

const list = Object.keys(seasonPacks) as Season[]
const pack = computed(() => packFor(style.season_pack, calendarDay.value))
const controls = {
  season_greeting: '节日问候',
  season_snow: '飘雪',
  season_embers: '余烬',
  season_lights: '侧栏彩灯',
  season_frost: '输入框霜花',
  season_link: '在侧边栏显示入口',
}
function choose(k: Season | 'auto') {
  style.seasonal = true
  style.season_pack = k
  const warm = pack.value === 'embers'
  style.season_embers = warm
  style.season_snow = !warm
}
function surprise() {
  const candidates = list.filter((k) => k !== season.value)
  choose(candidates[Math.floor(Math.random() * candidates.length)])
}
const section = ref<HTMLElement>()
watch(
  [() => route.key, () => !!savedStyle.value, section],
  async () => {
    if (route.params.section === 'season' && route.page === 'settings' && route.params.tab === 'appearance') {
      await nextTick()
      section.value?.scrollIntoView({ block: 'center' })
    }
  },
  { immediate: true }
)
</script>
<template>
  <section class="panel stack" ref="section">
    <div class="between">
      <h2>季节主题</h2>
      <label class="check">
        <input type="checkbox" v-model="style.seasonal" />
        启用季节装饰
      </label>
    </div>
    <div class="season-preview">
      <div class="stack">
        <div class="tools">
          <button
            class="secondary"
            :aria-pressed="style.seasonal && style.season_pack === 'auto'"
            @click="choose('auto')"
          >
            自动切换
          </button>
          <button class="secondary" @click="surprise">随机主题</button>
          <button class="link" v-if="style.seasonal" @click="style.seasonal = false">移除装饰</button>
        </div>
        <div class="tools">
          <button
            v-for="k in list"
            :key="k"
            class="secondary"
            :aria-pressed="style.seasonal && style.season_pack === k"
            @click="choose(k)"
          >
            <i :style="{ background: seasonPacks[k].sky, boxShadow: 'inset -5px -3px ' + seasonPacks[k].glow }" />
            {{ label(seasonPacks[k].name) }}
          </button>
        </div>
        <small>自动模式在 12 月至 1 月 6 日使用雪松，之后使用冰川，3 月 1 日恢复原配色。手动主题全年有效。</small>
        <small v-if="style.seasonal && season">
          正在预览 {{ label(seasonPacks[season].name) }} · 保存外观后生效
        </small>
      </div>
      <SeasonGlobe :pack="pack || 'glacier'" />
    </div>
    <div v-if="style.seasonal" class="toggles">
      <label v-for="(text, key) in controls" :key="key" class="check">
        <input type="checkbox" v-model="style[key]" />
        {{ label(text) }}
      </label>
    </div>
  </section>
</template>
<style scoped>
.season-preview {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 152px;
  gap: 12px;
  align-items: center;
}
.toggles {
  display: flex;
  gap: 10px 18px;
  flex-wrap: wrap;
}
button[aria-pressed='true'] {
  color: var(--accent);
  border-color: var(--accent);
  background: var(--tint);
}
i {
  height: 16px;
  width: 16px;
  display: inline-block;
  border-radius: 50%;
}
@media (max-width: 740px) {
  .season-preview {
    grid-template-columns: 1fr;
  }
}
</style>
