import {beforeEach, describe, expect, it, vi} from 'vitest'
import TaskReminderModel from '@/models/taskReminder'
import {saveTaskReminders} from './saveTaskReminders'

const api = vi.hoisted(() => ({read: vi.fn(), patch: vi.fn(), undo: vi.fn()}))
vi.mock('@/client/generated', () => ({tasksRead: api.read, patchTasksRead: api.patch}))
vi.mock('@/helpers/tasktraceUndo', () => ({undoGroupHeaders: api.undo}))

function at(hour: number) {
	return new TaskReminderModel({reminder: new Date(Date.UTC(2030, 1, 1, hour))})
}
function row(hour: number) {
	return {reminder: at(hour).reminder!.toISOString(), relative_to: '', relative_period: 0, repeat_rule: ''}
}
function read(reminders: unknown) {
	api.read.mockResolvedValueOnce({data: {reminders}})
}

beforeEach(() => {
	vi.resetAllMocks()
	api.undo.mockReturnValue({'X-TaskTrace-Undo-Group': 'one'})
	api.patch.mockImplementation(async ({body}) => ({data: {reminders: body[1].value}}))
})

describe('saving only the edited task reminder', () => {
	it('tests the raw null list, then rebases an addition after a 422 stale test', async () => {
		const concurrent = {...row(4), reminder: '2030-02-01T12:00:00+08:00', repeat_rule: '{"weekly":true}'}
		read(null)
		read([concurrent])
		api.patch.mockRejectedValueOnce({status: 422})
		const result = await saveTaskReminders(1, [], [at(8)])
		expect(api.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/reminders', value: null},
			{op: 'replace', path: '/reminders', value: [row(8)]},
		])
		expect(api.patch.mock.calls[1][0]).toMatchObject({
			path: {task: 1}, headers: {'X-TaskTrace-Undo-Group': 'one'},
			body: [{op: 'test', path: '/reminders', value: [concurrent]}, {op: 'replace', path: '/reminders', value: [concurrent, row(8)]}],
		})
		expect(api.undo).toHaveBeenCalledOnce()
		expect(result.reminders[0].repeatRule).toBe(concurrent.repeat_rule)
		expect(result.reminders[1].reminder).toEqual(at(8).reminder)
		expect(result.error).toBe('')
	})

	it('keeps an independent addition while editing or removing another reminder', async () => {
		read([row(9), row(1)])
		expect((await saveTaskReminders(1, [at(1)], [at(2)])).reminders).toEqual([at(9), at(2)])
		read([row(9), row(2)])
		expect((await saveTaskReminders(1, [at(2)], [])).reminders).toEqual([at(9)])
	})

	it('matches a recalculated relative reminder without using its previous absolute date', async () => {
		const relative = new TaskReminderModel({relativeTo: 'due_date', relativePeriod: -3600, reminder: at(3).reminder})
		read([{...row(7), relative_to: 'due_date', relative_period: -3600}, row(6)])
		expect((await saveTaskReminders(1, [relative], [])).reminders).toEqual([at(6)])
	})

	it('does not overwrite another change to the edited reminder', async () => {
		read([row(6)])
		const result = await saveTaskReminders(1, [at(8)], [at(7)])
		expect(result.reminders).toEqual([at(6)])
		expect(result.error).toContain('其他地方')
		expect(api.patch).not.toHaveBeenCalled()
	})

	it('checks for a committed write after a lost response instead of duplicating it', async () => {
		read([row(1)])
		read([row(1), row(2), row(5)])
		api.patch.mockRejectedValueOnce(new TypeError('Failed to fetch'))
		const result = await saveTaskReminders(1, [at(1)], [at(1), at(2)])
		expect(result.reminders).toEqual([at(1), at(2), at(5)])
		expect(result.error).toBe('')
		expect(api.patch).toHaveBeenCalledOnce()
	})

	it('recognizes a re-encoded weekly reminder when rebasing a task reminder edit', async () => {
		const rule = {weekdays: [1, 5], startDate: '2030-02-01', endDate: '2030-02-15', time: '16:00'}
		const before = new TaskReminderModel({...at(8), repeatRule: JSON.stringify(rule)})
		const existing = {...row(8), repeat_rule: JSON.stringify({times: {1: '16:00'}, ...rule, weekdays: [5, 1, 5]})}
		read([existing, row(7)])
		const result = await saveTaskReminders(1, [before], [at(4)])
		expect(result.error).toBe('')
		expect(api.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/reminders', value: [existing, row(7)]},
			{op: 'replace', path: '/reminders', value: [row(4), row(7)]},
		])
	})

	it('does not delete a task reminder moved within the same millisecond', async () => {
		read([{...row(8), reminder: '2030-02-01T08:00:00.0000001Z'}])
		const result = await saveTaskReminders(1, [at(8)], [])
		expect(result.error).toContain('其他地方')
		expect(api.patch).not.toHaveBeenCalled()
	})

	it('allows an explicit retry against the exact newly confirmed task reminder time', async () => {
		const latest = {...row(8), reminder: '2030-02-01T08:00:00.0000001Z'}
		read([latest])
		const conflict = await saveTaskReminders(1, [at(8)], [])
		read([latest])
		const retried = await saveTaskReminders(1, conflict.reminders, [])
		expect(retried.error).toBe('')
		expect(api.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/reminders', value: [latest]},
			{op: 'replace', path: '/reminders', value: []},
		])
	})

	it('does not retry a permission error', async () => {
		read(null)
		api.patch.mockRejectedValueOnce({status: 403})
		await expect(saveTaskReminders(1, [], [at(1)])).rejects.toMatchObject({status: 403})
		expect(api.read).toHaveBeenCalledOnce()
	})
})
