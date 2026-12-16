import {shallowMount} from '@vue/test-utils'
import type {ITask} from '@/modelTypes/ITask'
import {describe, expect, it, vi, beforeEach} from 'vitest'
import draggable from 'zhyswan-vuedraggable'

const updateBucket = vi.fn()
const updatePosition = vi.fn()
vi.mock('@/services/taskPosition', () => ({default: class {update = updatePosition}}))

const buckets = [
	{id: 1, title: 'First', position: 100, tasks: [], count: 0, limit: 0},
	{id: 2, title: 'Second', position: 200, tasks: [], count: 0, limit: 0},
	{id: 3, title: 'Third', position: 300, tasks: [], count: 0, limit: 0},
]

vi.mock('@/stores/kanban', () => ({
	useKanbanStore: () => ({
		buckets,
		isLoading: false,
		updateBucket,
		getBucketById: (id: number) => buckets.find(b => b.id === id),
		setBucketById: vi.fn(),
		setTaskInBucket: vi.fn(),
		loadBucketsForProject: vi.fn(),
		loadNextTasksForBucket: vi.fn(),
	}),
}))

vi.mock('@/stores/projects', () => ({
	useProjectStore: () => ({
		projects: {
			1: {
				id: 1,
				title: 'Test',
				views: [{id: 10, viewKind: 'kanban', bucketConfigurationMode: 'manual'}],
			},
		},
		hasProjects: true,
	}),
}))

vi.mock('@/stores/base', () => ({
	useBaseStore: () => ({currentProject: {id: 1, maxPermission: 2}}),
}))

vi.mock('@/stores/tasks', () => ({
	useTaskStore: () => ({isLoading: false, setDraggedTask: vi.fn()}),
}))

vi.mock('@/stores/auth', () => ({
	useAuthStore: () => ({settings: {frontendSettings: {alwaysShowBucketTaskCount: false}}}),
}))

vi.mock('@/services/savedFilter', () => ({
	isSavedFilter: () => false,
	useSavedFilter: () => ({filter: {value: null}}),
}))

vi.mock('@vueuse/router', () => ({
	useRouteQuery: () => ({value: undefined}),
}))

vi.mock('vue-router', () => ({
	useRouter: () => ({push: vi.fn(), currentRoute: {value: {fullPath: '/'}}}),
}))

vi.mock('vue-i18n', async importOriginal => ({
	...await importOriginal<typeof import('vue-i18n')>(),
	useI18n: () => ({t: (key: string) => key}),
}))

import ProjectKanban from './ProjectKanban.vue'

function mountKanban() {
	return shallowMount(ProjectKanban, {
		props: {
			isLoadingProject: false,
			projectId: 1,
			viewId: 10,
		},
		global: {
			mocks: {$t: (key: string) => key},
			stubs: {
				ProjectWrapper: {template: '<div><slot name="default"/></div>'},
			},
		},
	})
}

function dragEndEvent(bucketId: string) {
	const item = document.createElement('li')
	item.dataset.bucketId = bucketId
	// The DOM index sortable reports does not have to be a valid bucket index
	return {item, newIndex: 42}
}

describe('ProjectKanban', () => {
	beforeEach(() => updateBucket.mockClear())

	it('saves the position of the dropped bucket', () => {
		const wrapper = mountKanban()

		wrapper.findComponent(draggable).vm.$emit('end', dragEndEvent('2'))

		expect(updateBucket).toHaveBeenCalledWith(expect.objectContaining({
			id: 2,
			position: 200,
		}))
	})

	it('adjusts a zero-position neighbour with only its position record', async () => {
		const rows = buckets[0].tasks as ITask[]
		rows.push(...[10, 11].map(id => ({id, title: 'stale', position: 0, bucketId: 1}) as ITask))
		try {
			const wrapper = mountKanban()
			const state = (wrapper.vm.$ as unknown as {setupState: {updateTaskPosition(event: unknown): Promise<void>}}).setupState
			await state.updateTaskPosition({item: {dataset: {taskId: '10'}}, to: {dataset: {bucketIndex: '0'}}})
			expect(updatePosition).toHaveBeenCalledTimes(2)
			const [next] = updatePosition.mock.calls[1]
			expect(next).toMatchObject({taskId: 11, projectViewId: 10})
			expect(next).not.toHaveProperty('title')
			expect(next.position).toBeGreaterThan(0)
		} finally {
			rows.length = 0
		}
	})

	it('does nothing when the dropped bucket is gone', () => {
		const wrapper = mountKanban()

		wrapper.findComponent(draggable).vm.$emit('end', dragEndEvent('42'))

		expect(updateBucket).not.toHaveBeenCalled()
	})
})
