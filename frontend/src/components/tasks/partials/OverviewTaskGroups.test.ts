import {flushPromises, shallowMount} from '@vue/test-utils'
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import type {ITask} from '@/modelTypes/ITask'
import OverviewTaskGroups from './OverviewTaskGroups.vue'
import SingleTaskInProject from './SingleTaskInProject.vue'
import {error, success} from '@/message'

const move = vi.hoisted(() => vi.fn())
vi.mock('@/client/generated', async original => ({
	...await original<typeof import('@/client/generated')>(),
	tasksTasktraceMove: move,
}))
vi.mock('@/message', () => ({error: vi.fn(), success: vi.fn(), getErrorText: (cause: Error) => cause.message}))
vi.mock('@/stores/projects', () => ({
	useProjectStore: () => ({
		projects: {
			1: {id: 1, maxPermission: 2, views: [{id: 11, viewKind: 'list'}]},
			2: {id: 2, maxPermission: 2, views: [{id: 22, viewKind: 'list'}]},
		},
	}),
}))

function dragAcrossProjects() {
	const tasks = [{id: 1, projectId: 1, title: '个人任务'}, {id: 2, projectId: 2, title: '团队任务'}] as ITask[]
	const wrapper = shallowMount(OverviewTaskGroups, {props: {tasks, ancestors: []}, global: {stubs: {RouterLink: true}}})
	const target = wrapper.get('[data-overview-task="2"]').element
	vi.spyOn(document, 'elementFromPoint').mockReturnValue(target)
	wrapper.findAllComponents(SingleTaskInProject)[0].vm.$emit('taskPointerDown', {
		task: tasks[0],
		event: {button: 0, isPrimary: true, pointerType: 'mouse', pointerId: 4, clientX: 5, clientY: 5, currentTarget: {setPointerCapture: vi.fn(), hasPointerCapture: () => false}},
	})
	window.dispatchEvent(new PointerEvent('pointermove', {pointerId: 4, buttons: 1, clientX: 80, clientY: 90}))
	window.dispatchEvent(new PointerEvent('pointerup', {pointerId: 4, clientX: 80, clientY: 90}))
	return wrapper
}

describe('overview drag into a shared task', () => {
	beforeEach(() => {
		vi.clearAllMocks()
		vi.stubGlobal('confirm', vi.fn())
		move.mockReset().mockRejectedValueOnce({status: 409, code: 4100, detail: '请确认后再移动。'})
	})
	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
	})

	it('preserves the target project and parent across the confirmed retry', async () => {
		const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
		const wrapper = dragAcrossProjects()
		await flushPromises()
		expect(confirm).toHaveBeenCalledOnce()
		expect(confirm.mock.calls[0][0]).toContain('个人任务')
		expect(confirm.mock.calls[0][0]).toContain('团队任务')
		const request = {path: {task: 1}, body: {project_id: 2, parent_id: 2, before_task_id: 0, project_view_id: 22}, throwOnError: true}
		expect(move).toHaveBeenNthCalledWith(1, request)
		expect(move).toHaveBeenNthCalledWith(2, {...request, headers: {'X-TaskTrace-Confirm-Share': true}})
		expect(wrapper.emitted('taskMoved')).toHaveLength(1)
		expect(success).toHaveBeenCalledOnce()
		expect(error).not.toHaveBeenCalled()
		wrapper.unmount()
	})

	it('stops after cancel and restores the drag state', async () => {
		const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
		const wrapper = dragAcrossProjects()
		await flushPromises()
		expect(confirm).toHaveBeenCalledOnce()
		expect(move).toHaveBeenCalledOnce()
		expect(wrapper.emitted('taskMoved')).toBeUndefined()
		expect(wrapper.find('.is-drag-source').exists()).toBe(false)
		expect(wrapper.find('.is-task-drop-target').exists()).toBe(false)
		expect(success).not.toHaveBeenCalled()
		expect(error).not.toHaveBeenCalled()
		wrapper.unmount()
	})
})
