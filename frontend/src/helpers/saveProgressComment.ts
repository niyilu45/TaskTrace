import {taskCommentsCreate, taskCommentsUpdate, type TaskComment} from '@/client/generated'
import {readTaskHistory, invalidateTaskHistory} from './sharedOutstanding'
import {readTeamCommentMarker} from './tasktraceTeam'
import {editorContentSignature} from './editorContentSignature'
import {TaskSaveTimeoutError, transientTaskSaveFailure, withTaskSaveDeadline} from './taskSave'

// The caller owns the stable marker and undo group for the whole logical save.
export async function saveProgressComment(taskId: number, comment: string, commentId: number | undefined, headers: Record<string, string>): Promise<TaskComment> {
	const marker = readTeamCommentMarker(comment)
	for (let attempt = 0; ; attempt++) {
		try {
			const result = await withTaskSaveDeadline(signal => commentId
				? taskCommentsUpdate({path: {task: taskId, commentid: commentId}, body: {comment}, headers, signal})
				: taskCommentsCreate({path: {task: taskId}, body: {comment}, headers, signal}))
			invalidateTaskHistory(taskId)
			return result.data
		} catch (cause) {
			if (!transientTaskSaveFailure(cause)) throw cause
			try {
				const receipt = (await readTaskHistory(taskId, {fresh: true})).find(note =>
					(commentId ? note.id === commentId : !!marker && readTeamCommentMarker(note.comment || '')?.id === marker.id)
					&& editorContentSignature(note.comment || '') === editorContentSignature(comment))
				if (receipt) { invalidateTaskHistory(taskId); return receipt }
			} catch { /* Keep the write failure, not a secondary history error. */ }
			if (attempt >= 2 || cause instanceof TaskSaveTimeoutError || (!commentId && !marker)) throw cause
			await new Promise(resolve => setTimeout(resolve, 100 * (attempt + 1)))
		}
	}
}
