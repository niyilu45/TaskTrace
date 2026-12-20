import {taskCommentsCreate, taskCommentsUpdate, type TaskComment} from '@/client/generated'
import {readTaskHistory, invalidateTaskHistory} from './sharedOutstanding'
import {createTeamCommentId, readTeamCommentMarker, serializeTeamCommentMarker} from './tasktraceTeam'
import {mergedDay, parseProgressNote} from './progressNotes'
import {serializeProgressReferences} from './progressReferences'
import {editorContentSignature} from './editorContentSignature'
import {TaskSaveTimeoutError, taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from './taskSave'

export function progressBase(history: TaskComment[], day: string, author: string) {
	const selected = mergedDay(history, day, author)
	const source = selected.id ? history.find(note => !note.progress_archived && note.id === selected.id)?.comment || '' : ''
	// A late sibling can arrive without changing the newest record. Pin the
	// full set seen by this draft, while the API still expects the primary HTML.
	const siblings = new Set(selected.siblingIds)
	const others = siblings.size ? history.filter(note => !note.progress_archived && note.id && siblings.has(note.id)).map(note => note.comment).sort() : []
	// A common predecessor may arrive after both branches, changing the
	// merged text while every live comment remains byte-for-byte identical.
	// Only the local draft version includes the projection. The server still
	// receives the original primary comment as its write precondition.
	const version = others.length ? JSON.stringify([source, others, selected.html]) : source
	const preview = others.length ? selected.html + serializeProgressReferences(selected.references) : source
	return {selected, source, version, preview}
}

export type ProgressBase = ReturnType<typeof progressBase>

export type PendingProgressCreate = {
	id: string
	signature: string
	comment: string
	headers: Record<string, string>
}

// A marker survives an in-place comment correction. Only accept the original
// write, including its author, references and pictures, as a receipt.
function matchesProgressWrite(stored: string, comment: string, headers: Record<string, string>, create: boolean) {
	if (stored === comment) return true
	const marker = readTeamCommentMarker(comment)
	// A guarded first shared save adds exactly one empty-day parent.
	if (create && marker?.author && !marker.id.startsWith('local-progress-') &&
		headers['X-TaskTrace-Comment-SHA256'] === emptyCommentSHA256 && comment.startsWith('<h3>每日进展 · ') &&
		stored === comment.replace(/^<h3>/, '<h3 data-tasktrace-team-merged="tasktrace-empty-day-v1">')) return true
	return editorContentSignature(stored) === editorContentSignature(comment)
}

export function pendingProgressReceipt(base: ProgressBase, pending?: PendingProgressCreate) {
	if (!pending || !base.selected.id || base.selected.teamId !== pending.id || base.selected.siblings.length) return
	if (matchesProgressWrite(base.source, pending.comment, pending.headers, true)) {
		return {id: base.selected.id, comment: base.source}
	}
}

// Do not submit a revision that names itself as a parent after a late
// acknowledgement. If typing continued, start a new revision from that receipt.
export function prepareProgressWrite(
	pending: PendingProgressCreate | undefined,
	receipt: ReturnType<typeof pendingProgressReceipt>,
	write: {
		taskId: number, day: string, author: string, editor?: string, content: string,
		heading: string, headers: Record<string, string>, local?: boolean, updateId?: string,
	},
) {
	const {taskId, day, author, editor, content, heading, headers} = write
	const signature = JSON.stringify([taskId, day, author, editor, content])
	if (pending && receipt && signature === pending.signature) return {...pending, receipt}
	const commentFor = (id: string) => heading + content + (id ? serializeTeamCommentMarker({id, author, editor}) : '')
	// Reuse the identity only for the very same request. Reviewing a newer
	// parent can leave the draft text unchanged but changes the submitted HTML.
	if (write.updateId === undefined && pending && !receipt && pending.signature === signature &&
		pending.headers['X-TaskTrace-Comment-SHA256'] === headers['X-TaskTrace-Comment-SHA256'] &&
		pending.comment === commentFor(pending.id)) {
		return {...pending, receipt: undefined}
	}
	const id = write.updateId ?? ((write.local ? 'local-progress-' : '') + createTeamCommentId())
	return {id, signature, comment: commentFor(id), headers, receipt: undefined}
}

// A progress save starts with a read so revisions from a synchronized task
// can be merged. Retrying this read cannot submit or duplicate a revision.
export async function readProgressHistoryForSave(taskId: number) {
	try {
		return await readTaskHistory(taskId, {fresh: true})
	} catch (cause) {
		if (!transientTaskSaveFailure(cause)) throw cause
		await new Promise(resolve => setTimeout(resolve, 120))
		return readTaskHistory(taskId, {fresh: true})
	}
}

const emptyCommentSHA256 = 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855'

function progressConflict() {
	return Object.assign(new Error('该进展已有其他修改。'), {status: 409, code: 4098})
}

// The caller owns the stable marker and undo group for the whole logical save.
export async function saveProgressComment(taskId: number, comment: string, commentId: number | undefined, headers: Record<string, string>): Promise<TaskComment> {
	const marker = readTeamCommentMarker(comment)
	for (let attempt = 0; ; attempt++) {
		try {
			const result = await withTaskSaveDeadline(signal => commentId
				? taskCommentsUpdate({path: {task: taskId, commentid: commentId}, body: {comment}, headers, signal})
				: taskCommentsCreate({path: {task: taskId}, body: {comment}, headers, signal}))
			if (!result.data?.id) throw Object.assign(new Error('保存回复缺少进展编号。'), {status: 502})
			invalidateTaskHistory(taskId)
			if (result.data.progress_archived || (commentId && result.data.id !== commentId) ||
				(result.data.comment != null && !matchesProgressWrite(result.data.comment, comment, headers, !commentId))) throw progressConflict()
			return result.data
		} catch (cause) {
			if (!transientTaskSaveFailure(cause)) throw cause
			const canRetry = attempt < 2 && !(cause instanceof TaskSaveTimeoutError) && (!!commentId || !!marker)
			// An explicit busy response can be retried using the same identity.
			// Avoid another paginated read before every retry under contention.
			if (!canRetry || taskSaveStatus(cause) !== 503) {
				// A history read can still contain the exact submitted row after a
				// newer revision absorbed it. Never clear an editor on that basis.
				const history = await readTaskHistory(taskId, {fresh: true}).catch(() => [])
				const receipt = history.find(note =>
					!note.progress_archived && note.id && (commentId ? note.id === commentId : !!marker && readTeamCommentMarker(note.comment || '')?.id === marker.id)
					&& matchesProgressWrite(note.comment || '', comment, headers, !commentId))
				if (receipt) {
					invalidateTaskHistory(taskId)
					const note = parseProgressNote(receipt)
					if (note.daily && note.author) {
						const latest = mergedDay(history, note.date, note.author)
						if (latest.id !== receipt.id || latest.siblings.length) throw progressConflict()
					}
					return receipt
				}
			}
			if (!canRetry) throw cause
			await new Promise(resolve => setTimeout(resolve, 100 * (attempt + 1)))
		}
	}
}
