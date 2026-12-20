import {beforeEach, describe, expect, it, vi} from 'vitest'
import {taskCommentsCreate, taskCommentsUpdate} from '@/client/generated'
import {prepareProgressWrite, progressBase, saveProgressComment} from './saveProgressComment'
import {commentWriteHeaders, TaskSaveTimeoutError} from './taskSave'
import {readTaskHistory} from './sharedOutstanding'
import {serializeTeamCommentMarker} from './tasktraceTeam'
vi.mock('@/client/generated', () => ({taskCommentsCreate: vi.fn(), taskCommentsUpdate: vi.fn()}))
vi.mock('./sharedOutstanding', () => ({readTaskHistory: vi.fn(), invalidateTaskHistory: vi.fn()}))
const comment = '<h3>每日进展 · 2026-12-02</h3><p>keep this</p>' + serializeTeamCommentMarker({id: 'stable-save', author: 'alice'})
const withOrigin = comment.replace('<h3>', '<h3 data-tasktrace-team-merged="tasktrace-empty-day-v1">')
const headers = {'X-TaskTrace-Undo-Group': 'same-operation'}
beforeEach(() => {
	vi.resetAllMocks()
	vi.mocked(readTaskHistory).mockResolvedValue([])
	vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 31, comment}} as never)
	vi.mocked(taskCommentsUpdate).mockResolvedValue({data: {id: 31, comment}} as never)
})
describe('progress write recovery', () => {
	it('acknowledges a normal write without another history request', async () => {
		expect((await saveProgressComment(8, comment, undefined, headers)).id).toBe(31)
		expect(readTaskHistory).not.toHaveBeenCalled()
	})
	it('retries a brief service failure with identical content and undo identity', async () => {
		vi.mocked(taskCommentsCreate).mockRejectedValueOnce({status: 503})
		await saveProgressComment(8, comment, undefined, headers)
		expect(taskCommentsCreate).toHaveBeenCalledTimes(2)
		const calls = vi.mocked(taskCommentsCreate).mock.calls
		expect(calls[0][0].body).toEqual(calls[1][0].body)
		expect(calls[0][0].headers).toEqual(calls[1][0].headers)
	})
	it('recovers a write acknowledgement without a usable comment ID', async () => {
		vi.mocked(taskCommentsCreate).mockResolvedValueOnce({data: {}} as never)
		vi.mocked(readTaskHistory).mockResolvedValue([{id: 31, comment}])
		expect((await saveProgressComment(8, comment, undefined, headers)).id).toBe(31)
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
	})
	it('recognizes a lost create reply without creating another comment', async () => {
		vi.mocked(taskCommentsCreate).mockRejectedValueOnce(new TypeError('Failed to fetch'))
		vi.mocked(readTaskHistory).mockResolvedValue([{id: 31, comment}])
		expect((await saveProgressComment(8, comment, undefined, headers)).id).toBe(31)
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
	})
	it('acknowledges a first shared progress save whose response timed out after the server added the empty-day origin', async () => {
		const stored = {id: 31, comment: withOrigin}
		vi.mocked(taskCommentsCreate).mockRejectedValueOnce(new TaskSaveTimeoutError())
		vi.mocked(readTaskHistory).mockResolvedValue([stored])
		await expect(saveProgressComment(8, comment, undefined, await commentWriteHeaders(headers, ''))).resolves.toEqual(stored)
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		expect(readTaskHistory).toHaveBeenCalledWith(8, {fresh: true})
	})
	it('does not mistake a different day, author, revision, parent, body or picture for a receipt', async () => {
		const other = (id: string, author: string) => withOrigin.split('<!--')[0] + serializeTeamCommentMarker({id, author})
		const unrelated = [
			withOrigin.replace('2026-12-02', '2026-12-03'), other('stable-save', 'bob'), other('another', 'alice'),
			withOrigin.replace('tasktrace-empty-day-v1', 'parent-id'), withOrigin.replace('keep this', 'revised'),
			withOrigin.replace('keep this', 'keep this<img src="/api/v1/tasks/8/attachments/9">'),
		]
		vi.mocked(taskCommentsCreate).mockRejectedValueOnce(new TaskSaveTimeoutError())
		vi.mocked(readTaskHistory).mockResolvedValue(unrelated.map((value, i) => ({id: i + 1, comment: value})))
		await expect(saveProgressComment(8, comment, undefined, await commentWriteHeaders(headers, ''))).rejects.toBeInstanceOf(TaskSaveTimeoutError)
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
	})
	it('requires a guarded empty-day create and never overrides a server conflict', async () => {
		vi.mocked(readTaskHistory).mockResolvedValue([{id: 31, comment: withOrigin}])
		for (const guard of [headers, await commentWriteHeaders(headers, 'existing')]) {
			vi.mocked(taskCommentsCreate).mockRejectedValueOnce(new TaskSaveTimeoutError())
			await expect(saveProgressComment(8, comment, undefined, guard)).rejects.toBeInstanceOf(TaskSaveTimeoutError)
		}
		const empty = await commentWriteHeaders(headers, '')
		vi.mocked(taskCommentsUpdate).mockRejectedValueOnce(new TaskSaveTimeoutError())
		await expect(saveProgressComment(8, comment, 31, empty)).rejects.toBeInstanceOf(TaskSaveTimeoutError)
		vi.mocked(taskCommentsCreate).mockRejectedValueOnce({status: 409, code: 4098})
		await expect(saveProgressComment(8, comment, undefined, empty)).rejects.toMatchObject({status: 409, code: 4098})
		expect(readTaskHistory).toHaveBeenCalledTimes(3)
	})
	it('does not acknowledge a timeout from an archived record or use it as an active draft baseline', async () => {
		const history = [{id: 31, comment, progress_archived: true}]
		expect(progressBase(history, '2026-12-02', 'alice')).toMatchObject({source: '', version: '', preview: ''})
		vi.mocked(taskCommentsCreate).mockRejectedValueOnce(new TaskSaveTimeoutError())
		vi.mocked(readTaskHistory).mockResolvedValue(history)
		await expect(saveProgressComment(8, comment, undefined, headers)).rejects.toBeInstanceOf(TaskSaveTimeoutError)
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
	})

	it.each(['successor', 'sibling'])('does not report an old save as current when a %s arrived during a timeout', async kind => {
		const newer = withOrigin.replace('keep this', 'newer text')
			.replace('tasktrace-empty-day-v1', kind === 'successor' ? 'stable-save' : 'tasktrace-empty-day-v1')
			.split('<!--')[0] + serializeTeamCommentMarker({id: 'next', author: 'alice', editor: 'bob'})
		vi.mocked(readTaskHistory).mockResolvedValue([{id: 31, comment: withOrigin}, {id: 32, comment: newer}])
		vi.mocked(taskCommentsCreate).mockRejectedValueOnce(new TaskSaveTimeoutError())
		await expect(saveProgressComment(8, comment, undefined, await commentWriteHeaders(headers, ''))).rejects.toMatchObject({status: 409})
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
	})

	it('does not reuse a failed request after the same parent was corrected in place and reviewed', async () => {
		const headers = await commentWriteHeaders({'X-TaskTrace-Undo-Group': 'first'}, 'first version')
		const write = {taskId: 8, day: '2026-12-02', author: 'alice', content: '<p>edited</p>', heading: '<h3 data-tasktrace-team-merged="base">每日进展 · 2026-12-02</h3>', headers}
		const first = prepareProgressWrite(undefined, undefined, write)
		const retry = prepareProgressWrite(first, undefined, {...write, headers: {...headers, 'X-TaskTrace-Undo-Group': 'retry'}})
		expect(retry.id).toBe(first.id)
		expect(retry.headers).toEqual(first.headers)
		const reviewed = await commentWriteHeaders({'X-TaskTrace-Undo-Group': 'reviewed'}, 'corrected version')
		const next = prepareProgressWrite(first, undefined, {...write, headers: reviewed})
		expect(next.headers).toEqual(reviewed)
		expect(next.id).not.toBe(first.id)
	})

	it('does not acknowledge an archived row, wrong update id or edited content on a successful HTTP response', async () => {
		for (const data of [{id: 31, comment, progress_archived: true}, {id: 32, comment}, {id: 31, comment: comment.replace('keep this', 'someone else')}]) {
			vi.mocked(taskCommentsUpdate).mockResolvedValueOnce({data} as never)
			await expect(saveProgressComment(8, comment, 31, headers)).rejects.toMatchObject({status: 409})
		}
	})

	it('recognizes a committed ordinary update by id and content', async () => {
		vi.mocked(taskCommentsUpdate).mockRejectedValueOnce({status: 502})
		vi.mocked(readTaskHistory).mockResolvedValue([{id: 31, comment}])
		await saveProgressComment(8, comment, 31, headers)
		expect(taskCommentsUpdate).toHaveBeenCalledOnce()
	})
	it('does not retry denials, conflicts or invalid input', async () => {
		for (const status of [403, 409, 422]) {
			vi.mocked(taskCommentsCreate).mockRejectedValueOnce({status})
			const before = vi.mocked(taskCommentsCreate).mock.calls.length
			await expect(saveProgressComment(8, comment, undefined, headers)).rejects.toMatchObject({status})
			expect(vi.mocked(taskCommentsCreate).mock.calls.length - before).toBe(1)
		}
		expect(readTaskHistory).not.toHaveBeenCalled()
	})
	it('never repeats an unmarked creation after an uncertain failure', async () => {
		vi.mocked(taskCommentsCreate).mockRejectedValueOnce({status: 500})
		await expect(saveProgressComment(8, '<p>old client body</p>', undefined, headers)).rejects.toMatchObject({status: 500})
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
	})
})
