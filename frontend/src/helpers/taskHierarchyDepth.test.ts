import {beforeEach, describe, expect, it, vi} from 'vitest'
import {tasksRead} from '@/client/generated'
import {taskHierarchySpan} from './taskHierarchyDepth'
vi.mock('@/client/generated', () => ({tasksRead: vi.fn()}))
describe('task hierarchy display', () => {
	beforeEach(() => vi.clearAllMocks())
	it('counts the current task and its ancestors up to level five', async () => {
		vi.mocked(tasksRead).mockImplementation(async ({path}) => ({data: {id: path.task, related_tasks: {parenttask: path.task > 1 ? [{id: path.task - 1}] : []}}}) as never)
		expect(await taskHierarchySpan(1)).toBe(1)
		expect(await taskHierarchySpan(5)).toBe(5)
		expect(await taskHierarchySpan(4)).toBe(4)
	})
	it('checks the longest parent path and traverses subtrees in the other direction', async () => {
		vi.mocked(tasksRead).mockImplementation(async ({path}) => ({data: {related_tasks: {parenttask: path.task > 1 ? [{id: 1}, {id: path.task - 1}] : [], subtask: path.task < 5 ? [{id: path.task + 1}] : []}}}) as never)
		expect(await taskHierarchySpan(5)).toBe(5)
		expect(await taskHierarchySpan(1, 'subtask')).toBe(5)
	})
	it('reports read errors and bounds legacy cycles', async () => {
		vi.mocked(tasksRead).mockRejectedValueOnce(new Error('offline'))
		await expect(taskHierarchySpan(1)).rejects.toThrow('offline')
		vi.mocked(tasksRead).mockImplementation(async () => ({data: {related_tasks: {parenttask: [{id: 1}]}}}) as never)
		expect(await taskHierarchySpan(1)).toBe(5)
	})
})