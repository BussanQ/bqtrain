import DOMPurify from 'dompurify'

// Only read an inert DOM. Pasted markup never becomes live page content,
// and references to remote images, form controls and styles are discarded.
export function pastedMarkdown(html: string) {
  if (!html.trim() || html.length > 2 * 1024 * 1024) return ''
  const root = DOMPurify.sanitize(html, {
    RETURN_DOM_FRAGMENT: true,
    ALLOWED_TAGS: [
      'div',
      'span',
      'p',
      'br',
      'b',
      'strong',
      'i',
      'em',
      's',
      'del',
      'a',
      'pre',
      'code',
      'ol',
      'ul',
      'li',
      'blockquote',
      'hr',
      'table',
      'thead',
      'tbody',
      'td',
      'tr',
      'th',
      'h1',
      'h2',
      'h3',
      'h4',
      'h5',
      'h6',
    ],
    ALLOWED_ATTR: ['href'],
    ALLOW_DATA_ATTR: false,
    ALLOW_ARIA_ATTR: false,
  })
  function node(n: Node, depth = 0): string {
    if (depth > 36) return n.textContent || ''
    if (n.nodeType === Node.TEXT_NODE) return (n.textContent || '').replace(/\s+/g, ' ')
    if (!(n instanceof Element)) return ''
    const tag = n.tagName.toLowerCase()
    if (tag === 'pre') {
      const body = n.textContent || ''
      const longest = Math.max(2, ...Array.from(body.matchAll(/`+/g), (x) => x[0].length).slice(0, 4096))
      const fence = '`'.repeat(longest + 1)
      return '\n\n' + fence + '\n' + body.trimEnd() + '\n' + fence + '\n\n'
    }
    if (tag === 'table') {
      const rows = Array.from(n.querySelectorAll('tr'))
        .filter((row) => row.closest('table') === n)
        .map((row) =>
          Array.from(row.children, (cell) =>
            node(cell, depth + 1)
              .trim()
              .replace(/\|/g, '\\|')
              .replace(/\n+/g, ' ')
          )
        )
      const size = rows.reduce((max, row) => Math.max(max, row.length), 0)
      if (!size || size > 128 || rows.length * size > 20000) return n.textContent || ''
      const line = (cells: string[]) =>
        '| ' + Array.from({ length: size }, (_, i) => cells[i] || '').join(' | ') + ' |'
      return (
        '\n\n' + [line(rows[0]), line(Array(size).fill('---')), ...rows.slice(1).map(line)].join('\n') + '\n\n'
      )
    }
    const content = Array.from(n.childNodes, (item) => node(item, depth + 1)).join('')
    const inner = content.trim()
    if (tag === 'br') return '\n'
    if (tag === 'hr') return '\n\n---\n\n'
    if (!inner) return content
    if (tag === 'b' || tag === 'strong') return '**' + inner + '**'
    if (tag === 'em' || tag === 'i') return '*' + inner + '*'
    if (tag === 'del' || tag === 's') return '~~' + inner + '~~'
    if (tag === 'code') return inner.includes('`') ? '`` ' + inner + ' ``' : '`' + inner + '`'
    if (tag === 'a') {
      try {
        const url = new URL(n.getAttribute('href') || '')
        if ((url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password) {
          return (
            '[' + inner.replace(/]/g, '\\]') + '](' + url.href.replace(/\(/g, '%28').replace(/\)/g, '%29') + ')'
          )
        }
      } catch {}
      return inner
    }
    if (/^h[1-6]$/.test(tag)) return '\n\n' + '#'.repeat(Number(tag[1])) + ' ' + inner + '\n\n'
    if (tag === 'blockquote')
      return (
        '\n\n' +
        inner
          .split('\n')
          .map((line) => '> ' + line)
          .join('\n') +
        '\n\n'
      )
    if (tag === 'li') {
      const number = n.parentElement?.tagName === 'OL' ? Array.from(n.parentElement.children).indexOf(n) + 1 : 0
      return (number ? number + '. ' : '- ') + inner.replace(/\n/g, '\n  ') + '\n'
    }
    if (['div', 'p', 'ul', 'ol'].includes(tag)) return '\n\n' + inner + '\n\n'
    return content
  }
  if (!root) return ''
  const result = Array.from(root.childNodes, (item) => node(item))
    .join('')
    .replace(/\n{3,}/g, '\n\n')
    .trim()
  return result.length <= 4 * 1024 * 1024 ? result : ''
}
