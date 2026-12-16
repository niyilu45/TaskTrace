import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {useTaskDragToProject} from './useTaskDragToProject'

const api = vi.hoisted(() => ({
	move: vi.fn(), patch: vi.fn(), clear: vi.fn(), error: vi.fn(), notify: vi.fn(),
	task: {id: 7, projectId: 2, title: 'stale', description: 'old', done: false}, local: true,
}))
vi.mock('vue-i18n', () => ({useI18n: () => ({t: (key: string) => key})}))
vi.mock('@/message', () => ({success: vi.fn(), error: api.error}))
vi.mock('@/stores/tasks', () => ({useTaskStore: () => ({draggedTask: api.task, setDraggedTask: api.clear})}))
vi.mock('@/stores/projects', () => ({useProjectStore: () => ({projects: {3: {id: 3, title: 'Dest', views: [{viewKind: 'kanban', id: 11}, {viewKind: 'list', id: 12}]}}})}))
vi.mock('@/helpers/tasktraceLocal', () => ({get isLocalBuild() {return api.local}}))
vi.mock('@/helpers/tasktraceTaskEvents', () => ({publishTasktraceTaskChanges: api.notify}))
vi.mock('@/helpers/saveTaskFields', () => ({saveTaskFields: api.patch}))
vi.mock('@/client/generated', () => ({tasksTasktraceMove: api.move}))

const event = {originalEvent: new MouseEvent('mouseup', {clientX: 12, clientY: 14})}
const original = document.elementsFromPoint
beforeEach(() => {
	vi.clearAllMocks()
	api.local = true
	const target = document.createElement('div')
	target.dataset.projectId = '3'
	document.elementsFromPoint = () => [target]
})
afterEach(() => { document.elementsFromPoint = original })

describe('sidebar project changes', () => {
	it('moves the subtree without sending the stale task', async () => {
		const remove = vi.fn()
		const result = await useTaskDragToProject().handleTaskDropToProject(event, remove)
		expect(result.moved).toBe(true)
		expect(api.move).toHaveBeenCalledWith({
			path: {task: 7}, throwOnError: true,
			body: {project_id: 3, project_view_id: 12, parent_id: 0, before_task_id: 0},
		})
		expect(remove).toHaveBeenCalledWith(api.task, 3)
		expect(api.notify).toHaveBeenCalledWith([{task_id: 7, project_id: 2}, {task_id: 7, project_id: 3}])
		expect(api.clear).toHaveBeenCalledWith(null)
	})

	it('keeps the original row after a denied tree move', async () => {
		const remove = vi.fn()
		api.move.mockRejectedValueOnce({status: 403})
		expect((await useTaskDragToProject().handleTaskDropToProject(event, remove)).moved).toBe(false)
		expect(remove).not.toHaveBeenCalled()
		expect(api.notify).not.toHaveBeenCalled()
		expect(api.error).toHaveBeenCalledOnce()
		expect(api.clear).toHaveBeenCalledWith(null)
	})

	it('checks the old project for the generic editor', async () => {
		api.local = false
		api.patch.mockResolvedValueOnce({conflict: true})
		expect((await useTaskDragToProject().handleTaskDropToProject(event)).moved).toBe(false)
		expect(api.patch).toHaveBeenCalledWith(7, {project_id: 2}, {project_id: 3})
		expect(api.move).not.toHaveBeenCalled()
		expect(api.notify).not.toHaveBeenCalled()
	})
})
