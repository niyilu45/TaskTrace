import {beforeEach, describe, expect, it, vi} from 'vitest'
import {taskCommentsList} from '@/client/generated'
import {invalidateTaskHistory, readTaskHistory} from './sharedOutstanding'
const auth = vi.hoisted(() => ({token: 'user-a'}))
vi.mock('./auth', () => ({getToken: () => auth.token}))
vi.mock('@/client/generated', () => ({taskCommentsList: vi.fn(), taskCommentsCreate: vi.fn(), taskCommentsUpdate: vi.fn(), taskCommentsDelete: vi.fn()}))
const list = vi.mocked(taskCommentsList)
beforeEach(() => {vi.resetAllMocks(); auth.token = 'user-a'})
describe('in-flight history loading', () => {
	it('shares simultaneous display reads and releases them after completion', async () => {
		let finish!: (value: never) => void
		list.mockImplementationOnce(() => new Promise<never>(resolve => {finish = resolve}))
		const a = readTaskHistory(61), b = readTaskHistory(61)
		expect(list).toHaveBeenCalledOnce()
		finish({data: {items: [{id: 1, comment: 'original'}], total_pages: 1}} as never)
		const [first, second] = await Promise.all([a,b])
		first[0].comment = 'local mutation'
		expect(second[0].comment).toBe('original')
		list.mockResolvedValue({data: {items: [], total_pages: 1}} as never)
		await readTaskHistory(61)
		expect(list).toHaveBeenCalledTimes(2)
	})
	it('does not join stale display reads when preparing a save', async () => {
		let finish!: (value: never) => void
		list.mockImplementationOnce(() => new Promise<never>(resolve => {finish = resolve}))
		const stale = readTaskHistory(62)
		list.mockResolvedValue({data: {items: [{id: 2}], total_pages: 1}} as never)
		expect((await readTaskHistory(62, {fresh: true}))[0].id).toBe(2)
		finish({data: {items: [{id: 1}], total_pages: 1}} as never)
		await stale
		expect(list).toHaveBeenCalledTimes(2)
	})
	it('separates accounts and invalidates display requests after writes', async () => {
		let finish!: (value: never) => void
		list.mockImplementationOnce(() => new Promise<never>(resolve => {finish = resolve}))
		const first = readTaskHistory(63)
		auth.token = 'user-b'
		list.mockResolvedValue({data: {items: [], total_pages: 1}} as never)
		await readTaskHistory(63)
		auth.token = 'user-a'
		invalidateTaskHistory(63)
		await readTaskHistory(63)
		expect(list).toHaveBeenCalledTimes(3)
		finish({data: {items: [], total_pages: 1}} as never)
		await first
	})
})
