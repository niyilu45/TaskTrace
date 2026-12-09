import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {mount, flushPromises, type VueWrapper} from '@vue/test-utils'
import AddTask from './AddTask.vue'
import {undoBlockReason} from '@/helpers/tasktraceUndo'

const taskStore = vi.hoisted(() => ({isLoading: false, ensureLabelsExist: vi.fn(async () => []), createNewTasksBulk: vi.fn()}))
vi.mock('@/helpers/tasktraceLocal', () => ({isLocalBuild: true}))
vi.mock('vue-i18n', () => ({useI18n: () => ({t: (key: string) => key})}))
vi.mock('vue-router', () => ({useRouter: () => ({currentRoute: {value: {params: {projectId: '1'}}}})}))
vi.mock('@/stores/auth', () => ({useAuthStore: () => ({settings: {defaultProjectId: 1, frontendSettings: {quickAddMagicMode: 0}}})}))
vi.mock('@/stores/config', () => ({useConfigStore: () => ({concurrentWrites: 1})}))
vi.mock('@/stores/tasks', () => ({useTaskStore: () => taskStore}))
vi.mock('@/components/tasks/partials/QuickAddMagic.vue', () => ({default: {template: '<span />'}}))
vi.mock('@/helpers/parseSubtasksViaIndention', () => ({parseSubtasksViaIndention: (text: string) => text.split('\n').map((line, index) => ({
		title: line.trim(), project: null, parent: index ? 'Parent' : null, parentIndex: index ? 0 : null,
	}))}))
vi.mock('@/modules/quickAddMagic', () => ({getLabelsFromPrefix: () => []}))
vi.mock('@/services/taskRelation', () => ({default: class {}}))
vi.mock('@/models/taskRelation', () => ({default: class {constructor(data: object) {Object.assign(this, data)}}}))
vi.mock('@/message', () => ({error: vi.fn(), getErrorText: (failure: Error) => failure.message}))
vi.mock('@/client/generated', () => ({tasksRelationsCreate: vi.fn()}))
let wrapper: VueWrapper
beforeEach(() => { vi.clearAllMocks() })
afterEach(() => { wrapper?.unmount() })

describe('new task Undo protection', () => {
	it('keeps global Undo blocked while a draft is filled or its creation is pending', async () => {
		let finish!: (result: unknown) => void
		taskStore.createNewTasksBulk.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
		wrapper = mount(AddTask, {global: {mocks: {$t: (key: string) => key}, directives: {focus: () => {}}, stubs: {Icon: true, Expandable: true, XButton: {template: '<button><slot /></button>'}}}})
		await wrapper.get('textarea').setValue('Do not discard this draft')
		expect(undoBlockReason.value).toContain('新任务草稿')
		await wrapper.get('textarea').setValue('')
		expect(undoBlockReason.value).toBe('')
		await wrapper.get('textarea').setValue('Create me')
		await wrapper.get('button').trigger('click')
		await flushPromises()
		expect(wrapper.get('textarea').element.value).toBe('')
		expect(undoBlockReason.value).toContain('新任务草稿')
		finish({tasks: [{id: 10, title: 'Create me'}], error: null})
		await flushPromises()
		expect(undoBlockReason.value).toBe('')
	})

	it('does not treat whitespace-only input as an unsaved task draft', async () => {
		wrapper = mount(AddTask, {global: {mocks: {$t: (key: string) => key}, directives: {focus: () => {}}, stubs: {Icon: true, Expandable: true, XButton: {template: '<button><slot /></button>'}}}})
		await wrapper.get('textarea').setValue('   \n\t')
		expect(undoBlockReason.value).toBe('')
		expect(wrapper.get('button').attributes('disabled')).toBeDefined()
		await wrapper.get('button').trigger('click')
		expect(taskStore.createNewTasksBulk).not.toHaveBeenCalled()
	})
	it('keeps a committed parent and sibling when the user edits a failed child line', async () => {
		const parent = {id: 20, title: 'Parent', projectId: 1}
		const sibling = {id: 21, title: 'Sibling', projectId: 1, parentTaskId: 20}
		const revised = {id: 22, title: 'Revised', projectId: 1, parentTaskId: 20}
		taskStore.createNewTasksBulk.mockResolvedValueOnce({tasks: [parent, sibling, null], error: new Error('Invalid child')})
			.mockResolvedValueOnce({tasks: [parent, sibling, revised], error: null})
		wrapper = mount(AddTask, {global: {mocks: {$t: (key: string) => key}, directives: {focus: () => {}}, stubs: {Icon: true, Expandable: true, XButton: {template: '<button><slot /></button>'}}}})

		await wrapper.get('textarea').setValue('Parent\n  Sibling\n  Invalid')
		await wrapper.get('button').trigger('click')
		await flushPromises()
		expect(wrapper.get('textarea').element.value).toBe('Parent\n  Sibling\n  Invalid')
		const [original] = taskStore.createNewTasksBulk.mock.calls[0]
		await wrapper.get('textarea').setValue('Parent\n  Sibling\n  Revised')
		await wrapper.get('button').trigger('click')
		await flushPromises()

		const [retried] = taskStore.createNewTasksBulk.mock.calls[1]
		expect(retried[0]).toMatchObject({previous: parent, requestKey: original[0].requestKey})
		expect(retried[1]).toMatchObject({previous: sibling, requestKey: original[1].requestKey})
		expect(retried[2]).toMatchObject({previous: null, title: 'Revised', parentIndex: 0})
		expect(retried[2].requestKey).not.toBe(original[2].requestKey)
		expect(wrapper.emitted('tasksAdded')).toEqual([[[parent, sibling]], [[revised]]])
	})

})
