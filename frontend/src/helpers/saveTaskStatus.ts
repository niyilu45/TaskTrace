import {patchTasksRead, tasksRead, type JsonPatchOp, type Task} from '@/client/generated'
import {objectToCamelCase} from './case'
import {parseDateOrNull} from './parseDateOrNull'
import {repeatSeconds} from './saveTaskFields'
import {taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from './taskSave'
import {publishTasktraceTaskChanges} from './tasktraceTaskEvents'
import {undoGroupHeaders} from './tasktraceUndo'
import type {ITask} from '@/modelTypes/ITask'
import TaskModel from '@/models/task'
import {TASK_REPEAT_MODES} from '@/types/IRepeatMode'
import {TASK_STATUSES, isTaskStatus, type TaskStatus} from '@/types/ITaskStatus'

type Row = Pick<ITask, 'id' | 'projectId' | 'status' | 'done' | 'doneAt' | 'repeatAfter' | 'repeatMode'>

export function isRepeatingTask(task: Row) {
	return task.repeatMode === TASK_REPEAT_MODES.REPEAT_MODE_MONTH || repeatSeconds(task.repeatAfter) > 0
}

function second(value: Date | string | null | undefined) {
	return Math.floor((parseDateOrNull(value)?.getTime() || 0) / 1000)
}

export async function saveTaskStatus(task: Row, status: TaskStatus, options: {undo?: boolean, parentId?: number} = {}) {
	const {id, projectId, doneAt} = task
	const expected = task.status || (task.done ? TASK_STATUSES.DONE : TASK_STATUSES.TODO)
	const repeating = status === TASK_STATUSES.DONE && isRepeatingTask(task)
	const read = () => withTaskSaveDeadline(async signal => (await tasksRead({path: {task: id}, signal})).data)
	const finish = (data: Task, conflict: boolean, committed = false) => {
		if (!isTaskStatus(data.status)) throw new Error('服务未返回任务状态，请刷新后核对。')
		const fields = {status: data.status, done: data.status === TASK_STATUSES.DONE, doneAt: parseDateOrNull(data.done_at)}
		const rescheduled = status === TASK_STATUSES.DONE && !fields.done && (repeating || !!data.repeat_after || data.repeat_mode === TASK_REPEAT_MODES.REPEAT_MODE_MONTH)
		if (rescheduled) {
			const next = new TaskModel(objectToCamelCase({...data, reminders: data.reminders ?? []}))
			Object.assign(fields, {startDate: next.startDate, dueDate: next.dueDate, endDate: next.endDate, reminders: next.reminders})
		}
		publishTasktraceTaskChanges([{task_id: id, project_id: projectId, related_task_id: options.parentId}])
		return {fields, conflict, rescheduled, committed}
	}

	const body: JsonPatchOp[] = [{op: 'test', path: '/status', value: expected}]
	// Recurrence can return to the same status after completion. Compare the
	// occurrence too, using the API's exact timestamp after the SQLite roundtrip.
	if (repeating || options.undo) {
		const latest = await read()
		const same = latest.status === expected && second(latest.done_at) === second(doneAt)
		if (!same || (options.undo && (latest.repeat_mode !== task.repeatMode || latest.repeat_after !== repeatSeconds(task.repeatAfter)))) {
			return finish(latest, latest.status !== status)
		}
		body.push({op: 'test', path: '/done_at', value: latest.done_at})
		if (options.undo) {
			body.push({op: 'test', path: '/repeat_mode', value: latest.repeat_mode}, {op: 'test', path: '/repeat_after', value: latest.repeat_after})
		}
	}
	body.push({op: 'replace', path: '/status', value: status})
	try {
		const {data} = await withTaskSaveDeadline(signal => patchTasksRead({path: {task: id}, body, signal, headers: undoGroupHeaders()}))
		return finish(data, false, true)
	} catch (cause) {
		const http = taskSaveStatus(cause)
		if (http !== 409 && http !== 412 && http !== 422 && !transientTaskSaveFailure(cause)) throw cause
		const latest = await read()
		// A timeout may hide a successful write. Never complete a second
		// occurrence, nor offer to undo another client's matching change.
		return finish(latest, latest.status !== status)
	}
}
