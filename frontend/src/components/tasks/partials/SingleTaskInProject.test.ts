import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {enableAutoUnmount, flushPromises, shallowMount} from '@vue/test-utils'
import SingleTaskInProject from './SingleTaskInProject.vue'
import FancyCheckbox from '@/components/input/FancyCheckbox.vue'
import TaskModel from '@/models/task'

const api = vi.hoisted(() => ({
	read: vi.fn(), patch: vi.fn(), priority: vi.fn(), success: vi.fn(), error: vi.fn(),
	toggleFavorite: vi.fn(), local: true,
}))
vi.mock('@/client/generated', async original => ({...await original<typeof import('@/client/generated')>(), tasksRead: api.read, patchTasksRead: api.patch, tasksPersonalPriorityUpdate: api.priority}))
vi.mock('@/helpers/tasktraceUndo', () => ({undoGroupHeaders: () => ({})}))
vi.mock('@/helpers/tasktraceLocal', () => ({get isLocalBuild() { return api.local }}))
vi.mock('@/helpers/time/formatDate', () => ({formatDisplayDate: vi.fn(), formatISO: vi.fn(), formatDateLong: vi.fn()}))
vi.mock('@/helpers/playPop', () => ({playPopSound: vi.fn()}))
vi.mock('@/message', () => ({error: api.error, success: api.success}))
vi.mock('@/stores/tasks', () => ({useTaskStore: () => ({toggleFavorite: api.toggleFavorite})}))
vi.mock('@/stores/base', () => ({useBaseStore: () => ({})}))
vi.mock('@/stores/projects', () => ({useProjectStore: () => ({projects: {}})}))
vi.mock('vue-router', async original => ({...await original<typeof import('vue-router')>(), useRouter: () => ({})}))
vi.mock('vue-i18n', async original => ({...await original<typeof import('vue-i18n')>(), useI18n: () => ({t: (key: string) => key})}))
vi.mock('@/composables/useGlobalNow', () => ({useGlobalNow: () => ({now: {value: new Date()}})}))
vi.mock('@/components/tasks/partials/Labels.vue', () => ({default: {}}))
vi.mock('@/components/tasks/partials/TaskGlanceTooltip.vue', () => ({default: {}}))
vi.mock('@/components/tasks/partials/DeferTask.vue', () => ({default: {}}))
vi.mock('@/components/tasks/partials/CommentCount.vue', () => ({default: {}}))
vi.mock('@/components/tasks/partials/AssigneeList.vue', () => ({default: {}}))
vi.mock('@/components/tasks/partials/ChecklistSummary.vue', () => ({default: {}}))
vi.mock('@/components/misc/Popup.vue', () => ({default: {}}))

const doneAt = '2030-02-01T09:00:00Z'
const zero = '0001-01-01T00:00:00Z'
const done = {id: 4, status: 'done', done: true, done_at: doneAt, repeat_mode: 0, repeat_after: 0}

function open(fields: Partial<TaskModel> = {}) {
	return shallowMount(SingleTaskInProject, {
		props: {theTask: new TaskModel({id: 4, projectId: 1, status: 'doing', title: 'original', priority: 3, ...fields})},
		global: {mocks: {$t: (key: string) => key}, directives: {tooltip: {}}, stubs: {Icon: true, RouterLink: true}},
	})
}

enableAutoUnmount(afterEach)
beforeEach(() => {
	vi.resetAllMocks()
	api.local = true
})
afterEach(() => { vi.useRealTimers() })

describe('inline task list actions', () => {
	it('updates only status and re-reads a competing status after a failed precondition', async () => {
		const view = open()
		api.patch.mockRejectedValueOnce({status: 412})
		api.read.mockResolvedValueOnce({data: {status: 'hold', title: 'not edited here'}})
		await view.get('[aria-label="任务状态"]').setValue('done')
		await flushPromises()
		expect(api.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/status', value: 'doing'}, {op: 'replace', path: '/status', value: 'done'},
		])
		expect(view.emitted('taskUpdated')?.[0][0]).toMatchObject({status: 'hold', done: false, title: 'original'})
		expect(api.error).toHaveBeenCalledWith({message: expect.stringContaining('最新状态')})
	})

	it('undoes a checkbox back to the original status and checks the completed occurrence', async () => {
		vi.useFakeTimers({toFake: ['setTimeout', 'clearTimeout']})
		const view = open({status: 'hold'})
		api.patch.mockResolvedValueOnce({data: done})
		view.getComponent(FancyCheckbox).vm.$emit('update:modelValue', true)
		await vi.advanceTimersByTimeAsync(300)
		await flushPromises()
		expect(api.patch.mock.calls[0][0].body[0].value).toBe('hold')
		const action = api.success.mock.calls[0][1][0]
		api.read.mockResolvedValueOnce({data: done})
		api.patch.mockResolvedValueOnce({data: {status: 'hold', done_at: zero}})
		await action.callback()
		expect(api.patch.mock.calls[1][0].body).toEqual([
			{op: 'test', path: '/status', value: 'done'},
			{op: 'test', path: '/done_at', value: doneAt},
			{op: 'test', path: '/repeat_mode', value: 0},
			{op: 'test', path: '/repeat_after', value: 0},
			{op: 'replace', path: '/status', value: 'hold'},
		])
		expect(view.getComponent(FancyCheckbox).props('modelValue')).toBe(false)
	})

	it('unchecks immediately and does not undo over another edit or on a different task', async () => {
		const view = open({status: 'done', done: true})
		api.patch.mockResolvedValueOnce({data: {status: 'to-do', done_at: zero}})
		view.getComponent(FancyCheckbox).vm.$emit('update:modelValue', false)
		await flushPromises()
		expect(api.patch.mock.calls[0][0].body[1].value).toBe('to-do')
		const action = api.success.mock.calls[0][1][0]
		await view.setProps({theTask: new TaskModel({id: 9, title: 'Next'})})
		api.read.mockResolvedValueOnce({data: {status: 'doing', done_at: zero, repeat_mode: 0, repeat_after: 0}})
		await action.callback()
		expect(api.read.mock.calls[0][0].path.task).toBe(4)
		expect(api.patch).toHaveBeenCalledOnce()
		expect(view.emitted('taskUpdated')).toHaveLength(1)
		expect(api.error).toHaveBeenCalledWith({message: expect.stringContaining('无法撤销')})
	})

	it('preserves a rescheduled occurrence and offers no inverse that could advance it again', async () => {
		vi.useFakeTimers({toFake: ['setTimeout', 'clearTimeout']})
		const view = open({repeatMode: 1})
		api.read.mockResolvedValueOnce({data: {status: 'doing', done_at: zero}})
		api.patch.mockResolvedValueOnce({data: {status: 'to-do', done: false, done_at: doneAt, due_date: doneAt, repeat_mode: 1}})
		view.getComponent(FancyCheckbox).vm.$emit('update:modelValue', true)
		await vi.advanceTimersByTimeAsync(300)
		await flushPromises()
		expect(api.patch.mock.calls[0][0].body[1]).toEqual({op: 'test', path: '/done_at', value: zero})
		expect(view.emitted('taskUpdated')?.[0][0]).toMatchObject({status: 'to-do', done: false, dueDate: new Date(doneAt)})
		expect(api.success).toHaveBeenCalledWith({message: expect.stringContaining('全局撤销')})
	})

	it('handles failure before the animation delay without a rejected background promise', async () => {
		const view = open()
		api.patch.mockRejectedValueOnce({status: 403})
		view.getComponent(FancyCheckbox).vm.$emit('update:modelValue', true)
		await flushPromises()
		expect(api.error).toHaveBeenCalledOnce()
		expect(view.getComponent(FancyCheckbox).props('modelValue')).toBe(false)
		expect(view.emitted('taskUpdated')).toBeUndefined()
	})

	it('updates personal priority despite shared content being read-only, confirming a lost response', async () => {
		const view = open()
		await view.setProps({canMarkAsDone: false})
		api.priority.mockRejectedValueOnce(new TypeError('Failed to fetch'))
		api.read.mockResolvedValueOnce({data: {priority: 9}})
		await view.get('[aria-label="任务优先级"]').setValue('1')
		await flushPromises()
		expect(api.priority.mock.calls[0][0].body).toEqual({priority: 1})
		expect(api.patch).not.toHaveBeenCalled()
		expect(view.emitted('taskUpdated')?.[0][0]).toMatchObject({priority: 9})
		expect(api.error).not.toHaveBeenCalled()
	})

	it('only patches priority on the non-local path', async () => {
		api.local = false
		const view = open()
		api.read.mockResolvedValueOnce({data: {priority: 3}})
		api.patch.mockResolvedValueOnce({data: {priority: 9, title: 'another'}})
		await view.get('[aria-label="任务优先级"]').setValue('1')
		await flushPromises()
		expect(api.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/priority', value: 3}, {op: 'replace', path: '/priority', value: 9},
		])
		expect(view.emitted('taskUpdated')?.[0][0]).toMatchObject({priority: 9, title: 'original'})
	})

	it('ignores an older favorite response and reports the next failed write', async () => {
		const view = open()
		let finish!: () => void
		api.toggleFavorite.mockReturnValueOnce(new Promise(resolve => {finish = () => resolve({id: 4, isFavorite: true})}))
		await view.get('.favorite').trigger('click')
		await view.setProps({theTask: new TaskModel({id: 5})})
		finish()
		await flushPromises()
		expect(view.emitted('taskUpdated')).toBeUndefined()
		api.toggleFavorite.mockRejectedValueOnce(new Error('offline'))
		await view.get('.favorite').trigger('click')
		await flushPromises()
		expect(api.error).toHaveBeenCalledOnce()
		expect(view.get('.favorite').classes()).not.toContain('is-favorite')
	})
})
