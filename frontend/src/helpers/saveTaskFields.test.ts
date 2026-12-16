import {beforeEach, describe, expect, it, vi} from 'vitest'
import {patchTasksRead, tasksRead} from '@/client/generated'
import {saveTaskFields} from './saveTaskFields'

vi.mock('@/client/generated', () => ({tasksRead: vi.fn(), patchTasksRead: vi.fn()}))
vi.mock('./tasktraceUndo', () => ({undoGroupHeaders: () => ({})}))
vi.mock('./taskCache', () => ({invalidateCachedTask: vi.fn()}))

const zero = '0001-01-01T00:00:00Z'
const start = '2027-02-22T00:00:00Z'
const due = '2027-02-24T05:30:00Z'
const later = '2027-02-25T05:30:00Z'
const other = {title: 'Alice', description: 'Bob', reminders: [{reminder: due}], percent_done: 0.8}
const initial = {...other, start_date: start, due_date: zero, end_date: zero, repeat_after: 0, repeat_mode: 1}
const read = vi.mocked(tasksRead)
const patch = vi.mocked(patchTasksRead)
function returnTask(task: object) {
	read.mockResolvedValueOnce({data: task} as never)
}

beforeEach(() => {
	vi.resetAllMocks()
	patch.mockResolvedValue({data: initial} as never)
})

describe('conditional task field saves', () => {
	it('only sets the requested date and a still-empty inferred end', async () => {
		returnTask(initial)
		await saveTaskFields(7, {due_date: null}, {due_date: due}, true)
		expect(patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/due_date', value: zero},
			{op: 'test', path: '/start_date', value: start},
			{op: 'test', path: '/end_date', value: zero},
			{op: 'replace', path: '/due_date', value: due},
			{op: 'replace', path: '/end_date', value: due},
		])
	})

	it('preserves a concurrent explicit end when retrying a date change', async () => {
		returnTask(initial)
		returnTask({...initial, end_date: later})
		patch.mockRejectedValueOnce({status: 422})
		await saveTaskFields(7, {due_date: null}, {due_date: due}, true)
		expect(patch.mock.calls[1][0].body).toEqual([
			{op: 'test', path: '/due_date', value: zero},
			{op: 'replace', path: '/due_date', value: due},
		])
	})

	it('allows clearing an end without recreating it and tests the exact server date', async () => {
		const local = '2027-02-24T13:30:00+08:00'
		returnTask({...initial, due_date: due, end_date: local})
		await saveTaskFields(7, {end_date: due}, {end_date: null}, true)
		expect(patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/end_date', value: local},
			{op: 'replace', path: '/end_date', value: null},
		])
	})

	it('keeps a changed recurrence and returns the current schedule', async () => {
		returnTask(initial)
		const result = await saveTaskFields(7, {repeat_mode: 0, repeat_after: 0}, {repeat_mode: 0, repeat_after: 86400})
		expect(result).toEqual({data: initial, conflict: true})
		expect(patch).not.toHaveBeenCalled()
	})

	it('preserves the new value if a peer edits the same date between read and write', async () => {
		returnTask(initial)
		returnTask({...initial, due_date: later})
		patch.mockRejectedValueOnce({status: 422})
		expect(await saveTaskFields(7, {due_date: null}, {due_date: due})).toMatchObject({conflict: true, data: {due_date: later}})
		expect(patch).toHaveBeenCalledOnce()
	})

	it('accepts the same write after losing a response without toggling again', async () => {
		returnTask({...initial, is_favorite: false})
		returnTask({...initial, is_favorite: true})
		patch.mockRejectedValueOnce({status: 503})
		expect(await saveTaskFields(7, {is_favorite: false}, {is_favorite: true})).toMatchObject({conflict: false})
		expect(patch).toHaveBeenCalledOnce()
	})

	it('does not retry denied edits or treat a validation failure as a conflict', async () => {
		returnTask(initial)
		patch.mockRejectedValueOnce({status: 403})
		await expect(saveTaskFields(7, {due_date: null}, {due_date: due})).rejects.toMatchObject({status: 403})
		expect(read).toHaveBeenCalledOnce()
		returnTask(initial)
		returnTask(initial)
		patch.mockRejectedValueOnce({status: 422})
		await expect(saveTaskFields(7, {due_date: null}, {due_date: due})).rejects.toMatchObject({status: 422})
		expect(patch).toHaveBeenCalledTimes(2)
	})
})
