import {taskCommentsCreate, taskCommentsUpdate, type TaskComment} from '@/client/generated'
import {readTaskHistory, invalidateTaskHistory} from './sharedOutstanding'
import {readTeamCommentMarker} from './tasktraceTeam'
import {mergedDay} from './progressNotes'
import {serializeProgressReferences} from './progressReferences'
import {editorContentSignature} from './editorContentSignature'
import {TaskSaveTimeoutError, taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from './taskSave'

export function progressBase(history: TaskComment[], day: string, author: string) {
	const selected = mergedDay(history, day, author)
	const source = selected.id ? history.find(note => !note.progress_archived && note.id === selected.id)?.comment || '' : ''
	// A late sibling can arrive without changing the newest record. Pin the
	// full set seen by this draft, while the API still expects the primary HTML.
	const siblings = new Set(selected.siblings)
	const others = siblings.size ? history.filter(note => !note.progress_archived && siblings.has(readTeamCommentMarker(note.comment || '')?.id || '')).map(note => note.comment).sort() : []
	// A common predecessor may arrive after both branches, changing the
	// merged text while every live comment remains byte-for-byte identical.
	// Only the local draft version includes the projection. The server still
	// receives the original primary comment as its write precondition.
	const version = others.length ? JSON.stringify([source, others, selected.html]) : source
	const preview = others.length ? selected.html + serializeProgressReferences(selected.references) : source
	return {selected, source, version, preview}
}

export type ProgressBase = ReturnType<typeof progressBase>

// A revision only supersedes the content seen by its editor. An earlier save
// whose response was lost is the one exception: replay its stable id.
export function unseenRevision(original: string, latest: ProgressBase, pendingId?: string) {
	return original !== latest.version && !(pendingId && latest.selected.teamId === pendingId && !latest.selected.siblings.length)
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
			return result.data
		} catch (cause) {
			if (!transientTaskSaveFailure(cause)) throw cause
			const canRetry = attempt < 2 && !(cause instanceof TaskSaveTimeoutError) && (!!commentId || !!marker)
			// An explicit busy response can be retried using the same identity.
			// Avoid another paginated read before every retry under contention.
			if (!canRetry || taskSaveStatus(cause) !== 503) {
				try {
					// On a guarded first shared save the server adds this one parent
					// to the heading. Require the rest of that receipt to match exactly.
					const firstShared = !commentId && marker?.author && !marker.id.startsWith('local-progress-') &&
						headers['X-TaskTrace-Comment-SHA256'] === emptyCommentSHA256 && comment.startsWith('<h3>每日进展 · ')
						? comment.replace(/^<h3>/, '<h3 data-tasktrace-team-merged="tasktrace-empty-day-v1">')
						: null
					const receipt = (await readTaskHistory(taskId, {fresh: true})).find(note =>
						!note.progress_archived && note.id && (commentId ? note.id === commentId : !!marker && readTeamCommentMarker(note.comment || '')?.id === marker.id)
						&& (note.comment === firstShared || editorContentSignature(note.comment || '') === editorContentSignature(comment)))
					if (receipt) {
						invalidateTaskHistory(taskId)
						return receipt
					}
				} catch { /* Keep the write failure, not a secondary history error. */ }
			}
			if (!canRetry) throw cause
			await new Promise(resolve => setTimeout(resolve, 100 * (attempt + 1)))
		}
	}
}
