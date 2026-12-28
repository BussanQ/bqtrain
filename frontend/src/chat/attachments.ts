import { api, upload } from '../api'
import { bytes, newID, type Attachment, type Part } from './protocol'

export function dataURL(blob: Blob) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(reader.error || new Error('无法读取文件'))
    reader.readAsDataURL(blob)
  })
}

export const onlyBase64 = (url: string) => url.slice(url.indexOf(',') + 1)

export async function readAttachment(file: File, codeEnabled: boolean): Promise<Attachment> {
  if (file.size === 0) throw new Error(file.name + ' 是空文件。')
  const mime = file.type.split(';')[0]
  const limit = mime.startsWith('video/') ? 64 : 24
  if (file.size > limit * 1024 ** 2)
    throw new Error(file.name + ' 超过单个对话附件 ' + limit + ' MB 上限，可改用知识库。')
  const content: Part[] = []
  let original: Attachment['original']
  if (['image/png', 'image/jpeg', 'image/webp', 'image/gif'].includes(mime)) {
    content.push({ type: 'image', image: await dataURL(file) })
  } else if (mime.startsWith('audio/')) {
    content.push({ type: 'audio', audio: { data: onlyBase64(await dataURL(file)), format: mime.split('/')[1] } })
  } else if (mime.startsWith('video/')) {
    content.push({ type: 'file', mimeType: mime, data: onlyBase64(await dataURL(file)) })
  } else {
    const form = new FormData()
    form.set('file', file)
    form.set('page_numbers', 'true')
    if (/\.pdf$/i.test(file.name)) form.set('ocr', 'auto')
    let text: string
    if (
      mime.startsWith('text/') ||
      /\.(md|txt|ts|tsx|jsonl?|py|js|rs|go|vue|css|java|toml|ya?ml|xml|sql|csv|log)$/i.test(file.name)
    ) {
      text = await file.text()
    } else {
      const value = await upload<{ text: string; truncated: boolean }>('/api/rag/extract-text', form)
      if (value.truncated) throw new Error(file.name + ' 内容过长，请加入知识库后再提问。')
      text = value.text
    }
    if (!text.trim()) throw new Error('未能从 ' + file.name + ' 中提取文本。')
    if (text.length > 500_000) throw new Error('文本过长，请加入知识库后再提问。')
    content.push({
      type: 'text',
      text: '<pasted_text name=' + JSON.stringify(file.name) + '>\n' + text + '\n</pasted_text>',
    })
  }
  if (codeEnabled) {
    const body = new FormData()
    body.set('file', file)
    original = await api('/api/chat/attachment-originals', body)
  }
  return {
    id: newID(),
    type: content[0].type === 'image' ? 'image' : content[0].type === 'text' ? 'document' : 'file',
    name: file.name,
    contentType: mime || 'application/octet-stream',
    status: { type: 'complete' },
    content,
    original,
  }
}

export function attachmentDescription(file: Attachment) {
  if (file.original?.sizeBytes) return bytes(file.original.sizeBytes)
  const p = file.content?.[0]
  if (p?.type === 'text') return p.text.length.toLocaleString() + ' 字符'
  return file.contentType?.split('/')[1]?.toUpperCase() || '附件'
}

export function attachmentURL(file: Attachment) {
  const p = file.content?.[0]
  if (p?.type === 'image' && /^data:image\/(png|jpeg|gif|webp);/i.test(p.image)) return p.image
  if (p?.type === 'audio' && p.audio?.data) return 'data:audio/' + p.audio.format + ';base64,' + p.audio.data
  if (p?.type === 'file' && /^video\/[\w.+-]+$/.test(p.mimeType))
    return 'data:' + p.mimeType + ';base64,' + onlyBase64(p.data)
  return ''
}
