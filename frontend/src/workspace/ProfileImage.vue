<script setup lang="ts">
import { computed } from 'vue'
import { Flame, Leaf, Moon, Mountain, Star, UserRound, Waves } from 'lucide-vue-next'
import { profileAsset, type Profile } from '../profile'
const props = withDefaults(defineProps<{ data: Profile; size?: number }>(), { size: 30 })
const icons = {
  leaf: Leaf,
  moon: Moon,
  star: Star,
  wave: Waves,
  mountain: Mountain,
  flame: Flame,
  default: UserRound,
}
const icon = computed(() =>
  props.data.picture === 'none' || props.data.picture === 'upload' ? UserRound : icons[props.data.picture]
)
</script>
<template>
  <span
    class="profile-icon"
    :class="[data.picture, data.shape]"
    aria-hidden="true"
    :style="{ width: size + 'px', height: size + 'px' }"
  >
    <img
      v-if="data.picture === 'upload' && data.avatar_rev"
      :src="profileAsset('avatar', data)"
      alt=""
      referrerpolicy="no-referrer"
    />
    <component v-else :is="icon" :size="Math.round(size * 0.56)" :stroke-width="1.8" />
  </span>
</template>
<style scoped>
.profile-icon {
  display: inline-grid;
  place-items: center;
  color: var(--accent);
  background: var(--tint);
  overflow: hidden;
  flex-shrink: 0;
  vertical-align: middle;
}
.profile-icon.circle {
  border-radius: 50%;
}
.profile-icon.rounded {
  border-radius: 26%;
}
.profile-icon.leaf {
  color: #157452;
  background: #d2fae8;
}
.profile-icon.star {
  color: #915509;
  background: #ffedc4;
}
.profile-icon.wave {
  color: #1867a8;
  background: #d9efff;
}
.profile-icon.flame {
  color: #b2492f;
  background: #ffded6;
}
.profile-icon.moon {
  color: #53409f;
  background: #e7deff;
}
.profile-icon.mountain {
  color: #126177;
  background: #d6f0f1;
}
img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
</style>
