export type Quote = { id: string; text: string; comment: string }
export const quoteCount = 12,
  quoteSize = 12000,
  quoteComments = 2000
export function blockquote(raw: string) {
  return raw
    .trim()
    .split(/\r\n?|\n/)
    .map((line) => '> ' + line)
    .join('\n')
}
// Materialize a quote only when previewing, queueing or sending the message.
// Keeping plain Markdown in the wire format makes edits, exports, and forks
// independent of references to another message or side conversation.
export function quoteMessage(draft: string, quotes: Quote[]) {
  if (!quotes.length) return draft
  return [...quotes.map((q) => [blockquote(q.text), q.comment.trim()].filter(Boolean).join('\n\n')), draft]
    .filter(Boolean)
    .join('\n\n')
}
