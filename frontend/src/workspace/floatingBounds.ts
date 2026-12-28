import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue'
import { display as d, toastCorner } from '../display'
import { fitPanel, type Bounds } from './monitorMath'

// Keep pointer motion out of persistent settings. Write only the final
// geometry, and preserve a natural height until a vertical edge is resized.
export function useFloatingBounds(box: Ref<HTMLElement | undefined>) {
  const x = ref(0),
    y = ref(0),
    width = ref(0),
    height = ref(0)
  const style = computed(() => ({
    left: x.value + 'px',
    top: y.value + 'px',
    width: width.value ? width.value + 'px' : undefined,
    height: d.collapsed || !height.value ? undefined : height.value + 'px',
  }))
  const fit = (edge: string, b: Bounds, dx = 0, dy = 0) =>
    fitPanel(edge, b, dx, dy, window.innerWidth, window.innerHeight)
  const size = () => ({ w: box.value?.offsetWidth || 290, h: box.value?.offsetHeight || 130 })
  const area = () => ({ x: x.value, y: y.value, ...size() })
  function place(b: Bounds) {
    x.value = b.x
    y.value = b.y
    const overlaps = box.value && b.x + b.w > window.innerWidth - 490 && b.y + b.h > window.innerHeight - 320
    toastCorner.value = overlaps ? (b.y > 300 ? 'above' : 'left') : ''
  }
  type Drag = { id: number; edge: string; start: Bounds; left: number; top: number }
  let drag: Drag | undefined
  function align() {
    if (!box.value || drag) return
    const { w, h } = size()
    place(
      fit('', {
        w,
        h,
        x: d.left === -1 ? window.innerWidth - w - 18 : d.left,
        y: d.top === -1 ? window.innerHeight - h - 28 : d.top,
      })
    )
  }
  function reset() {
    drag = undefined
    d.left = d.top = -1
    d.width = d.height = 0
    void nextTick(align)
  }
  function change(edge: string, start: Bounds, dx: number, dy: number) {
    const b = fit(edge, start, dx, dy)
    if (edge.match(/[ew]/)) width.value = b.w
    if (edge.match(/[ns]/)) height.value = b.h
    place(b)
  }
  function save() {
    Object.assign(d, { left: x.value, top: y.value, width: width.value, height: height.value })
  }
  function down(e: PointerEvent, edge = '') {
    if (drag || e.button !== 0 || !e.isPrimary || (e.target as HTMLElement).closest('button')) return
    drag = { id: e.pointerId, edge, start: area(), left: e.clientX, top: e.clientY }
    ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
  }
  function move(e: PointerEvent) {
    if (drag?.id === e.pointerId) change(drag.edge, drag.start, e.clientX - drag.left, e.clientY - drag.top)
  }
  function end(e: PointerEvent) {
    if (drag?.id !== e.pointerId) return
    drag = undefined
    save()
  }
  function key(e: KeyboardEvent, edge = '') {
    if (e.target !== e.currentTarget || drag || e.altKey || e.metaKey || e.ctrlKey) return
    if (e.key === 'Home') {
      e.preventDefault()
      reset()
      return
    }
    const delta: Record<string, number[]> = {
      ArrowLeft: [-1, 0],
      ArrowRight: [1, 0],
      ArrowUp: [0, -1],
      ArrowDown: [0, 1],
    }
    const dir = delta[e.key]
    if (!dir) return
    e.preventDefault()
    e.stopPropagation()
    const n = e.shiftKey ? 20 : 4
    // A keyboard resize at the edge of a screen grows toward the free side.
    if (edge === 'se' && box.value) {
      if (dir[0] > 0 && x.value + size().w >= window.innerWidth - 8) {
        edge = 'w'
        dir[0] *= -1
      }
      if (dir[1] > 0 && y.value + size().h >= window.innerHeight - 8) {
        edge = 'n'
        dir[1] *= -1
      }
    }
    change(edge, area(), dir[0] * n, dir[1] * n)
    save()
  }
  const observer = new ResizeObserver(align)
  watch(box, (el) => {
    observer.disconnect()
    drag = undefined
    if (el) {
      align()
      observer.observe(el)
    } else toastCorner.value = ''
  })
  watch(
    () => [d.left, d.top, d.width, d.height],
    () => {
      width.value = d.width > 0 ? d.width : 0
      height.value = d.height > 0 ? d.height : 0
      void nextTick(align)
    },
    { immediate: true }
  )
  onMounted(() => window.addEventListener('resize', align))
  onBeforeUnmount(() => {
    drag = undefined
    toastCorner.value = ''
    observer.disconnect()
    window.removeEventListener('resize', align)
  })
  return { style, reset, down, move, end, key }
}
