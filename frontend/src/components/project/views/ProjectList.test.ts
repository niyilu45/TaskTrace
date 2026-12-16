import {shallowMount, flushPromises} from '@vue/test-utils'
import {describe, expect, it, vi, beforeEach, afterEach} from 'vitest'
import {nextTick, ref} from 'vue'
import SingleTaskInProject from '@/components/tasks/partials/SingleTaskInProject.vue'

import type {ITask} from '@/modelTypes/ITask'
import {error, success} from '@/message'

const {moveTask, reload} = vi.hoisted(() => ({moveTask: vi.fn(), reload: vi.fn()}))

const allTasks = ref<ITask[]>([])

vi.mock('@/client/generated', async original => ({
	...await original<typeof import('@/client/generated')>(),
	tasksTasktraceMove: moveTask,
}))
vi.mock('@/message', () => ({success: vi.fn(), error: vi.fn(), getErrorText: (cause: Error) => cause.message}))

vi.mock('@/composables/useTaskList', () => ({
	useTaskList: () => ({
		tasks: allTasks,
		loading: ref(false),
		totalPages: ref(1),
		currentPage: ref(1),
		loadTasks: reload,
		params: ref({}),
		sortByParam: ref({position: 'asc'}),
	}),
}))

vi.mock('@/composables/useTaskDragToProject', () => ({
	useTaskDragToProject: () => ({
		handleTaskDropToProject: async () => ({moved: false, targetProjectId: null}),
	}),
}))

vi.mock('@/stores/base', () => ({
	useBaseStore: () => ({
		currentProject: {id: 1, maxPermission: 2},
		setHasTasks: vi.fn(),
	}),
}))

vi.mock('@/stores/tasks', () => ({
	useTaskStore: () => ({setDraggedTask: vi.fn()}),
}))

vi.mock('@/services/savedFilter', () => ({
	isSavedFilter: () => false,
	useSavedFilter: () => ({filter: ref(null)}),
}))

vi.mock('vue-i18n', async importOriginal => ({
	...await importOriginal<typeof import('vue-i18n')>(),
	useI18n: () => ({t: (key: string) => key}),
}))

import ProjectList from './ProjectList.vue'

function makeTask(id: number, position: number): ITask {
	return {id, title: `Task ${id}`, position} as ITask
}

async function mountList() {
	const wrapper = shallowMount(ProjectList, {
		props: {
			isLoadingProject: false,
			projectId: 1,
			viewId: 10,
		},
		global: {
			mocks: {$t: (key: string) => key},
			stubs: {
				Card: {template: '<div><slot /></div>'},
				ProjectWrapper: {template: '<div><slot name="default"/></div>'},
			},
		},
	})

	allTasks.value = [makeTask(1, 100), makeTask(2, 200), makeTask(3, 300)]
	await nextTick()

	return wrapper
}

const shareWarning = {status: 409, code: 4100, detail: '请在概览中确认后再移动。'}

async function dropInside() {
	const wrapper = await mountList()
	const rows = wrapper.findAllComponents(SingleTaskInProject)
	rows[1].vm.$emit('taskDragStart', {task: allTasks.value[1]})
	rows[2].vm.$emit('taskDrop', {task: allTasks.value[2], zone: 'inside'})
	rows[1].vm.$emit('taskDragEnd', {event: {}})
	return wrapper
}

describe('ProjectList', () => {
	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
	})
	beforeEach(() => {
		vi.clearAllMocks()
		vi.stubGlobal('confirm', vi.fn())
		allTasks.value = []
		moveTask.mockReset()
		moveTask.mockResolvedValue(undefined)
	})

	it('saves the position of the dropped task', async () => {
		const wrapper = await mountList()

		// The tree API addresses the same position (200, between 100 and 300)
		// with the next sibling's id, independently of DOM indices.
		const rows = wrapper.findAllComponents(SingleTaskInProject)
		rows[1].vm.$emit('taskDragStart', {task: allTasks.value[1]})
		rows[2].vm.$emit('taskDrop', {task: allTasks.value[2], zone: 'before'})
		await flushPromises()

		expect(moveTask).toHaveBeenCalledOnce()
		expect(moveTask).toHaveBeenCalledWith({
			path: {task: 2},
			body: {project_view_id: 10, parent_id: 0, before_task_id: 3},
		})
	})

	it('cancels a sharing move without changing the tree, reloading or notifying', async () => {
		const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
		moveTask.mockRejectedValueOnce(shareWarning)
		const wrapper = await dropInside()
		await flushPromises()
		expect(confirm).toHaveBeenCalledOnce()
		expect(moveTask).toHaveBeenCalledOnce()
		expect(reload).not.toHaveBeenCalled()
		expect(success).not.toHaveBeenCalled()
		expect(error).not.toHaveBeenCalled()
		expect(wrapper.findAllComponents(SingleTaskInProject).map(row => row.props('theTask').id)).toEqual([1, 2, 3])
		wrapper.unmount()
	})

	it('retries the exact move once with explicit consent even after dragend', async () => {
		const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
		moveTask.mockRejectedValueOnce(shareWarning)
		const wrapper = await dropInside()
		await flushPromises()
		expect(confirm).toHaveBeenCalledOnce()
		for (const label of ['Task 2', 'Task 3', '协作成员', '子任务', '进展', '评论', '遗留事项', '附件']) expect(confirm.mock.calls[0][0]).toContain(label)
		const request = {path: {task: 2}, body: {project_view_id: 10, parent_id: 3, before_task_id: 0}}
		expect(moveTask).toHaveBeenNthCalledWith(1, request)
		expect(moveTask).toHaveBeenNthCalledWith(2, {...request, headers: {'X-TaskTrace-Confirm-Share': true}})
		expect(reload).toHaveBeenCalledOnce()
		expect(success).toHaveBeenCalledOnce()
		expect(error).not.toHaveBeenCalled()
		wrapper.unmount()
	})

	it.each([true, false])('reports a forbidden cross-share move without further confirmation (after consent %s)', async afterConsent => {
		const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
		const detail = '不能将已有协作任务移入其他共享范围。'
		if (afterConsent) moveTask.mockRejectedValueOnce(shareWarning)
		moveTask.mockRejectedValueOnce({status: 409, code: 4091, detail})
		const wrapper = await dropInside()
		await flushPromises()
		expect(confirm).toHaveBeenCalledTimes(afterConsent ? 1 : 0)
		expect(moveTask).toHaveBeenCalledTimes(afterConsent ? 2 : 1)
		expect(success).not.toHaveBeenCalled()
		expect(error).toHaveBeenCalledWith({message: expect.stringContaining(detail)})
		wrapper.unmount()
	})

	it('does not ask about a previous project after switching views', async () => {
		const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
		let rejectMove!: (reason: unknown) => void
		moveTask.mockReturnValueOnce(new Promise<void>((_, reject) => { rejectMove = reject }))
		const wrapper = await dropInside()
		await wrapper.setProps({projectId: 2, viewId: 20})
		rejectMove(shareWarning)
		await flushPromises()
		expect(confirm).not.toHaveBeenCalled()
		expect(moveTask).toHaveBeenCalledOnce()
		expect(success).not.toHaveBeenCalled()
		expect(error).not.toHaveBeenCalled()
		wrapper.unmount()
	})

	it('does nothing when the dropped task is gone', async () => {
		const wrapper = await mountList()
		const rows = wrapper.findAllComponents(SingleTaskInProject)
		rows[1].vm.$emit('taskDragStart', {task: allTasks.value[1]})
		allTasks.value.splice(1, 1)
		rows[0].vm.$emit('taskDrop', {task: allTasks.value[0], zone: 'after'})
		await flushPromises()
		expect(moveTask).not.toHaveBeenCalled()
	})
})
