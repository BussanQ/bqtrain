export type DeviceShare = { id: number; weight?: number }
export type DeviceCommand =
  { select: number } | { move: number; offset: number } | { id: number; weight: number } | { reset: true }
export function readDeviceLayout(devices: string, ratios: string) {
  const parse = (values: string) =>
    values.trim()
      ? values
          .trim()
          .split(/[,，\s]+/)
          .map((n) => (n ? Number(n) : NaN))
      : []
  const ids = parse(devices),
    weights = parse(ratios)
  if (ids.some((id) => !Number.isSafeInteger(id) || id < 0) || new Set(ids).size !== ids.length) return
  if (
    weights.length &&
    (ids.length < 2 || weights.length !== ids.length || weights.some((v) => !Number.isFinite(v) || v < 0))
  )
    return
  return ids.map((id, i): DeviceShare => ({ id, weight: weights[i] }))
}

export function updateDeviceLayout(previous: DeviceShare[], command: DeviceCommand) {
  const rows = previous.map((row) => ({ ...row }))
  if ('select' in command) {
    const i = rows.findIndex((row) => row.id === command.select)
    if (i === -1) rows.push({ id: command.select, weight: rows[0]?.weight == null ? undefined : 1 })
    else rows.splice(i, 1)
  } else if ('move' in command) {
    const i = rows.findIndex((row) => row.id === command.move),
      target = i + command.offset
    if (i >= 0 && target >= 0 && target < rows.length) rows.splice(target, 0, ...rows.splice(i, 1))
  } else if ('reset' in command) rows.forEach((row) => (row.weight = undefined))
  else if (Number.isFinite(command.weight) && command.weight >= 0 && rows.some((row) => row.id === command.id)) {
    for (const row of rows) row.weight = row.id === command.id ? command.weight : (row.weight ?? 1)
  }
  return {
    ids: rows.map((row) => row.id).join(', '),
    shares: rows.length >= 2 && rows[0].weight != null ? rows.map((row) => row.weight).join(', ') : '',
  }
}
