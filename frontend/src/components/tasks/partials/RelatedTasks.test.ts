import {beforeEach, describe, expect, it, vi} from 'vitest'
import {flushPromises, mount} from '@vue/test-utils'
import RelatedTasks from './RelatedTasks.vue'
import {tasksCreate, tasksRelationsCreate, tasksRead, patchTasksRead} from '@/client/generated'
import {taskHierarchySpan, TASK_DEPTH_MESSAGE} from '@/helpers/taskHierarchyDepth'

vi.mock('@/client/generated', () => ({tasksCreate: vi.fn(), tasksRelationsCreate: vi.fn(), patchTasksRead: vi.fn(), tasksRead: vi.fn()}))
vi.mock('@/helpers/playPop', () => ({playPopSound: vi.fn()}))
vi.mock('@/services/task', () => ({default: class {loading = false}}))
const relationService = vi.hoisted(() => ({remove: vi.fn(), create: vi.fn()}))
vi.mock('@/services/taskRelation', () => ({default: class {loading = false; delete = relationService.remove; create = relationService.create}}))
const taskStore = vi.hoisted(() => ({createNewTask: vi.fn(), delete: vi.fn()}))
vi.mock('@/stores/tasks', () => ({useTaskStore: () => taskStore}))
vi.mock('@/stores/projects', () => ({useProjectStore: () => ({projects: {}})}))
vi.mock('@/stores/auth', () => ({useAuthStore: () => ({settings: {frontendSettings: {defaultTaskRelationType: 'subtask'}}})}))
vi.mock('vue-router', () => ({useRoute: () => ({name: 'task.detail', fullPath: '/tasks/42'})}))
vi.mock('vue-i18n', async original => ({...(await original<typeof import('vue-i18n')>()), useI18n: () => ({t: (key: string) => key})}))
vi.mock('@/helpers/tasktraceLocal', () => ({isLocalBuild: true}))
vi.mock('@/helpers/taskHierarchyDepth', () => ({taskHierarchySpan: vi.fn(async () => 1), createSubtaskRequestKey: () => crypto.randomUUID(), MAX_TASK_DEPTH: 5, TASK_DEPTH_MESSAGE: '最多五级'}))
vi.mock('@/helpers/tasktraceUndo', () => ({useTasktraceUndoGuard: vi.fn(), undoGroupHeaders: () => ({})}))
vi.mock('@/message', () => ({error: vi.fn(), success: vi.fn(), getErrorText: (cause: Error & {response?: {data?: {message?: string}}}) => cause.response?.data?.message || cause.message}))

const global = {stubs: {XButton: true, Icon: true, Multiselect: {name: 'Multiselect', emits: ['create'], template: '<button class="quick-create" @click="$emit(\'create\', \'Quick child\')">Create</button>'}, FancyCheckbox: true, QuickAddMagic: true, Modal: {name: 'Modal', props: ['enabled'], emits: ['submit'], template: '<div v-if="enabled"><slot name="header" /><slot name="text" /><button class="confirm-delete" @click="$emit(\'submit\')">Confirm</button></div>'}, RouterLink: {template: '<a><slot /></a>'}}, mocks: {$t: (key: string) => key}, directives: {focus: {}, tooltip: {}}}

beforeEach(() => {
	vi.clearAllMocks()
	vi.mocked(taskHierarchySpan).mockReset().mockResolvedValue(1)
})

describe('conditional related task edits', () => {
	function open() {
		const child = {id: 99, title: 'Before', projectId: 7, status: 'doing', done: false}
		return mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true, initialRelatedTasks: {subtask: [child as never]}}, global})
	}

	it('keeps a competing subtask rename visible until the user chooses a new name', async () => {
		const wrapper = open()
		await wrapper.get('[aria-label="修改子任务名称：Before"]').trigger('click')
		await wrapper.get('#subtask-rename-99').setValue('Mine')
		vi.mocked(patchTasksRead).mockRejectedValueOnce({status: 412})
		vi.mocked(tasksRead).mockResolvedValueOnce({data: {title: 'Other'}} as never)
		await wrapper.get('.subtask-rename').trigger('submit')
		await flushPromises()
		expect(vi.mocked(patchTasksRead).mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/title', value: 'Before'}, {op: 'replace', path: '/title', value: 'Mine'},
		])
		expect(wrapper.get('#subtask-rename-99').element).toHaveProperty('value', 'Mine')
		expect(wrapper.get('[role=alert]').text()).toContain('Other')
		vi.mocked(patchTasksRead).mockResolvedValueOnce({data: {title: 'Mine'}} as never)
		await wrapper.get('.subtask-rename').trigger('submit')
		await flushPromises()
		expect(vi.mocked(patchTasksRead).mock.calls[1][0].body?.[0].value).toBe('Other')
		expect(wrapper.text()).toContain('Mine')
		wrapper.unmount()
	})

	it('checks the original status and never submits an old title when ticking a child', async () => {
		const wrapper = open()
		vi.mocked(patchTasksRead).mockRejectedValueOnce({status: 422})
		vi.mocked(tasksRead).mockResolvedValueOnce({data: {status: 'hold', done: false, title: 'Another title'}} as never)
		wrapper.getComponent({name: 'FancyCheckbox'}).vm.$emit('update:modelValue', true)
		await flushPromises()
		expect(vi.mocked(patchTasksRead).mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/status', value: 'doing'}, {op: 'replace', path: '/status', value: 'done'},
		])
		expect(wrapper.text()).toContain('已加载最新状态')
		expect(wrapper.getComponent({name: 'FancyCheckbox'}).props('modelValue')).toBe(false)
		vi.mocked(patchTasksRead).mockResolvedValueOnce({data: {status: 'done', done: true}} as never)
		wrapper.getComponent({name: 'FancyCheckbox'}).vm.$emit('update:modelValue', true)
		await flushPromises()
		expect(vi.mocked(patchTasksRead).mock.calls[1][0].body?.[0].value).toBe('hold')
		expect(wrapper.getComponent({name: 'FancyCheckbox'}).props('modelValue')).toBe(true)
		wrapper.unmount()
	})
})

describe('atomic subtask creation', () => {
	it('guides an existing personal subtask to the overview instead of sharing it through relations', async () => {
		const message = '移动后会共享任务。请在概览中确认后再移动。'
		relationService.create.mockRejectedValueOnce({response: {status: 409, data: {code: 4100, message}}})
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true}, global})
		await flushPromises()
		await wrapper.get('#showRelatedTasksFormButton').trigger('click')
		wrapper.getComponent({name: 'Multiselect'}).vm.$emit('update:modelValue', {id: 99, title: '个人任务'})
		await wrapper.get('.field.has-addons.mbe-4 x-button-stub').trigger('click')
		await flushPromises()
		expect(relationService.create).toHaveBeenCalledOnce()
		expect(wrapper.text()).toContain(message)
		expect(wrapper.text()).not.toContain('请检查权限后重试')
		wrapper.unmount()
	})

	it('deletes a subtask entity instead of unlinking it into a standalone task', async () => {
		taskStore.delete.mockResolvedValueOnce({})
		const child = {id: 99, title: 'Delete this child', projectId: 7, done: false}
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true, initialRelatedTasks: {subtask: [child as never]}}, global})
		await flushPromises()
		await wrapper.get('[aria-label="删除子任务：Delete this child"]').trigger('click')
		expect(wrapper.text()).toContain('子任务会被删除，不会变成独立事项')
		await wrapper.get('.confirm-delete').trigger('click')
		await flushPromises()
		expect(taskStore.delete).toHaveBeenCalledWith(expect.objectContaining({id: 99}))
		expect(relationService.remove).not.toHaveBeenCalled()
		expect(wrapper.text()).not.toContain('Delete this child')
		wrapper.unmount()
	})

	it('keeps a denied deletion in the list and displays the permission error', async () => {
		taskStore.delete.mockRejectedValueOnce(new Error('没有删除该协作任务的写权限'))
		const child = {id: 99, title: 'Keep this child', projectId: 7, done: false}
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true, initialRelatedTasks: {subtask: [child as never]}}, global})
		await flushPromises()
		await wrapper.get('[aria-label="删除子任务：Keep this child"]').trigger('click')
		await wrapper.get('.confirm-delete').trigger('click')
		await flushPromises()
		expect(wrapper.text()).toContain('Keep this child')
		expect(wrapper.text()).toContain('没有删除该协作任务的写权限')
		expect(relationService.remove).not.toHaveBeenCalled()
		wrapper.unmount()
	})

	it('labels unlinking a parent explicitly and does not delete the parent entity', async () => {
		relationService.remove.mockResolvedValueOnce({})
		const parent = {id: 41, title: 'Parent task', projectId: 7, done: false}
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true, initialRelatedTasks: {parenttask: [parent as never]}}, global})
		await flushPromises()
		await wrapper.get('[aria-label="移除关联：Parent task"]').trigger('click')
		expect(wrapper.text()).toContain('只移除所选关联，事项内容仍会保留')
		await wrapper.get('.confirm-delete').trigger('click')
		await flushPromises()
		expect(taskStore.delete).not.toHaveBeenCalled()
		expect(relationService.remove).toHaveBeenCalledWith(expect.objectContaining({taskId: 42, otherTaskId: 41, relationKind: 'parenttask'}))
		wrapper.unmount()
	})

	it('also passes the parent through quick-add relation creation without a second relation request', async () => {
		taskStore.createNewTask.mockResolvedValueOnce({id: 100, title: 'Quick child', projectId: 7})
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true}, global})
		await flushPromises()
		await wrapper.get('#showRelatedTasksFormButton').trigger('click')
		await wrapper.get('.quick-create').trigger('click')
		await flushPromises()
		expect(taskStore.createNewTask).toHaveBeenCalledWith(
			{title: 'Quick child', projectId: 7, parentTaskId: 42},
			expect.objectContaining({'Idempotency-Key': expect.any(String)}),
			{},
		)
		expect(tasksRelationsCreate).not.toHaveBeenCalled()
		expect(wrapper.text()).toContain('子任务已添加')
		wrapper.unmount()
	})

	it('creates the child and parent relation in one request', async () => {
		vi.mocked(tasksCreate).mockResolvedValueOnce({data: {id: 99, title: 'Member child'}} as never)
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true}, global})
		await flushPromises()
		await wrapper.get('#subtask-title-42').setValue('  Member child  ')
		await wrapper.get('.subtask-quick-add').trigger('submit')
		await flushPromises()
		expect(tasksCreate).toHaveBeenCalledWith(expect.objectContaining({path: {project: 7}, body: expect.objectContaining({title: 'Member child', parent_task_id: 42})}))
		expect(tasksRelationsCreate).not.toHaveBeenCalled()
		expect(wrapper.text()).toContain('子任务已添加')
		expect(wrapper.get('#subtask-title-42').element).toHaveProperty('value', '')
		wrapper.unmount()
	})

	it('preserves the title and explains permission denial without reporting partial creation', async () => {
		vi.mocked(tasksCreate).mockRejectedValueOnce(new Error('该共享任务为仅读权限，请联系所属人开放写权限。'))
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true}, global})
		await flushPromises()
		await wrapper.get('#subtask-title-42').setValue('Member child')
		await wrapper.get('.subtask-quick-add').trigger('submit')
		await flushPromises()
		expect(wrapper.text()).toContain('该共享任务为仅读权限')
		expect(wrapper.text()).not.toContain('事项已创建')
		expect(wrapper.get('#subtask-title-42').element).toHaveProperty('value', 'Member child')
		expect(tasksRelationsCreate).not.toHaveBeenCalled()
		expect(tasksCreate).toHaveBeenCalledTimes(1)
		wrapper.unmount()
	})

	it('does not apply a completed creation to another task opened meanwhile', async () => {
		let finish!: (value: never) => void
		vi.mocked(tasksCreate).mockImplementationOnce(() => new Promise<never>(resolve => { finish = resolve }))
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true}, global})
		await flushPromises()
		await wrapper.get('#subtask-title-42').setValue('Original child')
		await wrapper.get('.subtask-quick-add').trigger('submit')
		await flushPromises()
		await wrapper.setProps({taskId: 43})
		finish({data: {id: 99, title: 'Original child'}} as never)
		await flushPromises()
		expect(wrapper.text()).not.toContain('Original child')
		expect(wrapper.text()).not.toContain('子任务已添加')
		wrapper.unmount()
	})
	it('submits without waiting for the optional hierarchy display and shows the server depth error', async () => {
		vi.mocked(taskHierarchySpan).mockImplementationOnce(() => new Promise(() => {}))
		vi.mocked(tasksCreate).mockRejectedValueOnce({status: 409, code: 4090})
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true}, global})
		const input = wrapper.get('#subtask-title-42')
		expect(input.attributes('disabled')).toBeUndefined()
		await input.setValue('Depth test')
		await wrapper.get('.subtask-quick-add').trigger('submit')
		await flushPromises()
		expect(tasksCreate).toHaveBeenCalledTimes(1)
		expect(wrapper.text()).toContain(TASK_DEPTH_MESSAGE)
		expect(input.element).toHaveProperty('value', 'Depth test')
		wrapper.unmount()
	})

	it('uses one key for a transient retry and a fresh key for the next child with the same title', async () => {
		vi.mocked(tasksCreate)
			.mockRejectedValueOnce({status: 503})
			.mockResolvedValueOnce({data: {id: 101, title: 'Child'}} as never)
			.mockResolvedValueOnce({data: {id: 102, title: 'Child'}} as never)
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true}, global})
		const input = wrapper.get('#subtask-title-42')
		const form = wrapper.get('.subtask-quick-add')
		await input.setValue('Child')
		await form.trigger('submit')
		await vi.waitFor(() => expect(input.element).toHaveProperty('value', ''))
		const key = new Headers(vi.mocked(tasksCreate).mock.calls[0][0].headers as HeadersInit).get('Idempotency-Key')
		expect(key).toMatch(/^[0-9a-f-]{36}$/i)
		expect(new Headers(vi.mocked(tasksCreate).mock.calls[1][0].headers as HeadersInit).get('Idempotency-Key')).toBe(key)
		await input.setValue('Child')
		await form.trigger('submit')
		await flushPromises()
		expect(new Headers(vi.mocked(tasksCreate).mock.calls[2][0].headers as HeadersInit).get('Idempotency-Key')).not.toBe(key)
		expect(wrapper.findAll('.tasks .task')).toHaveLength(2)
		wrapper.unmount()
	})

	it('ignores overlapping submission and renders a child already returned by refresh only once', async () => {
		let finish!: (value: never) => void
		vi.mocked(tasksCreate).mockImplementationOnce(() => new Promise<never>(resolve => { finish = resolve }))
		const wrapper = mount(RelatedTasks, {props: {taskId: 42, projectId: 7, editEnabled: true}, global})
		await wrapper.get('#subtask-title-42').setValue('Child')
		await wrapper.get('.subtask-quick-add').trigger('submit')
		await wrapper.get('.subtask-quick-add').trigger('submit')
		const child = {id: 99, title: 'Child', projectId: 7, done: false}
		await wrapper.setProps({initialRelatedTasks: {subtask: [child as never]}})
		finish({data: {id: 99, title: 'Child'}} as never)
		await flushPromises()
		expect(tasksCreate).toHaveBeenCalledTimes(1)
		expect(wrapper.findAll('.tasks .task')).toHaveLength(1)
		wrapper.unmount()
	})

})
