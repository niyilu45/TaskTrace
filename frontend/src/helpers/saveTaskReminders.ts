import {patchTasksRead, tasksRead, type TaskReminder} from '@/client/generated'
import {taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from '@/helpers/taskSave'
import {repeatRuleKey} from '@/helpers/reminderRepeat'
import {instantKey} from '@/helpers/time/outstandingTime'
import {undoGroupHeaders} from '@/helpers/tasktraceUndo'
import type {ITaskReminder} from '@/modelTypes/ITaskReminder'
import TaskReminderModel, {reminderStamp} from '@/models/taskReminder'

function serialize(value: ITaskReminder): TaskReminder {
	return {
		relative_to: value.relativeTo || '',
		relative_period: value.relativePeriod || 0,
		repeat_rule: value.repeatRule || '',
		reminder: reminderStamp(value.reminder),
	}
}

function toModel(value: TaskReminder) {
	return new TaskReminderModel({
		reminder: value.reminder,
		relativeTo: (value.relative_to || null) as ITaskReminder['relativeTo'],
		relativePeriod: value.relative_period ?? 0,
		repeatRule: value.repeat_rule || '',
	})
}

// Relative reminders are recalculated when the due/start/end date changes.
function key(value: TaskReminder) {
	return JSON.stringify([value.relative_to || '', value.relative_period || 0, repeatRuleKey(value.repeat_rule),
		value.relative_to || !value.reminder ? null : instantKey(value.reminder)])
}

// The editor emits the entire list for each single addition, edit or removal.
// The API has no reminder IDs, so match by value and leave unrelated rows intact.
function difference(before: TaskReminder[], after: TaskReminder[]) {
	const removed = [...before]
	const added: TaskReminder[] = []
	for (const value of after) {
		const index = removed.findIndex(item => key(item) === key(value))
		if (index === -1) added.push(value)
		else removed.splice(index, 1)
	}
	return {removed, added}
}

export async function saveTaskReminders(id: number, before: ITaskReminder[], after: ITaskReminder[]) {
	const original = before.map(serialize)
	const {removed, added} = difference(original, after.map(serialize))
	const headers = undoGroupHeaders()
	const read = () => withTaskSaveDeadline(async signal => (await tasksRead({path: {task: id}, signal})).data.reminders ?? null)
	let raw = await read()
	for (let attempt = 0; ; attempt++) {
		const current = raw ?? []
		const result = (error = '') => ({reminders: current.map(toModel), error})
		const oldIndex = removed.length ? current.findIndex(value => key(value) === key(removed[0])) : -1
		const alreadyAdded = added.length > 0 && current.some(value => key(value) === key(added[0]))
		if (removed.length > 1 || added.length > 1) return result('一次只能修改一条提醒，请核对最新提醒后重试。')
		if (removed.length) {
			const count = (items: TaskReminder[]) => items.filter(item => key(item) === key(removed[0])).length
			if (count(current) && count(current) !== count(original)) return result('相同提醒的数量已改变，请核对后重试。')
		}
		if (removed.length && oldIndex < 0) {
			if (alreadyAdded || (!added.length && !difference(original, current).added.length)) return result()
			return result('该提醒已在其他地方修改或删除，请核对最新提醒后重试。')
		}
		if (oldIndex < 0 && (!added.length || alreadyAdded)) return result()
		if (attempt >= 2) return result('提醒尚未保存，请核对最新提醒后重试。')

		const next = [...current]
		next.splice(oldIndex < 0 ? next.length : oldIndex, removed.length, ...(alreadyAdded ? [] : added))
		try {
			// Test the original response, including null, not a re-serialized model.
			const response = await withTaskSaveDeadline(signal => patchTasksRead({
				path: {task: id}, headers, signal,
				body: [
					{op: 'test', path: '/reminders', value: raw},
					{op: 'replace', path: '/reminders', value: next},
				],
			}))
			return {reminders: (response.data.reminders ?? []).map(toModel), error: ''}
		} catch (cause) {
			const status = taskSaveStatus(cause)
			const stale = status === 409 || status === 412 || status === 422
			if (!stale && !transientTaskSaveFailure(cause)) throw cause
			// A timed-out write may have succeeded. Re-read before retrying it.
			const latest = await read()
			if (stale && JSON.stringify(latest) === JSON.stringify(raw)) throw cause
			raw = latest
		}
	}
}
