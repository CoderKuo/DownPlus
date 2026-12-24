import type { Task } from '@/types/task'

export function localDayKey(date: Date): string {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
}

export function scheduledForDay(tasks: Task[], day: string): Task[] {
  return tasks.filter(task => task.status === 'scheduled' && Number.isFinite(task.startAt) && localDayKey(new Date(task.startAt!)) === day)
    .sort((a, b) => a.startAt! - b.startAt!)
}
