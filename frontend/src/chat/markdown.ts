import { Marked } from 'marked'
import DOMPurify from 'dompurify'

export function escapeHTML(value: string) {
  return value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
}

// Avoid network access, custom URL handlers and active content from generated Markdown.
const parser = new Marked({
  async: false,
  breaks: true,
  gfm: true,
  renderer: {
    html: ({ text }) => escapeHTML(text),
    image: ({ href, text }) =>
      /^https?:\/\//i.test(href)
        ? '<a href="' + escapeHTML(href) + '">' + escapeHTML(text || '外部图片') + '</a>'
        : escapeHTML(text || '图片'),
    code: ({ lang, text }) => {
      const label = lang?.match(/^[\w+#.\-]+/)?.[0] || '代码'
      return (
        '<div class="snippet"><div class="code-head"><span>' +
        escapeHTML(label) +
        '</span><button type="button">复制代码</button></div><pre><code>' +
        escapeHTML(text) +
        '</code></pre></div>'
      )
    },
  },
})

export function renderMarkdown(value: string) {
  try {
    return DOMPurify.sanitize(parser.parse(value, { async: false }), {
      ALLOWED_TAGS: [
        'a',
        'b',
        'i',
        'em',
        'strong',
        'del',
        'p',
        'br',
        'pre',
        'code',
        'table',
        'thead',
        'tbody',
        'tr',
        'th',
        'td',
        'ol',
        'ul',
        'li',
        'h1',
        'h2',
        'h3',
        'h4',
        'h5',
        'h6',
        'hr',
        'blockquote',
        'div',
        'span',
        'button',
      ],
      ALLOWED_ATTR: ['href', 'title', 'class', 'start', 'type'],
      ALLOW_DATA_ATTR: false,
      ALLOWED_URI_REGEXP: /^https?:\/\//i,
    })
  } catch {
    return '<pre>' + escapeHTML(value) + '</pre>'
  }
}

export function pdfMarkdown(value: string) {
  return DOMPurify.sanitize(renderMarkdown(value), { FORBID_TAGS: ['button'], KEEP_CONTENT: true }).replace(
    /<div class="code-head">[\s\S]*?<\/div>/g,
    ''
  )
}
