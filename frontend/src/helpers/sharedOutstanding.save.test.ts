import {beforeEach, describe, expect, it, vi} from 'vitest'
import {taskCommentsCreate, taskCommentsDelete, taskCommentsList, taskCommentsUpdate} from '@/client/generated'
import {changeOutstanding, type OutstandingItem} from './sharedOutstanding'
import {TaskSaveTimeoutError} from './taskSave'

vi.mock('@/client/generated', () => ({taskCommentsList: vi.fn(), taskCommentsCreate: vi.fn(), taskCommentsUpdate: vi.fn(), taskCommentsDelete: vi.fn()}))
vi.mock('@/helpers/tasktraceUndo', () => ({undoGroupHeaders: () => ({'X-TaskTrace-Undo-Group': 'same-save'})}))

const list = vi.mocked(taskCommentsList)
const create = vi.mocked(taskCommentsCreate)
const update = vi.mocked(taskCommentsUpdate)
const remove = vi.mocked(taskCommentsDelete)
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
	it('uses the committed document as a receipt before replaying an append after a timeout', async () => {
		create.mockImplementationOnce(async ({body}) => {
			history.push({id: 120, comment: body.comment!})
			throw new TaskSaveTimeoutError()
		})
		const append = vi.fn((items: OutstandingItem[]) => [...items, added])
		const saved = await changeOutstanding(42, append)
		expect(saved.map(item => item.id)).toEqual([added.id])
		expect(append).toHaveBeenCalledOnce()
		expect(create).toHaveBeenCalledOnce()
		expect(update).not.toHaveBeenCalled()
	})

	it.each([new SyntaxError('Unexpected end of JSON input'), new TypeError('terminated'), new Error('Reply lost')])('verifies an unreadable response before reporting an error (%s)', async error => {
		create.mockImplementationOnce(async ({body}) => {
			history.push({id: 120, comment: body.comment!})
			throw error
		})
		const saved = await changeOutstanding(42, add)
		expect(saved).toMatchObject([added])
		expect(create).toHaveBeenCalledOnce()
		expect(update).not.toHaveBeenCalled()
	})

	it.each(['stale', 'unavailable', 'truncated', 'interrupted'])('checks a late commit again without resubmitting when the first receipt is %s', async state => {
		create.mockImplementationOnce(async ({body}) => {
			history.push({id: 120, comment: body.comment!})
			if (state === 'stale') list.mockResolvedValueOnce({data: {items: [], total_pages: 1}} as never)
			else if (state === 'truncated') list.mockRejectedValueOnce(new SyntaxError('Unexpected end of JSON input'))
			else if (state === 'interrupted') list.mockRejectedValueOnce(new TypeError('terminated'))
			else list.mockRejectedValueOnce({status: 503})
			throw new TaskSaveTimeoutError()
		})
		const saved = await changeOutstanding(42, add)
		expect(saved).toMatchObject([added])
		expect(list).toHaveBeenCalledTimes(3)
		expect(create).toHaveBeenCalledOnce()
		expect(update).not.toHaveBeenCalled()
	})

	it('does not replay a write with an unreadable reply or accept an unrelated receipt', async () => {
		const failure = new SyntaxError('Unexpected end of JSON input')
		create.mockImplementationOnce(async () => {
			history.push({id: 120, comment: documentFor('<li data-id="remote">Unrelated</li>')})
			throw failure
		})
		await expect(changeOutstanding(42, add)).rejects.toBe(failure)
		expect(create).toHaveBeenCalledOnce()
		expect(update).not.toHaveBeenCalled()
	})

	it('never infers a deletion from a missing history payload', async () => {
		history = [{id: 220, comment: documentFor('<li data-id="one">Pending</li>')}]
		remove.mockImplementationOnce(async () => {
			list.mockResolvedValue({data: {}} as never)
			throw new TaskSaveTimeoutError()
		})
		await expect(changeOutstanding(42, () => [])).rejects.toBeInstanceOf(TaskSaveTimeoutError)
		expect(remove).toHaveBeenCalledOnce()
	})

	it('does not discard input after an empty create reply without a matching receipt', async () => {
		create.mockResolvedValue({data: {}} as never)
		await expect(changeOutstanding(42, add)).rejects.toMatchObject({status: 502})
		expect(history).toEqual([])
	})

	it('recovers an incomplete update response only after reading the actual committed list', async () => {
		history = [{id: 100, comment: documentFor('<li data-id="old">Original</li>')}]
		update.mockImplementationOnce(async ({body}) => {
			history[0].comment = body.comment!
			return {data: {}} as never
		})
		const saved = await changeOutstanding(42, add)
		expect(saved.map(item => item.id)).toEqual(['old', added.id])
		expect(list).toHaveBeenCalledTimes(2)
		expect(update).toHaveBeenCalledOnce()
	})

	it('does not duplicate a committed append when the first receipt read failed and another member added a row', async () => {
		create.mockImplementationOnce(async ({body}) => {
			history.push({id: 120, comment: body.comment!.replace('</ul>', '<li data-id="remote">Peer</li></ul>')})
			list.mockRejectedValueOnce({status: 503})
			throw new TypeError('Failed to fetch')
		})
		const saved = await changeOutstanding(42, items => [...items, added])
		expect(saved.map(item => item.id)).toEqual([added.id, 'remote'])
		expect(update).not.toHaveBeenCalled()
	})

	it('recognizes an appended row after a peer changed its progress before the receipt', async () => {
		create.mockImplementationOnce(async ({body}) => {
			history.push({id: 120, comment: body.comment!.replace('data-progress="0"', 'data-progress="40"')})
			throw new TaskSaveTimeoutError()
		})
		const append = vi.fn((items: OutstandingItem[]) => [...items, added])
		const saved = await changeOutstanding(42, append)
		expect(saved).toMatchObject([{id: added.id, completion: 40}])
		expect(append).toHaveBeenCalledOnce()
		expect(create).toHaveBeenCalledOnce()
		expect(update).not.toHaveBeenCalled()
	})

	it('accepts an appended row when a peer set its reminder before the receipt arrived', async () => {
		create.mockImplementationOnce(async ({body}) => {
			history.push({id: 120, comment: body.comment!.replace('data-progress="0"', 'data-reminder="2027-01-01T09:00:00Z" data-reminder-repeat="weekly"')})
			throw new TaskSaveTimeoutError()
		})
		const append = vi.fn((items: OutstandingItem[]) => [...items, added])
		const saved = await changeOutstanding(42, append)
		expect(saved).toMatchObject([{id: added.id, reminderAt: '2027-01-01T09:00:00Z', repeatRule: 'weekly'}])
		expect(append).toHaveBeenCalledOnce()
		expect(create).toHaveBeenCalledOnce()
		expect(update).not.toHaveBeenCalled()
	})

	it('recognizes an append receipt after an older client copied state into the row content', async () => {
		const reminder = '2026-12-18T08:00:00Z'
		create.mockImplementationOnce(async () => {
			const marker = `<span data-tasktrace-outstanding-state="true" hidden data-progress="40" data-reminder="${reminder}"></span>`
			history.push({id: 120, comment: documentFor(`<li data-id="${added.id}">${marker}${added.html}<aside data-tasktrace-outstanding-note="true" hidden>${added.note}</aside></li>`)})
			throw new TaskSaveTimeoutError()
		})
		const append = vi.fn((items: OutstandingItem[]) => [...items, added])
		expect(await changeOutstanding(42, append)).toMatchObject([{...added, completion: 40, reminderAt: reminder}])
		expect(append).toHaveBeenCalledOnce()
		expect(update).not.toHaveBeenCalled()
	})

	it.each(['<h3>Note</h3>', ''])('preserves the outer list when a note contains the first heading or tagged bullet (%s)', async heading => {
		const note = `${heading}<ul><li data-id="child">Detail</li></ul>`
		const row = `<li${heading ? ' data-id="outer"' : ''}>Title<aside data-tasktrace-outstanding-note="true" hidden>${note}</aside></li>`
		history = [{id: 1, comment: `<ul>${row}<li>Sibling</li></ul>`}]
		const saved = await changeOutstanding(42, add)
		expect(saved).toMatchObject([{id: heading ? 'outer' : 'item-0', html: 'Title', note}, {id: 'item-1', html: 'Sibling'}, added])
		expect(history[0].comment).toContain(note)
	})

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
			const reads = list.mock.calls.length
			await expect(changeOutstanding(42, add)).rejects.toMatchObject({status})
			expect(list).toHaveBeenCalledTimes(reads + 1)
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

describe('conditional outstanding changes', () => {
	const changed = {status: 409, code: 4097, detail: 'List changed'}
	const original = documentFor('<li data-id="original">原始事项 👋</li>')
	const remote = documentFor('<li data-id="original">原始事项 👋</li><li data-id="remote">同事新增</li>')
	const fingerprint = async (value: string) => {
		const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(value))
		return [...new Uint8Array(bytes)].map(byte => byte.toString(16).padStart(2, '0')).join('')
	}

	it('switches a competing first-list POST to a conditional update without losing either addition', async () => {
		create.mockImplementationOnce(async () => {
			history = [{id: 180, comment: original}]
			throw changed
		})
		const saved = await changeOutstanding(42, add)
		expect(saved.map(item => item.id)).toEqual(['original', added.id])
		expect(create).toHaveBeenCalledOnce()
		expect(update).toHaveBeenCalledOnce()
		expect(update.mock.calls[0][0].headers).toEqual({
			'X-TaskTrace-Undo-Group': 'same-save',
			'X-TaskTrace-Comment-SHA256': await fingerprint(original),
		})
	})

	it('recomputes the original UTF-8 checksum after a list conflict without replaying stale content', async () => {
		history = [{id: 180, comment: original}]
		update.mockImplementationOnce(async () => {
			history[0].comment = remote
			throw changed
		})
		const saved = await changeOutstanding(42, add)
		expect(saved.map(item => item.id)).toEqual(['original', 'remote', added.id])
		expect(update).toHaveBeenCalledTimes(2)
		expect(update.mock.calls[0][0].headers).toMatchObject({'X-TaskTrace-Comment-SHA256': await fingerprint(original)})
		expect(update.mock.calls[1][0].headers).toMatchObject({'X-TaskTrace-Comment-SHA256': await fingerprint(remote)})
	})

	it('preserves a concurrent addition when deleting the last item', async () => {
		history = [{id: 180, comment: original}]
		remove.mockImplementationOnce(async () => {
			history[0].comment = remote
			throw changed
		})
		const saved = await changeOutstanding(42, items => items.filter(item => item.id !== 'original'))
		expect(saved.map(item => item.id)).toEqual(['remote'])
		expect(remove).toHaveBeenCalledOnce()
		expect(remove.mock.calls[0][0].headers).toMatchObject({'X-TaskTrace-Comment-SHA256': await fingerprint(original)})
		expect(update).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain('同事新增')
	})

	it('recovers a 404 if another editor removed the old list before a new item was appended', async () => {
		history = [{id: 180, comment: original}]
		update.mockImplementationOnce(async () => {
			history = []
			throw {status: 404}
		})
		const saved = await changeOutstanding(42, add)
		expect(saved.map(item => item.id)).toEqual([added.id])
		expect(update).toHaveBeenCalledOnce()
		expect(create).toHaveBeenCalledOnce()
		expect(history).toHaveLength(1)
	})

	it('leaves legacy clients usable when Web Crypto is unavailable', async () => {
		history = [{id: 180, comment: original}]
		vi.stubGlobal('crypto', {})
		try {
			await changeOutstanding(42, add)
			expect(update.mock.calls[0][0].headers).toEqual({'X-TaskTrace-Undo-Group': 'same-save'})
		} finally { vi.unstubAllGlobals() }
	})

	it('does not swallow other 409 conflicts, even if the list was concurrently updated', async () => {
		const failure = {status: 409, code: 4098}
		create.mockRejectedValueOnce(failure)
		await expect(changeOutstanding(42, add)).rejects.toBe(failure)
		expect(list).toHaveBeenCalledOnce()
		expect(create).toHaveBeenCalledOnce()
	})
})
