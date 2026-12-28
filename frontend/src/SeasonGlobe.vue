<script setup lang="ts">
import { ref, useId } from 'vue'
import { seasonPacks, type Season } from './seasons'
defineProps<{ pack: Season }>()
const clip = useId(),
  spin = ref(0)
</script>
<template>
  <button
    class="globe"
    :style="{ '--night': seasonPacks[pack].sky, '--glow': seasonPacks[pack].glow }"
    title="摇一摇雪花球"
    type="button"
    @click="spin++"
  >
    <svg :key="spin" :class="{ shake: spin }" viewBox="0 0 160 162" width="148" height="150" aria-hidden="true">
      <defs>
        <clipPath :id="clip"><circle cx="80" cy="70" r="63" /></clipPath>
      </defs>
      <ellipse cx="80" cy="149" rx="60" ry="6" fill="currentColor" opacity=".12" />
      <g :clip-path="'url(#' + clip + ')'">
        <path fill="var(--night)" d="M0 0H160V150H0z" />
        <circle cx="100" cy="40" r="22" fill="var(--glow)" opacity=".13" />
        <circle cx="100" cy="40" r="13" fill="var(--glow)" />
        <path d="M2 95L52 45 80 75 101 55 169 108Z" fill="#a0cfe1" />
        <path d="M35 62L52 45 73 67 57 59 51 63 48 57Z M87 69L101 55 118 69 101 64 97 68Z" fill="#f4feff" />
        <path d="M0 91Q40 66 91 83T160 75V140H0Z" fill="#d5e8ef" />
        <g
          fill="#153c42"
          v-for="(tree, i) of [
            [31, 86, 1.1],
            [54, 86, 0.58],
            [117, 92, 0.86],
            [131, 87, 1.1],
          ]"
          :key="i"
          :transform="'translate(' + tree[0] + ' ' + tree[1] + ') scale(' + tree[2] + ')'"
        >
          <path d="M0-30L-9-12H-6L-14 4H-9L-18 20H18L9 4H14L6-12H9Z" />
          <path d="M0-30L-6-18 0-22 6-18Z" fill="#e8f9ff" />
        </g>
        <path d="M62 83L82 67 102 83V107H62Z" fill="#7c4232" />
        <path d="M58 84L82 64 106 84" stroke="#f7fbf8" stroke-width="6" fill="none" stroke-linecap="round" />
        <path fill="var(--glow)" d="M70 86H78V96H70Z M86 86H94V96H86Z" />
        <path d="M0 102Q37 85 85 101T160 94V140H0Z" fill="#f0faff" />
        <g class="flakes" fill="white">
          <circle
            v-for="n in 34"
            :key="n"
            :cx="13 + ((n * 47) % 134)"
            :cy="10 + ((n * 23) % 103)"
            :r="(n % 3) * 0.5 + 0.65"
          />
        </g>
        <path
          d="M29 64A50 50 0 0 1 60 24"
          stroke="white"
          stroke-width="5"
          opacity=".4"
          fill="none"
          stroke-linecap="round"
        />
      </g>
      <circle cx="80" cy="70" r="63" fill="none" stroke="#a7d8ed" stroke-width="2" />
      <path d="M44 124H116L125 145Q125 148 120 148H40Q35 148 35 145Z" fill="var(--night)" />
      <path d="M42 131H118 M39 141H121" stroke="var(--glow)" stroke-width="2" />
    </svg>
  </button>
</template>
<style scoped>
.globe {
  display: grid;
  place-items: center;
  padding: 0;
  border: 0;
  height: auto;
  min-height: auto;
  background: transparent !important;
  border-radius: 50%;
  margin: auto;
}
.globe svg {
  display: block;
  max-width: 100%;
}
.shake {
  animation: shake 0.48s ease-out;
  transform-origin: 50% 86%;
}
.shake .flakes {
  animation: spin 1.5s ease-out;
  transform-origin: 80px 70px;
}
@keyframes shake {
  25% {
    transform: rotate(-8deg);
  }
  55% {
    transform: rotate(6deg);
  }
  80% {
    transform: rotate(-3deg);
  }
}
@keyframes spin {
  0% {
    transform: rotate(0);
  }
  30% {
    transform: rotate(-86deg) translateY(13px);
  }
  100% {
    transform: rotate(-360deg);
  }
}
@media (prefers-reduced-motion: reduce) {
  .shake,
  .shake .flakes {
    animation: none;
  }
}
</style>
