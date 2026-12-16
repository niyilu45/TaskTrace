import {patchTasksRead, tasksRead, type JsonPatchOp, type Task} from '@/client/generated'
import {parseDateOrNull} from './parseDateOrNull'
import {periodToSeconds} from './time/period'
import {invalidateCachedTask} from './taskCache'
import {taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from './taskSave'
import {undoGroupHeaders} from './tasktraceUndo'
import type {ITask} from '@/modelTypes/ITask'

export type DateKey = 'start_date' | 'due_date' | 'end_date'
type FieldKey = DateKey | 'repeat_mode' | 'repeat_after' | 'hex_color' | 'priority' | 'is_favorite' | 'project_id'
export type TaskFields = Partial<Record<FieldKey, string | number | boolean | null>>

export function repeatSeconds(repeat: ITask['repeatAfter']) {
	return typeof repeat === 'number' ? repeat : repeat?.amount ? periodToSeconds(repeat.amount, repeat.type) : 0
}

function normalized(key: FieldKey, value: TaskFields[FieldKey]) {
	if (key.endsWith('_date')) {
		const time = parseDateOrNull(typeof value === 'string' ? value : null)
		// Task readback from SQLite has whole-second precision.
		return time ? Math.floor(time.getTime() / 1000) : null
	}
	if (key === 'hex_color' && typeof value === 'string') return value.toLowerCase()
	return value
}

// Keep the editor's baseline separate from the exact JSON representation used
// by the API. A date shown in UTC can be returned in the local time zone.
export async function saveTaskFields(id: number, original: TaskFields, changes: TaskFields, fillEndDate = false) {
	const keys = (fields: TaskFields) => Object.keys(fields) as FieldKey[]
	const edited = keys(changes)
	const matches = (task: Task, fields: TaskFields) => keys(fields).every(key => normalized(key, task[key]) === normalized(key, fields[key]))
	const read = () => withTaskSaveDeadline(async signal => (await tasksRead({path: {task: id}, signal})).data)
	const headers = undoGroupHeaders()
	let latest = await read()
	for (let attempt = 0; ; attempt++) {
		if (matches(latest, changes)) return {data: latest, conflict: false}
		if (!matches(latest, original) || attempt >= 2) return {data: latest, conflict: true}

		const checked = new Set(keys(original))
		const next = {...changes}
		// Only infer an end when setting a start/due date. Never undo an explicit
		// clear or overwrite an end which has since been chosen in another window.
		if (fillEndDate && !normalized('end_date', latest.end_date) && !edited.includes('end_date')) {
			const start = edited.includes('start_date') ? next.start_date : latest.start_date
			const due = edited.includes('due_date') ? next.due_date : latest.due_date
			if (normalized('start_date', start) && normalized('due_date', due)) {
				checked.add('start_date').add('due_date').add('end_date')
				next.end_date = due
			}
		}
		const body: JsonPatchOp[] = Array.from(checked, key => ({op: 'test', path: '/' + key, value: latest[key]}))
		for (const key of keys(next)) {
			if (normalized(key, next[key]) !== normalized(key, latest[key])) {
				body.push({op: 'replace', path: '/' + key, value: next[key]})
			}
		}
		try {
			const {data} = await withTaskSaveDeadline(signal => patchTasksRead({path: {task: id}, body, headers, signal}))
			invalidateCachedTask(id)
			return {data, conflict: false}
		} catch (cause) {
			const status = taskSaveStatus(cause)
			const stale = status === 409 || status === 412 || status === 422
			if (!stale && !transientTaskSaveFailure(cause)) throw cause
			const previous = latest
			latest = await read()
			invalidateCachedTask(id)
			if (stale && Array.from(checked).every(key => latest[key] === previous[key])) throw cause
		}
	}
}
