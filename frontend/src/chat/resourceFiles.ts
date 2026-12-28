import type { FileTarget } from './resourceMenu'

const MiB = 1024 * 1024
const plainFile =
  /\.(txt|md|jsonl?|log|csv|tsv|js|ts|jsx|tsx|htm|html|svg|vue|xml|toml|ini|css|ya?ml|py|go|rs|sql|java|c|cpp|cs|sh|rb|tex|rst|srt|vtt)$/i
export const textFile = (f: FileTarget) =>
  plainFile.test(f.name) ||
  f.contentType?.startsWith('text/') ||
  !f.contentType ||
  /octet-stream/.test(f.contentType)
export const systemFile = (f: FileTarget) =>
  /\.(txt|md|log|jsonl?|pdf|png|jpe?g|gif|webp|bmp|avif|wav|mp3|m4a|flac|mp4|mov|webm)$/i.test(f.name)

// Link names are a suggestion only. Never propose executable or misleading
// names, URL parameters, invisible characters or platform device names.
export function linkName(url: string) {
  let name = new URL(url).pathname.split('/').pop() || 'download'
  try {
    name = decodeURIComponent(name)
  } catch {}
  name = Array.from(name.replace(/[\p{Cc}\p{Cf}<>:"/\\|?*]/gu, '_').replace(/^[.\s]+|[. \t]+$/g, ''))
    .slice(0, 64)
    .join('')
  if (!name || /^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)/i.test(name)) return 'download'
  if (
    !systemFile({ name, url }) &&
    !/\.(csv|zip|tar|gz|xz|7z|bz2|safetensors|gguf|parquet|arrow|bin)$/i.test(name)
  )
    name += '.download'
  return name
}

export async function readResource(file: FileTarget, request: (path: string) => Promise<Response>, maxMiB = 64) {
  const limit = maxMiB * MiB
  const oversized = () => new Error('此操作的文件大小超限，请另存为')
  if ((file.size || 0) > limit) throw oversized()
  const response = await request(file.url)
  if (!response.body) throw new Error('无法读取文件')
  if (Number(response.headers.get('Content-Length')) > limit) {
    await response.body.cancel()
    throw oversized()
  }
  const reader = response.body.getReader()
  const parts: BlobPart[] = []
  let size = 0
  try {
    while (true) {
      const { done, value } = await reader.read()
      if (done) break
      size += value.byteLength
      if (size > limit) {
        await reader.cancel()
        throw oversized()
      }
      parts.push(value)
    }
  } finally {
    reader.releaseLock()
  }
  const type = (file.contentType || response.headers.get('Content-Type') || 'application/octet-stream')
    .split(';')[0]
    .toLowerCase()
  return new File(parts, file.name, { type })
}
export async function readText(file: FileTarget, request: (path: string) => Promise<Response>, limit = 4) {
  const bytes = await (await readResource(file, request, limit)).arrayBuffer()
  let text: string
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
  } catch {
    throw new Error('请选择 UTF-8 文本文件')
  }
  if (text.includes('\0')) throw new Error('请选择 UTF-8 文本文件')
  return text
}
export function previewSource(file: FileTarget, source: string) {
  const kind = file.name.toLowerCase().split('.').pop() || ''
  if (['html', 'htm', 'svg', 'ts', 'tsx', 'js', 'jsx'].includes(kind)) return { source, kind }
  return {
    source:
      '<pre style="white-space:pre-wrap;overflow-wrap:anywhere;padding:16px">' +
      source.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;') +
      '</pre>',
    kind: 'html',
  }
}

// Same-origin object URLs must never contain active content. Interactive
// HTML and SVG previews are handled by the isolated browser instead.
export function tabBlob(file: File) {
  const type = /^(image\/(png|jpeg|webp|gif|avif|bmp)|audio\/(wav|mpeg|ogg|flac|mp4)|video\/(mp4|webm|ogg))$/.test(
    file.type
  )
    ? file.type
    : 'text/plain;charset=utf-8'
  return new Blob([file], { type })
}
