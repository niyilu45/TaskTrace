import {beforeEach, describe, expect, it, vi} from 'vitest'
import {taskCommentsCreate, taskCommentsUpdate} from '@/client/generated'
import {saveProgressComment} from './saveProgressComment'
import {readTaskHistory} from './sharedOutstanding'
import {serializeTeamCommentMarker} from './tasktraceTeam'
vi.mock('@/client/generated', () => ({taskCommentsCreate: vi.fn(), taskCommentsUpdate: vi.fn()}))
vi.mock('./sharedOutstanding', () => ({readTaskHistory: vi.fn(), invalidateTaskHistory: vi.fn()}))
const comment = '<h3>每日进展 · 2026-12-02</h3><p>keep this</p>' + serializeTeamCommentMarker({id: 'stable-save', author: 'alice'})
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
