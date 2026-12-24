import { categoryOf, type Category } from '@/lib/tasks'

export type UsageGroup = { extension: string; files: number; bytes: number; allocated: number }
export type UsageReport = {
  directory: string; groups: UsageGroup[]; largest: { name: string; bytes: number; allocated: number }[]
  skipped: number; links: number; partial: boolean
}

export function summarizeUsage(groups: UsageGroup[]) {
  let allocated = 0, bytes = 0, files = 0
  const rows = new Map<Category, { category: Category; files: number; allocated: number }>()
  for (const group of groups) {
    const category = categoryOf(`file${group.extension}`)
    const row = rows.get(category) ?? { category, allocated: 0, files: 0 }
    row.files += group.files
    row.allocated += group.allocated
    rows.set(category, row)
    allocated += group.allocated
    files += group.files
    bytes += group.bytes
  }
  return { allocated, bytes, files, rows: [...rows.values()].sort((a, b) => b.allocated - a.allocated).map(row =>
    ({ ...row, percent: allocated ? row.allocated * 100 / allocated : 0 })) }
}
