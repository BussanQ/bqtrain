import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { nativeOwner, api } from '../api'
import { user, restricted } from '../web'
import { repoId, type Variants } from '../models/catalog'
import { fitsQuant } from '../models/capacity'
import { chatDisplay } from './conversation'
import { humanError, shortName, type Model } from './protocol'
import type { Chat } from './useChat'
import type { Ref } from 'vue'

function family(m: Model) {
  if (!m.isGGUF || !m.quant || m.provider) return ''
  if (m.repo) return m.repo
  const name = shortName(m.id)
  const pos = name.toUpperCase().lastIndexOf(m.quant.toUpperCase())
  if (pos < 0) return ''
  const base = (name.slice(0, pos) + name.slice(pos + m.quant.length)).replace(/[-_.]*\.gguf$/i, '')
  return base ? m.id.slice(0, -name.length) + base : ''
}
type Bucket = { key: string; repo?: string; title: string; items: Model[]; versions: boolean }

export function usePicker(chat: Chat, filter: Ref<string>, provider: Ref<string>) {
  const variants = ref(new Map<string, Variants>())
  const fetching = ref(new Set<string>()),
    failures = ref(new Map<string, string>())
  const hasResident = computed(() => chat.models.local.some((m) => m.loaded))
  const liveOnly = computed(
    () => !chatDisplay.expandLoaded && hasResident.value && !filter.value && !provider.value && !chat.compare
  )
  const allowLookup = computed(
    () =>
      chatDisplay.showAllQuantizations &&
      nativeOwner() &&
      (!user.value || user.value.owner) &&
      !restricted.value &&
      !liveOnly.value
  )
  const controller = new AbortController()
  const toggled = ref(new Set<string>())
  function opened(key: string) {
    return !!filter.value || chatDisplay.expandQuantizations !== toggled.value.has(key)
  }
  function toggle(key: string) {
    if (toggled.value.has(key)) toggled.value.delete(key)
    else toggled.value.add(key)
  }
  watch(
    () => chatDisplay.expandQuantizations,
    () => toggled.value.clear()
  )

  // Only resolve repository IDs already known to the cache, and only when
  // the user enabled online variants. Never transmit a local filesystem path.
  const queue: string[] = []
  let active = 0
  async function drain() {
    while (active < 2 && queue.length && !controller.signal.aborted) {
      const id = queue.shift()!
      if (!allowLookup.value) {
        fetching.value.delete(id)
        continue
      }
      active++
      void api<Variants>(
        '/api/hub/gguf-variants?repo_id=' + encodeURIComponent(id),
        undefined,
        'GET',
        undefined,
        controller.signal
      )
        .then((value) => {
          variants.value.set(id, value)
          failures.value.delete(id)
        })
        .catch((e) => {
          if (!controller.signal.aborted) failures.value.set(id, humanError(e))
        })
        .finally(() => {
          fetching.value.delete(id)
          active--
          void drain()
        })
    }
  }
  function resolve(repo?: string, retry = false) {
    if (
      !allowLookup.value ||
      !repo ||
      repoId(repo) !== repo ||
      fetching.value.has(repo) ||
      variants.value.has(repo) ||
      (failures.value.has(repo) && !retry)
    )
      return
    queue.push(repo)
    fetching.value.add(repo)
    void drain()
  }
  const observer = new IntersectionObserver(
    (records) => {
      for (const record of records) {
        if (!record.isIntersecting) continue
        resolve((record.target as HTMLElement).dataset.repo)
        observer.unobserve(record.target)
      }
    },
    { rootMargin: '150px' }
  )
  const vCatalog = {
    mounted(el: HTMLElement) {
      if (el.dataset.repo) observer.observe(el)
    },
    updated(el: HTMLElement, binding: { value?: string; oldValue?: string }) {
      if (binding.value && binding.oldValue !== binding.value) observer.observe(el)
    },
    unmounted(el: HTMLElement) {
      observer.unobserve(el)
    },
  }
  onBeforeUnmount(() => {
    observer.disconnect()
    controller.abort()
  })
  const groups = computed(() => {
    const all = [
      { key: 'local', label: '本地模型' },
      ...chat.models.providers.map((p) => ({ key: p.id, label: p.display_name })),
    ]
    return all
      .filter((g) => (!provider.value || g.key === provider.value) && (!liveOnly.value || g.key === 'local'))
      .map((g) => {
        const rows = new Map<string, Bucket>()
        for (const m of chat.models.choices) {
          if ((m.provider?.id || 'local') !== g.key || (liveOnly.value && !m.loaded)) continue
          const group = family(m)
          const key = group ? 'group/' + group : 'model/' + m.id
          if (!rows.has(key))
            rows.set(key, {
              key,
              repo: (group && m.repo) || undefined,
              title: m.repo || shortName(group),
              items: [],
              versions: false,
            })
          rows.get(key)!.items.push(m)
        }
        const buckets: Bucket[] = []
        const models: Model[] = []
        for (const b of rows.values()) {
          const repo = b.repo
          if (allowLookup.value && repo) {
            const cached = new Set(b.items.map((m) => m.quant?.toLowerCase()))
            for (const v of variants.value.get(repo)?.variants || []) {
              if (
                !v.quant ||
                cached.has(v.quant.toLowerCase()) ||
                v.cleanable ||
                v.downloaded ||
                (chatDisplay.fitOnly && !fitsQuant(chat.models.capacity?.total, v))
              )
                continue
              b.items.push({
                id: repo,
                repo,
                name: shortName(repo),
                format: 'gguf',
                isGGUF: true,
                quant: v.quant,
                downloadSize: v.download_size_bytes || v.size_bytes || 0,
              })
            }
          }
          b.versions = b.items.length > 1
          if (filter.value)
            b.items = b.items.filter((m) =>
              [m.name, m.id, m.repo, m.quant, m.format, m.engine, m.provider?.display_name]
                .join(' ')
                .toLowerCase()
                .includes(filter.value)
            )
          if (!b.items.length) continue
          buckets.push(b)
          models.push(...b.items)
        }
        return { ...g, buckets, models }
      })
  })
  return { groups, hasResident, liveOnly, allowLookup, vCatalog, opened, toggle, resolve, fetching, failures }
}
