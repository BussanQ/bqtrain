import { shallowRef } from 'vue'
import { engine } from '../api'

export type Picture = { src: string; path?: string; name: string; origin: HTMLImageElement; draft?: string }
type View = { items: Picture[]; index: number; remove?: (id: string) => void }
export const pictureView = shallowRef<View>()

export function openPicture(e: Event, remove?: (id: string) => void) {
  const target = e.currentTarget
  if (!(target instanceof HTMLImageElement)) return
  e.preventDefault()
  e.stopPropagation()
  const base = engine.value?.base
  const group = target.closest('[data-picture-set]')
  const candidates = group ? [...group.querySelectorAll<HTMLImageElement>('img[data-picture]')] : [target]
  const items: Picture[] = []
  let index = -1
  for (const origin of candidates) {
    const src = origin.currentSrc || origin.src
    const path = origin.dataset.path
    if (
      !/^data:image\/(?:png|jpeg|webp|gif);base64,/i.test(src) &&
      !(base && src.startsWith(base + '/api/')) &&
      !src.startsWith('blob:' + location.origin + '/')
    )
      continue
    if (origin === target) index = items.length
    items.push({
      origin,
      src,
      name: origin.dataset.name || origin.alt || 'Image',
      path: path?.startsWith('/api/') ? path : undefined,
      draft: origin.dataset.draft,
    })
  }
  if (index >= 0) pictureView.value = { items, index, remove }
}
