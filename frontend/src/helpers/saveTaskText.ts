import {patchTasksRead, tasksRead} from '@/client/generated'
import {mergeOutstandingNote} from '@/helpers/mergeOutstandingNote'
import {taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from '@/helpers/taskSave'
import {publishTasktraceTaskChanges} from '@/helpers/tasktraceTaskEvents'
import {undoGroupHeaders} from '@/helpers/tasktraceUndo'
import type {ITask} from '@/modelTypes/ITask'

// Note comparison intentionally ignores editor styling and image attributes.
// Task descriptions can use those for formatting. If any are present, show
// the two versions rather than silently overwriting a formatting-only edit.
function canMergeDescription(html: string) {
	const template = document.createElement('template')
	template.innerHTML = html
	return Array.from(template.content.querySelectorAll('*')).every(element =>
		!element.attributes.length || (element.tagName === 'IMG' && element.attributes.length === 1 && !!element.getAttribute('src')),
	)
}

// Test exactly the version the user edited, not a new snapshot fetched at save
// time. A successful write must never replace unrelated fields on the open card.
export async function saveTaskText(
	task: Pick<ITask, 'id' | 'projectId'>,
	field: 'title' | 'description',
	base: string,
	input: string,
	parentId?: number,
) {
	const {id, projectId} = task
	const path = '/' + field
	const headers = undoGroupHeaders()
	const finish = (value: string, conflict = false) => {
		publishTasktraceTaskChanges([{task_id: id, project_id: projectId, related_task_id: parentId}])
		return {value, conflict}
	}
	let expected = base, proposed = input
	for (let attempt = 0; ; attempt++) {
		try {
			const {data} = await withTaskSaveDeadline(signal => patchTasksRead({
				path: {task: id}, headers, signal,
				body: [
					{op: 'test', path, value: expected},
					{op: 'replace', path, value: proposed},
				],
			}))
			return finish(data[field] ?? proposed)
		} catch (cause) {
			const status = taskSaveStatus(cause)
			const retryable = transientTaskSaveFailure(cause)
			if (!retryable && status !== 409 && status !== 412 && status !== 422) throw cause
			// A response may have been lost after commit. Check first, even for
			// a second attempt that got a stale-version error.
			const {data} = await withTaskSaveDeadline(signal => tasksRead({path: {task: id}, signal}))
			const current = data[field]
			if (current === undefined) throw cause
			if (current === proposed || current === input) return finish(current)
			if (current === expected) {
				if (retryable && !attempt) continue
				throw cause
			}
			if (field === 'description' && [base, input, current].every(canMergeDescription)) {
				// Always merge against the original edit. Reapplying a merged
				// draft to newer text could resurrect a paragraph since removed.
				const merged = mergeOutstandingNote(base, input, current)
				if (merged === current) return finish(current)
				if (merged !== undefined && !attempt) {
					expected = current
					proposed = merged
					continue
				}
			}
			return finish(current, true)
		}
	}
}
