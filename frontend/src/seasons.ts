export const seasonPacks = {
  cedar: { name: '雪松', light: '#156850', dark: '#7ee2bf', sky: '#13463c', glow: '#ffbd73' },
  embers: { name: '炉火', light: '#963e31', dark: '#f7ad85', sky: '#692e32', glow: '#ffce78' },
  glacier: { name: '冰川', light: '#116289', dark: '#88dafd', sky: '#195271', glow: '#a3efff' },
  night: { name: '极夜', light: '#594788', dark: '#c2baff', sky: '#282855', glow: '#97fbcb' },
} as const
export type Season = keyof typeof seasonPacks
export function packFor(pack: Season | 'auto', today: Date): Season | undefined {
  if (pack !== 'auto') return pack
  const month = today.getMonth() + 1
  if (month === 12 || (month === 1 && today.getDate() <= 6)) return 'cedar'
  if (month === 1 || month === 2) return 'glacier'
}
export function festivalGreeting(pack: Season, today: Date) {
  if (today.getMonth() === 0 && today.getDate() <= 6) return '新年快乐'
  if (pack === 'cedar' || pack === 'embers') return '节日快乐'
  return '冬日好'
}
