import {afterEach, beforeEach, describe, it, expect, expectTypeOf, vi} from 'vitest'
import {effectScope, ref} from 'vue'
import {flushPromises} from '@vue/test-utils'
import type {ITask} from '@/modelTypes/ITask'
import {useGanttTaskList, type UseGanttTaskListReturn} from './useGanttTaskList'
import type {Filters} from '@/composables/useRouteFilters'

interface TestFilters extends Filters {
	projectId: number
}

describe('useGanttTaskList return type', () => {
	it('should match interface', () => {
		type Result = ReturnType<typeof useGanttTaskList<TestFilters>>
		expectTypeOf<Result>().toEqualTypeOf<UseGanttTaskListReturn>()
	})
})


const api = vi.hoisted(() => ({list: vi.fn(), save: vi.fn(), error: vi.fn(), success: vi.fn()}))
vi.mock('@/services/taskCollection', () => ({default: class {getAll = api.list; totalPages = 1}}))
vi.mock('@/services/task', () => ({default: class {}}))
vi.mock('@/helpers/saveTaskFields', () => ({saveTaskFields: api.save}))
vi.mock('@/helpers/tasktraceLocal', () => ({isLocalBuild: true}))
vi.mock('@/stores/auth', () => ({useAuthStore: () => ({settings: {timezone: 'UTC'}})}))
vi.mock('@/stores/tasks', () => ({useTaskStore: () => ({lastUpdatedTask: null})}))
vi.mock('@/message', () => ({error: api.error, success: api.success}))

const a = '2030-02-01T00:00:00.000Z'
const b = '2030-02-02T00:00:00.000Z'
const c = '2030-02-03T00:00:00.000Z'
const d = '2030-02-04T00:00:00.000Z'
let scope: ReturnType<typeof effectScope>
function row(fields: Partial<ITask> = {}) {
	return {id: 5, projectId: 1, title: 'Before', startDate: new Date(a), endDate: null, dueDate: new Date(c), ...fields} as ITask
}
async function open(task = row()) {
	api.list.mockResolvedValueOnce([task])
	const list = scope.run(() => useGanttTaskList(
		ref({projectId: 1}),
		() => ({filter: '', filter_include_nulls: true, order_by: [], sort_by: [], s: ''}),
		ref(2),
	))!
	await flushPromises()
	return list
}
beforeEach(() => {
	vi.resetAllMocks()
	scope = effectScope()
})
afterEach(() => scope.stop())

describe('conditional Gantt date saves', () => {
	it('only sends real, changed endpoints, preserving unrelated edits and omitting a synthetic end', async () => {
		const {tasks, updateTask} = await open()
		api.save.mockResolvedValueOnce({data: {title: 'ignored', start_date: b}, conflict: false})
		await updateTask({id: 5, startDate: new Date(b), dueDate: new Date(c), title: 'not a date'})
		expect(api.save).toHaveBeenCalledWith(5, {start_date: a}, {start_date: b})
		expect(tasks.value.get(5)).toMatchObject({startDate: new Date(b), dueDate: new Date(c), endDate: null, title: 'Before'})
		await updateTask({id: 5, startDate: new Date(b)})
		expect(api.save).toHaveBeenCalledOnce()
	})

	it('persists both endpoints of a dateless bar as one conditional write', async () => {
		const {updateTask} = await open(row({startDate: null, dueDate: null}))
		api.save.mockResolvedValueOnce({data: {}, conflict: false})
		await updateTask({id: 5, startDate: new Date(b), endDate: new Date(d)})
		expect(api.save).toHaveBeenCalledWith(5, {start_date: null, end_date: null}, {start_date: b, end_date: d})
	})

	it('coalesces repeated drags and rolls back a failed later write only to the last confirmed date', async () => {
		const {tasks, updateTask} = await open()
		let finish!: () => void
		api.save.mockReturnValueOnce(new Promise(resolve => {finish = () => resolve({data: {due_date: b}, conflict: false})}))
			.mockRejectedValueOnce(new Error('offline'))
		const writes = [b, c, d].map(date => updateTask({id: 5, dueDate: new Date(date)}))
		expect(tasks.value.get(5)?.dueDate).toEqual(new Date(d))
		tasks.value.get(5)!.title = 'Changed separately'
		expect(api.save).toHaveBeenCalledOnce()
		finish()
		await Promise.all(writes)
		expect(api.save).toHaveBeenCalledTimes(2)
		expect(api.save).toHaveBeenLastCalledWith(5, {due_date: b}, {due_date: d})
		expect(tasks.value.get(5)).toMatchObject({dueDate: new Date(b), title: 'Changed separately'})
		expect(api.error).toHaveBeenCalledOnce()
	})

	it('shows the conflicting dates without reapplying a queued drag on top of them', async () => {
		const {tasks, updateTask} = await open()
		api.save.mockResolvedValueOnce({data: {due_date: b, title: 'not edited'}, conflict: true})
		await Promise.all([updateTask({id: 5, dueDate: new Date(a)}), updateTask({id: 5, dueDate: new Date(d)})])
		expect(api.save).toHaveBeenCalledOnce()
		expect(tasks.value.get(5)).toMatchObject({dueDate: new Date(b), title: 'Before'})
		expect(api.error).toHaveBeenCalledWith({message: expect.stringContaining('最新日期')})
		expect(api.success).not.toHaveBeenCalled()
	})

	it.each([true, false])('ignores a late result when a newer task snapshot was loaded (failed=%s)', async failed => {
		const {tasks, updateTask, loadTasks} = await open()
		let finish!: () => void
		api.save.mockReturnValueOnce(new Promise((resolve, reject) => {
			finish = () => failed ? reject(new Error('offline')) : resolve({data: {due_date: a}, conflict: false})
		}))
		const pending = updateTask({id: 5, dueDate: new Date(a)})
		api.list.mockResolvedValueOnce([row({title: 'Newer', dueDate: new Date(d)})])
		await loadTasks()
		finish()
		await pending
		expect(tasks.value.get(5)).toMatchObject({title: 'Newer', dueDate: new Date(d)})
	})

	it('does not restore removed tasks after a failed request', async () => {
		const {tasks, updateTask} = await open()
		api.save.mockRejectedValueOnce(new Error('offline'))
		const write = updateTask({id: 5, dueDate: null})
		tasks.value.delete(5)
		await write
		expect(tasks.value.size).toBe(0)
	})
})
