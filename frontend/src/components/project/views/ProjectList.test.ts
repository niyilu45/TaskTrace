import {shallowMount, flushPromises} from '@vue/test-utils'
import {describe, expect, it, vi, beforeEach} from 'vitest'
import {nextTick, ref} from 'vue'
import SingleTaskInProject from '@/components/tasks/partials/SingleTaskInProject.vue'

import type {ITask} from '@/modelTypes/ITask'

const {moveTask} = vi.hoisted(() => ({moveTask: vi.fn()}))

const allTasks = ref<ITask[]>([])

vi.mock('@/client/generated', async original => ({
	...await original<typeof import('@/client/generated')>(),
	tasksTasktraceMove: moveTask,
}))
vi.mock('@/message', () => ({success: vi.fn(), error: vi.fn()}))

vi.mock('@/composables/useTaskList', () => ({
	useTaskList: () => ({
		tasks: allTasks,
		loading: ref(false),
		totalPages: ref(1),
		currentPage: ref(1),
		loadTasks: vi.fn(),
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

describe('ProjectList', () => {
	beforeEach(() => {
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
