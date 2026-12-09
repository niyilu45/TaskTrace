import {tasksRead, type Task} from '@/client/generated'
export const MAX_TASK_DEPTH = 5
export const TASK_DEPTH_MESSAGE = '任务最多支持 5 级（顶层任务为第 1 级，项目不计入），无法继续添加子任务。'
export async function taskHierarchySpan(taskId: number, kind: 'parenttask' | 'subtask' = 'parenttask') {
	const cache = new Map<number, Promise<Task>>()
	async function walk(id: number, level: number): Promise<number> {
		if (level >= MAX_TASK_DEPTH) return 1
		if (!cache.has(id)) cache.set(id, tasksRead({path: {task: id}}).then(result => result.data))
		const task = await cache.get(id)!
		let span = 1
		for (const related of task.related_tasks?.[kind] || []) {
			if (!related.id) continue
			span = Math.max(span, 1 + await walk(related.id, level + 1))
			if (span >= MAX_TASK_DEPTH - level + 1) break
		}
		return span
	}
	return walk(taskId, 1)
}


// getRandomValues also works when this frontend is served from an HTTP origin.
export function createSubtaskRequestKey() {
	const bytes = crypto.getRandomValues(new Uint8Array(16))
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
	return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}
