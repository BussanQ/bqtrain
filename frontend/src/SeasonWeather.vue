<script setup lang="ts">
defineProps<{ snow?: boolean; embers?: boolean }>()
const particles = Array.from({ length: 28 }, (_, i) => ({
  left: ((i * 31 + 7) % 100) + '%',
  '--size': 1.5 + ((i * 7) % 5) * 0.68 + 'px',
  '--sway': (i % 2 ? 1 : -1) * (18 + ((i * 11) % 68)) + 'px',
  '--duration': 9 + ((i * 5) % 11) + 's',
  '--delay': -i * 2.17 + 's',
}))
</script>
<template>
  <div class="season-weather" aria-hidden="true">
    <template v-if="snow"><i v-for="(v, i) in particles" :key="'s' + i" :style="v" /></template>
    <template v-if="embers">
      <i class="ember" v-for="(v, i) in particles.slice(0, 15)" :key="'e' + i" :style="v" />
    </template>
  </div>
</template>
<style scoped>
.season-weather {
  position: absolute;
  inset: 0;
  overflow: hidden;
  pointer-events: none;
  user-select: none;
  z-index: 1;
}
i {
  position: absolute;
  top: 0;
  display: block;
  width: var(--size);
  height: var(--size);
  border-radius: 100%;
  background: #c2e7fa;
  box-shadow: 0 0 3px #477dad55;
  animation: drift var(--duration) linear var(--delay) infinite;
}
i.ember {
  background: #f3ab42;
  box-shadow: 0 0 8px 2px #fb8c2d65;
  animation-direction: reverse;
  animation-duration: calc(var(--duration) * 0.68);
}
@keyframes drift {
  0% {
    opacity: 0;
    transform: translate(0, -10px);
  }
  15%,
  80% {
    opacity: 0.65;
  }
  40% {
    transform: translate(var(--sway), 42vh);
  }
  100% {
    opacity: 0;
    transform: translate(0, 104vh);
  }
}
@media (prefers-reduced-motion: reduce) {
  .season-weather {
    display: none;
  }
}
:global(.bq-reduced_motion) .season-weather {
  display: none;
}
</style>
