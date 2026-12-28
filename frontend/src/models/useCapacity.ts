import { ref, watch } from 'vue'
import { api, engine, nativeOwner } from '../api'
import { chatDisplay } from '../chat/conversation'
import { restricted, user } from '../web'
import type { DeviceCapacity } from './capacity'

export function useCapacity() {
  const capacity = ref<DeviceCapacity>()
  watch(
    [() => engine.value?.base, () => chatDisplay.fitOnly, () => engine.value?.phase],
    async (_, __, clear) => {
      capacity.value = undefined
      if (!chatDisplay.fitOnly || !nativeOwner() || (user.value && !user.value.owner) || restricted.value) return
      const controller = new AbortController()
      clear(() => controller.abort())
      try {
        const result = await api<DeviceCapacity>(
          '/api/picker/capacity',
          undefined,
          'GET',
          undefined,
          controller.signal
        )
        if (!controller.signal.aborted) capacity.value = result
      } catch {
        /* Keep all entries visible if no usable measurement is available. */
      }
    },
    { immediate: true }
  )
  return capacity
}
