import {manualCompletion, effectiveCompletion} from './tasktraceCompletion'
import {undoGroupHeaders} from '@/helpers/tasktraceUndo'
import {taskCommentsList, taskCommentsCreate, taskCommentsUpdate, taskCommentsDelete, type TaskComment} from '@/client/generated'
import {repeatRuleKey} from './reminderRepeat'
import {instantKey} from './time/outstandingTime'
import {sortProgressNotes} from './progressNotes'
import {deduplicateHtmlImages} from './tasktraceImages'
import {isOutstandingComment, outstandingHeading, outstandingType, outstandingTypeAttribute} from './tasktraceCommentTypes'
import {TASKTRACE_DEFAULT_PRIORITY} from './tasktracePriority'
import {getToken} from './auth'
import {commentWriteHeaders, taskSaveProblem, taskSaveStatus, withTaskSaveDeadline, transientTaskSaveFailure, TaskSaveTimeoutError} from './taskSave'

export const sharedHeading = outstandingHeading
export type OutstandingItem = {
	id: string
	html: string
	note?: string
	done?: boolean
	priority?: number
	completion?: number
	completedAt?: string
	reminderAt?: string
	repeatRule?: string
}

const outstandingNoteSelector = 'aside[data-tasktrace-outstanding-note]'

// Keep saved order within each state; hidden completed items cannot leave gaps
// in the unfinished list. Sorting this view must not reorder shared task data.
export function numberOutstandingItems(items: ReadonlyArray<OutstandingItem>) {
	return [...items.filter(item => !item.done), ...items.filter(item => item.done)]
		.map((item, index) => ({item, number: index + 1}))
}

function outstandingContent(li: Element) {
	const clone = li.cloneNode(true) as Element
	// Older peers copied only the row's inner HTML. Like sync, consume all
	// direct state markers, using the last one for fields missing on the row.
	let legacy: Element | undefined
	for (const marker of clone.querySelectorAll(':scope > span[data-tasktrace-outstanding-state="true"]')) {
		legacy = marker
		marker.remove()
	}
	const status = li.hasAttribute('data-done') ? li : legacy
	const done = status?.getAttribute('data-done') === 'true'
	const completedAt = li.getAttribute('data-completed-at') ?? status?.getAttribute('data-completed-at')
	const schedule = li.hasAttribute('data-reminder') || li.hasAttribute('data-reminder-repeat') ? li : legacy
	const repeatRule = schedule?.getAttribute('data-reminder-repeat')
	let noteHtml = ''
	for (const note of clone.querySelectorAll(outstandingNoteSelector)) {
		// Once a note is detached its nested notes no longer belong to this row.
		if (note.closest('li') !== clone) continue
		noteHtml += note.innerHTML
		note.remove()
	}
	return {
		html: deduplicateHtmlImages(clone.innerHTML),
		...(noteHtml ? {note: deduplicateHtmlImages(noteHtml)} : {}),
		done,
		priority: priority(li.getAttribute('data-priority')),
		completion: manualCompletion(li.getAttribute('data-progress') ?? legacy?.getAttribute('data-progress')),
		completedAt: done && completedAt ? completedAt : undefined,
		reminderAt: schedule?.getAttribute('data-reminder') || undefined,
		...(repeatRule ? {repeatRule} : {}),
	}
}

function serializeOutstandingNote(note?: string) {
	return note?.trim() ? `<aside data-tasktrace-outstanding-note="true" hidden>${note}</aside>` : ''
}

function priority(value: string | null | undefined) {
	if (value == null || value.trim() === '') return TASKTRACE_DEFAULT_PRIORITY
	const parsed = Number(value)
	return Number.isInteger(parsed) ? Math.max(0, Math.min(9, parsed)) : TASKTRACE_DEFAULT_PRIORITY
}

function attribute(value: string) {
	return value.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

export function sharedOutstanding(history: TaskComment[]): {id: number | undefined, items: OutstandingItem[]} {
	const record = [...history].sort((a, b) => (b.id || 0) - (a.id || 0)).find(note => isOutstandingComment(note.comment || ''))
	if (record) {
		const doc = new DOMParser().parseFromString(record.comment || '', 'text/html')
		let list = doc.querySelector('h3 + ul') || Array.from(doc.querySelectorAll('ul')).find(candidate => candidate.querySelector(':scope > li[data-id]'))
		// The first heading or tagged bullet can be inside a note on a legacy row.
		for (let parent = list?.parentElement; parent; parent = parent.parentElement) {
			if (parent.tagName === 'LI' && parent.parentElement) list = parent.parentElement
		}
		const entries = list ? Array.from(list.children).filter(child => child.tagName === 'LI') : []
		// Reserve explicit IDs first, as in the floating editor and team sync.
		const reserved = new Set<string>()
		const ids = entries.map(li => {
			const id = li.getAttribute('data-id')
			if (!id || reserved.has(id)) return ''
			reserved.add(id)
			return id
		})
		return {
			id: record.id,
			items: entries.map((li, index) => {
				let id = ids[index]
				if (!id) {
					const prefix = `item-${index}`
					id = prefix
					for (let suffix = 1; reserved.has(id); suffix++) id = `${prefix}-${suffix}`
					reserved.add(id)
				}
				return {id, ...outstandingContent(li)}
			}),
		}
	}
	const latest = sortProgressNotes(history).find(note => note.daily)
	const html = latest?.outstanding || ''
	return {
		id: undefined,
		items: html
			? html.split(/<br\s*\/?>(?:\r?\n)?/i).filter(value => value.trim()).map((itemHtml, index) => ({id: `legacy-${latest?.id}-${index}`, html: itemHtml, done: false, priority: TASKTRACE_DEFAULT_PRIORITY}))
			: [],
	}
}

export function hasOutstandingNote(note?: string) {
	if (!note?.trim()) return false
	const doc = new DOMParser().parseFromString(note, 'text/html')
	for (const element of doc.body.querySelectorAll('script, style, template')) element.remove()
	return !!doc.body.textContent?.replace(/[\s\u200b\ufeff]/g, '') || !!doc.body.querySelector('img, a[href]')
}

export function outstandingDisplayHtml(item: OutstandingItem) {
	if (!hasOutstandingNote(item.note)) return item.html
	const doc = new DOMParser().parseFromString(item.html || '', 'text/html')
	const indicator = doc.createElement('span')
	indicator.className = 'outstanding-note-indicator'
	indicator.title = '此遗留事项含有备注'
	indicator.textContent = '(注) '
	const first = doc.body.firstElementChild
	if (first === doc.body.firstChild && first?.matches('p, div, h1, h2, h3, h4, h5, h6, blockquote')) first.prepend(indicator)
	else doc.body.prepend(indicator)
	return doc.body.innerHTML
}

export function outstandingHtml(history: TaskComment[]) {
	const items = sharedOutstanding(history).items.filter(item => !item.done)
	return items.length ? `<ol>${items.map(item => `<li><span>[P${item.priority ?? TASKTRACE_DEFAULT_PRIORITY}] · ${effectiveCompletion(item.completion, item.done)}%</span> ${outstandingDisplayHtml(item)}</li>`).join('')}</ol>` : ''
}

const historyRequests = new Map<string, Promise<TaskComment[]>>()
const historyRequestKey = (taskId: number) => `${getToken() || ''}:${taskId}`
export function invalidateTaskHistory(taskId?: number) {
	if (taskId === undefined) historyRequests.clear()
	else historyRequests.delete(historyRequestKey(taskId))
}

export async function readTaskHistory(taskId: number, options: {fresh?: boolean} = {}) {
	const key = historyRequestKey(taskId)
	if (options.fresh) historyRequests.delete(key)
	const active = !options.fresh && historyRequests.get(key)
	if (active) return (await active).map(note => ({...note}))
	const request = withTaskSaveDeadline(async signal => {
		const history: TaskComment[] = []
		for (let page = 1; ; page++) {
			const result = await taskCommentsList({path: {task: taskId}, query: {page, per_page: 100, order_by: 'desc'}, signal})
			// A truncated read is not proof that the last checklist row was deleted.
			if (!Array.isArray(result.data?.items) && result.data?.total !== 0) {
				throw Object.assign(new Error('清单读取结果不完整。'), {status: 502})
			}
			const items = result.data.items || []
			history.push(...items)
			if (page >= (result.data.total_pages || 1) || !items.length) break
		}
		return history
	}, 10_000)
	if (!options.fresh) historyRequests.set(key, request)
	try { return (await request).map(note => ({...note})) }
	finally { if (historyRequests.get(key) === request) historyRequests.delete(key) }
}

function staleOutstandingList(cause: unknown) {
	const {status, code} = taskSaveProblem(cause)
	return status === 409 && code === 4097
}

function outstandingComment(items: OutstandingItem[]) {
	return `<h3 ${outstandingTypeAttribute}="${outstandingType}">${sharedHeading}</h3><ul>${items.map(item => {
		const completedAt = item.completedAt ? ` data-completed-at="${attribute(item.completedAt)}"` : ''
		const reminderAt = item.reminderAt ? ` data-reminder="${attribute(item.reminderAt)}"` : ''
		return `<li data-id="${item.id.replace(/[^a-zA-Z0-9-]/g, '')}" data-done="${item.done ? 'true' : 'false'}" data-priority="${priority(String(item.priority ?? TASKTRACE_DEFAULT_PRIORITY))}" data-progress="${manualCompletion(item.completion)}"${completedAt}${reminderAt}${item.repeatRule ? ` data-reminder-repeat="${attribute(item.repeatRule)}"` : ''}>${item.html}${serializeOutstandingNote(item.note)}</li>`
	}).join('')}</ul>`
}

export function outstandingScheduleKey(item: Pick<OutstandingItem, 'reminderAt' | 'repeatRule'>) {
	return JSON.stringify([instantKey(item.reminderAt), repeatRuleKey(item.repeatRule)])
}

export function sameOutstandingItem(previous: OutstandingItem, current: OutstandingItem) {
	if (outstandingScheduleKey(previous) !== outstandingScheduleKey(current)) return false
	return outstandingComment([{...previous, reminderAt: current.reminderAt, repeatRule: current.repeatRule}]) === outstandingComment([current])
}

// A peer may set progress or a reminder before the creator receives a reply.
// Only ignore fields that the append itself did not set.
export function matchesOutstandingAppend(current: OutstandingItem, submitted: OutstandingItem) {
	const expected = {...submitted}
	if (!submitted.done && !submitted.completedAt && !manualCompletion(submitted.completion)) {
		expected.done = current.done
		expected.completedAt = current.completedAt
		expected.completion = current.completion
	}
	if (!submitted.reminderAt && !submitted.repeatRule) {
		expected.reminderAt = current.reminderAt
		expected.repeatRule = current.repeatRule
	}
	return sameOutstandingItem(current, expected)
}

function outstandingChangeApplied(current: ReturnType<typeof sharedOutstanding>, items: OutstandingItem[]) {
	if (!items.length) return !current.items.length
	return !!current.id && outstandingComment(current.items) === outstandingComment(items)
}

function receiptFor(before: OutstandingItem[], submitted: OutstandingItem[]) {
	// A peer can add a sibling before the receipt is visible. For a pure
	// append, check the new rows without replaying the append on its own result.
	if (submitted.length > before.length && before.every((item, i) => sameOutstandingItem(item, submitted[i]))) {
		const added = submitted.slice(before.length)
		return (current: ReturnType<typeof sharedOutstanding>) => !!current.id && added.every(row =>
			current.items.some(item => item.id === row.id && matchesOutstandingAppend(item, row)))
	}
	return (current: ReturnType<typeof sharedOutstanding>) => outstandingChangeApplied(current, submitted)
}

// An interrupted or malformed success response has no API status. Verify
// these writes by reading back, but never blindly replay an unknown error.
export function uncertainOutstandingResponse(cause: unknown) {
	const {status, code} = taskSaveProblem(cause)
	if (code === 4036 || code === 5033) return false
	return transientTaskSaveFailure(cause) || (!status && (typeof code !== 'number' || cause instanceof DOMException))
}

export async function verifyOutstandingWrite(
	taskId: number,
	cause: unknown,
	matches: (current: ReturnType<typeof sharedOutstanding>) => boolean,
	canRetryWrite = false,
) {
	if (!uncertainOutstandingResponse(cause)) throw cause
	for (let read = 0; read < (canRetryWrite ? 1 : 2); read++) {
		// A server transaction can still finish just after the client timed out.
		if (read) await new Promise(resolve => setTimeout(resolve, 200))
		let receipt: ReturnType<typeof sharedOutstanding>
		try {
			receipt = sharedOutstanding(await readTaskHistory(taskId, {fresh: true}))
		} catch (failure) {
			if (!uncertainOutstandingResponse(failure) || failure instanceof TaskSaveTimeoutError) break
			continue
		}
		if (matches(receipt)) {
			invalidateTaskHistory(taskId)
			return receipt.items
		}
	}
	if (!canRetryWrite) throw cause
}

export async function changeOutstanding(taskId: number, change: (items: OutstandingItem[], pendingWrite: boolean) => OutstandingItem[], headers = undoGroupHeaders()) {
	let pending: ReturnType<typeof receiptFor> | undefined
	for (let attempt = 0; ; attempt++) {
		let history: TaskComment[]
		try {
			history = await readTaskHistory(taskId, {fresh: true})
		} catch (cause) {
			if (attempt >= 2 || !transientTaskSaveFailure(cause)) throw cause
			await new Promise(resolve => setTimeout(resolve, 100 * (attempt + 1)))
			continue
		}
		const current = sharedOutstanding(history)
		if (pending?.(current)) return current.items
		const items = change(current.items, !!pending)
		if (outstandingChangeApplied(current, items)) return current.items
		const guarded = current.id ? await commentWriteHeaders(headers, history.find(note => note.id === current.id)?.comment) : headers
		try {
			if (current.id) {
				const path = {task: taskId, commentid: current.id}
				if (items.length) {
					const body = {comment: outstandingComment(items)}
					const result = await withTaskSaveDeadline(signal => taskCommentsUpdate({path, body, headers: guarded, signal}))
					if (result.data?.id !== current.id) throw Object.assign(new Error('保存回复缺少正确的清单编号。'), {status: 502})
				} else await withTaskSaveDeadline(signal => taskCommentsDelete({path, headers: guarded, signal}))
			} else if (items.length) {
				const body = {comment: outstandingComment(items)}
				const result = await withTaskSaveDeadline(signal => taskCommentsCreate({path: {task: taskId}, body, headers, signal}))
				if (!result.data?.id) throw Object.assign(new Error('保存回复缺少清单编号。'), {status: 502})
			}
			invalidateTaskHistory(taskId)
			return items
		} catch (cause) {
			// Only a rejected checklist version can be rebased. Repeat the
			// original item-level change on a fresh list, with the same undo group.
			if (staleOutstandingList(cause) && attempt < 2) continue
			if (current.id && attempt === 0 && taskSaveStatus(cause) === 404) continue
			const canRetry = attempt < 2 && transientTaskSaveFailure(cause) && !(cause instanceof TaskSaveTimeoutError)
			const matches = receiptFor(current.items, items)
			pending = matches
			const verified = await verifyOutstandingWrite(taskId, cause, receipt =>
				matches(receipt) || outstandingChangeApplied(receipt, change(receipt.items, true)), canRetry)
			if (verified) return verified
			await new Promise(resolve => setTimeout(resolve, 100 * (attempt + 1)))
		}
	}
}
