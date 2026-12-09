import {beforeEach, describe, expect, it, vi} from 'vitest'
import {taskCommentsCreate, taskCommentsList, taskCommentsUpdate} from '@/client/generated'
import {changeOutstanding, type OutstandingItem} from './sharedOutstanding'

vi.mock('@/client/generated', () => ({taskCommentsList: vi.fn(), taskCommentsCreate: vi.fn(), taskCommentsUpdate: vi.fn(), taskCommentsDelete: vi.fn()}))
vi.mock('@/helpers/tasktraceUndo', () => ({undoGroupHeaders: () => ({'X-TaskTrace-Undo-Group': 'same-save'})}))

const list = vi.mocked(taskCommentsList)
const create = vi.mocked(taskCommentsCreate)
const update = vi.mocked(taskCommentsUpdate)
const added = {id: 'member-item', html: '<p>Member item</p>', note: '<p>Member note</p>', priority: 7}
let history: Array<{id: number, comment: string}>
const documentFor = (items: string) => `<h3 data-tasktrace-comment-type="outstanding">TaskTrace outstanding</h3><ul>${items}</ul>`
const add = (items: OutstandingItem[]) => items.some(item => item.id === added.id) ? items : [...items, added]

beforeEach(() => {
	vi.resetAllMocks()
	history = []
	list.mockImplementation(async () => ({data: {items: structuredClone(history), total_pages: 1}}) as never)
	create.mockImplementation(async ({body}) => {
		const comment = {id: 101, comment: body.comment!}
		history.push(comment)
		return {data: comment} as never
	})
	update.mockImplementation(async ({body, path}) => {
		const record = history.find(item => item.id === path.commentid)!
		record.comment = body.comment!
		return {data: record} as never
	})
})

describe('shared outstanding save recovery', () => {
	it('creates the first shared item without any daily progress', async () => {
		const saved = await changeOutstanding(42, add)
		expect(saved.map(item => item.id)).toEqual([added.id])
		expect(history).toHaveLength(1)
		expect(history[0].comment).toContain('Member note')
	})

	it('retries a transient list read failure before the first write', async () => {
		list.mockRejectedValueOnce({status: 503})
		const saved = await changeOutstanding(42, add)
		expect(saved.map(item => item.id)).toEqual([added.id])
		expect(list).toHaveBeenCalledTimes(2)
		expect(create).toHaveBeenCalledOnce()
	})

	it('retries a temporary server failure with the same item id and undo group', async () => {
		create.mockRejectedValueOnce({status: 500, detail: 'unexpected error occurred'})
		const saved = await changeOutstanding(42, add)
		expect(saved.map(item => item.id)).toEqual([added.id])
		expect(create).toHaveBeenCalledTimes(2)
		expect(create.mock.calls[0][0].headers).toEqual(create.mock.calls[1][0].headers)
		expect(history).toHaveLength(1)
		expect(history[0].comment.match(/data-id="member-item"/g)).toHaveLength(1)
	})

	it('accepts a committed save with a lost response without a second comment', async () => {
		create.mockImplementationOnce(async ({body}) => {
			history.push({id: 102, comment: body.comment!})
			throw {status: 500, detail: 'unexpected error occurred'}
		})
		const saved = await changeOutstanding(42, add)
		expect(saved.map(item => item.id)).toEqual([added.id])
		expect(create).toHaveBeenCalledTimes(1)
		expect(update).not.toHaveBeenCalled()
		expect(history).toHaveLength(1)
	})

	it('re-reads the current shared list before retrying and keeps another member’s addition', async () => {
		history = [{id: 100, comment: documentFor('<li data-id="old">Original</li>')}]
		update.mockImplementationOnce(async () => {
			history = [{id: 200, comment: documentFor('<li data-id="old">Original</li><li data-id="remote">Other member</li>')}]
			throw {status: 503, detail: 'server busy'}
		})
		const saved = await changeOutstanding(42, add)
		expect(saved.map(item => item.id)).toEqual(['old', 'remote', added.id])
		expect(update.mock.calls[1][0].path.commentid).toBe(200)
		expect(history[0].comment).toContain('Other member')
	})

	it('does not retry read-only denials or validation errors', async () => {
		for (const status of [403, 422]) {
			create.mockRejectedValueOnce({status, detail: 'denied'})
			const before = create.mock.calls.length
			await expect(changeOutstanding(42, add)).rejects.toMatchObject({status})
			expect(create.mock.calls.length - before).toBe(1)
		}
		expect(history).toEqual([])
	})

	it('stops after three failed writes and retains the original failure', async () => {
		const failure = {status: 500, detail: 'unexpected error occurred'}
		create.mockRejectedValue(failure)
		await expect(changeOutstanding(42, add)).rejects.toBe(failure)
		expect(create).toHaveBeenCalledTimes(3)
		expect(history).toEqual([])
	})
})
