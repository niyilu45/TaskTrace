import {taskCommentsCreate, taskCommentsUpdate, type TaskComment} from '@/client/generated'
import {readTaskHistory, invalidateTaskHistory} from './sharedOutstanding'
import {readTeamCommentMarker} from './tasktraceTeam'
import {editorContentSignature} from './editorContentSignature'
import {TaskSaveTimeoutError, taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from './taskSave'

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
					const receipt = (await readTaskHistory(taskId, {fresh: true})).find(note =>
						(commentId ? note.id === commentId : !!marker && readTeamCommentMarker(note.comment || '')?.id === marker.id)
						&& editorContentSignature(note.comment || '') === editorContentSignature(comment))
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
