// The Go reader normalizes CSV and column-oriented JSON before the
// snapshot is published. Never apply an option to unrelated file types.
export function datasetBody(file: File, delimiter: string, columnJSON: boolean) {
  const data = new FormData()
  data.set('file', file)
  if (columnJSON && /\.json$/i.test(file.name)) data.set('json_columns', 'true')
  if (/\.csv$/i.test(file.name)) data.set('csv_delimiter', delimiter === ';' ? ';' : ',')
  return data
}
