import { reactive } from 'vue'
import { confirmAction } from '../api'
import { useModels } from '../chat/models'
import { modelKey, type Model } from '../chat/protocol'
import type { Recipe } from './recipe'

// A file path in an imported recipe is never sufficient to open a new
// weight. Resolve it against this workspace's inventory and use the same
// confirmation, memory and runtime workflow as a model picked in Chat.
export function useRecipeLaunch() {
  const local = reactive(useModels())
  function locate(name: string, q?: string) {
    return local.local.find((m) => (m.id === name || m.servedAs === name) && (!q || m.quant === q))
  }
  async function prepare(recipe: Recipe) {
    const aliases = new Set(
      recipe.columns
        .filter((c) => c.column_type !== 'image' && c.column_type !== 'embedding')
        .map((c) => c.model_alias)
        .filter(Boolean)
    )
    const configs = recipe.model_configs.filter(
      (item) =>
        aliases.has(item.alias) &&
        item.model !== 'local' &&
        recipe.model_providers.some((p) => p.name === item.provider && p.is_local === true)
    )
    if (!configs.length) return true
    await local.refresh()
    if (local.error && !local.local.length) throw new Error(local.error)
    const missing = new Map<string, Model>()
    for (const cfg of configs) {
      const model = locate(cfg.model, cfg.gguf_variant)
      if (!model) throw new Error('请在“模型与工具”中重新选择本机可用的模型 · ' + cfg.model)
      if (!model.loaded) missing.set(modelKey(model), model)
    }
    if (!missing.size) return true
    const labels = Array.from(missing.values()).map((m) => m.name + (m.quant ? ' · ' + m.quant : ''))
    if (
      !(await confirmAction(
        '配方需要加载以下本机模型，将保留其他正在使用的模型。\n' + labels.join('\n'),
        '加载配方模型？'
      ))
    )
      return false
    for (const model of missing.values()) {
      if (!(await local.load(model, true))) return false
    }
    return true
  }
  return { local, locate, prepare }
}
