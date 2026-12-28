// Pure formatters also run in the training history and import readers.
// The UI provides a reactive options reader after the account is known.
type ClockOptions = { locale: string; zone: string; cycle: 'system' | '12' | '24'; fahrenheit: boolean }
let read: () => ClockOptions = () => ({ locale: 'zh-CN', zone: '', cycle: 'system', fahrenheit: false })
export function configureDisplay(reader: typeof read) {
  read = reader
}
const formats = new Map<string, Intl.DateTimeFormat>()
const system12 = !!new Intl.DateTimeFormat(undefined, { hour: 'numeric' }).resolvedOptions().hour12
const clockFields = { hour: '2-digit', minute: '2-digit' } as const
const dateFields = { year: 'numeric', month: '2-digit', day: '2-digit' } as const
export function formattedDate(
  value: string | number | Date,
  options: Intl.DateTimeFormatOptions = { ...dateFields, ...clockFields }
) {
  const d = value instanceof Date ? value : new Date(value)
  if (!Number.isFinite(d.getTime())) return '—'
  const { locale, zone, cycle } = read()
  const prefs: Intl.DateTimeFormatOptions = { ...options, timeZone: zone || undefined }
  if (options.hour || options.timeStyle)
    prefs.hourCycle = cycle === '12' || (cycle === 'system' && system12) ? 'h12' : 'h23'
  const key = locale + '|' + JSON.stringify(prefs)
  let f = formats.get(key)
  if (!f) {
    if (formats.size >= 96) formats.clear()
    f = new Intl.DateTimeFormat(locale, prefs)
    formats.set(key, f)
  }
  return f.format(d)
}
export const dayOnly = (value: string | number | Date) => formattedDate(value, dateFields)
export const clockOnly = (value: string | number | Date, seconds = false) =>
  formattedDate(value, { ...clockFields, second: seconds ? '2-digit' : undefined })
export function temperature(celsius: number, digits = 1) {
  if (!Number.isFinite(celsius)) return '—'
  return read().fahrenheit ? (celsius * 1.8 + 32).toFixed(digits) + ' °F' : celsius.toFixed(digits) + ' °C'
}
export function displayZone() {
  return read().zone || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
}
