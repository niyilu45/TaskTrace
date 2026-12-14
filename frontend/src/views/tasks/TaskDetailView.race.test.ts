import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {enableAutoUnmount, flushPromises, shallowMount} from '@vue/test-utils'
import {createPinia} from 'pinia'
import TaskModel from '@/models/task'
import Description from '@/components/tasks/partials/Description.vue'
import TaskDetailView from './TaskDetailView.vue'

const mocks = vi.hoisted(() => ({
	read: vi.fn(), replace: vi.fn(), upload: vi.fn(), updateBucket: vi.fn(),
}))
vi.mock('vue-router', async original => ({
	...await original<typeof import('vue-router')>(),
	useRouter: () => ({options: {history: {state: {}}}, replace: mocks.replace}),
	useRoute: () => ({hash: ''}),
	onBeforeRouteLeave: vi.fn(),
}))
vi.mock('vue-i18n', async original => ({
	...await original<typeof import('vue-i18n')>(),
	useI18n: () => ({t: (key: string) => key}),
}))
vi.mock('@/components/tasks/partials/Comments.vue', () => ({default: {}}))
vi.mock('@/components/input/Reactions.vue', () => ({default: {}}))
vi.mock('@/components/tasks/partials/Attachments.vue', () => ({default: {}}))
vi.mock('@/components/tasks/partials/RelatedTasks.vue', () => ({default: {}}))
vi.mock('@/components/tasks/partials/TeamCollaboration.vue', () => ({default: {}}))
vi.mock('@/components/tasks/partials/TaskMarkdownExport.vue', () => ({default: {}}))
vi.mock('@/components/input/Datepicker.vue', () => ({default: {}}))
vi.mock('@/components/time-tracking/TaskTimeTracking.vue', () => ({default: {}}))
vi.mock('@/components/input/ColorPicker.vue', () => ({default: {}}))
vi.mock('vuemoji-picker', () => ({VuemojiPicker: {}}))
vi.mock('@/services/task', () => ({default: class {get = mocks.read}}))
vi.mock('@/helpers/attachments', async original => ({
	...await original<typeof import('@/helpers/attachments')>(),
	uploadFile: mocks.upload,
}))
vi.mock('@/stores/kanban', () => ({useKanbanStore: () => ({setTaskInBucket: mocks.updateBucket})}))
vi.mock('@/composables/useTasktraceTaskChanges', () => ({useTasktraceTaskChanges: vi.fn()}))
vi.mock('@/composables/useTaskDetailShortcuts', () => ({useTaskDetailShortcuts: vi.fn()}))
vi.mock('@/composables/useTitle', () => ({useTitle: vi.fn()}))
vi.mock('@/helpers/scrollIntoView', () => ({scrollIntoView: vi.fn()}))

enableAutoUnmount(afterEach)
beforeEach(() => {
	vi.clearAllMocks()
	mocks.read.mockReset().mockImplementation(({id}) => Promise.resolve(new TaskModel({id, title: 'Task ' + id})))
})

function open() {
	return shallowMount(TaskDetailView, {
		props: {taskId: 1},
		global: {
			plugins: [createPinia()],
			mocks: {$t: (key: string) => key},
			stubs: {Icon: true, Modal: true, XButton: true, RouterLink: true, 'i18n-t': true},
			directives: {tooltip: () => {}, shortcut: () => {}, cy: () => {}},
		},
	})
}

describe('task detail navigation', () => {
	it.each([403, 404])('ignores stale HTTP %i after switching tasks', async status => {
		let fail!: () => void
		mocks.read.mockReturnValueOnce(new Promise((_, reject) => {fail = () => reject({response: {status}})}))
		const wrapper = open()
		await wrapper.setProps({taskId: 2})
		await flushPromises()
		fail()
		await flushPromises()
		expect(mocks.replace).not.toHaveBeenCalled()
		expect(wrapper.getComponent(Description).props('modelValue').id).toBe(2)
	})

	it('does not display old details while a new task is loading', async () => {
		const wrapper = open()
		await flushPromises()
		expect(wrapper.getComponent(Description).props('modelValue').id).toBe(1)
		let finish!: () => void
		mocks.read.mockReturnValueOnce(new Promise(resolve => {finish = () => resolve(new TaskModel({id: 2}))}))
		await wrapper.setProps({taskId: 2})
		expect(wrapper.findComponent(Description).exists()).toBe(false)
		finish()
		await flushPromises()
		expect(wrapper.getComponent(Description).props('modelValue').id).toBe(2)
	})

	it('lets the user retry a failed read without displaying a previous task', async () => {
		const wrapper = open()
		await flushPromises()
		mocks.read.mockRejectedValueOnce(new Error('offline'))
		await wrapper.setProps({taskId: 2})
		await flushPromises()
		expect(wrapper.findComponent(Description).exists()).toBe(false)
		await wrapper.get('[role=alert] button').trigger('click')
		await flushPromises()
		expect(wrapper.getComponent(Description).props('modelValue').id).toBe(2)
	})

	it('does not upload a delayed clipboard conversion to the newly opened task', async () => {
		const wrapper = open()
		await flushPromises()
		const upload = wrapper.getComponent(Description).props('attachmentUpload')
		await wrapper.setProps({taskId: 2})
		await flushPromises()
		await expect(upload(new File(['image'], 'one.png'), vi.fn())).rejects.toThrow('任务已切换')
		expect(mocks.upload).not.toHaveBeenCalled()
	})

	it('keeps the current task attachment and resolves the editor callback once', async () => {
		mocks.upload.mockResolvedValueOnce([{id: 8, taskId: 1, file: {name: 'one.png'}}])
		const wrapper = open()
		await flushPromises()
		const upload = wrapper.getComponent(Description).props('attachmentUpload')
		const receive = vi.fn()
		const url = await upload(new File(['image'], 'one.png'), receive)
		expect(receive).toHaveBeenCalledExactlyOnceWith(url)
		expect(url).toContain('/tasks/1/attachments/8')
		expect(wrapper.getComponent(Description).props('modelValue').attachments).toHaveLength(1)
		expect(mocks.updateBucket).toHaveBeenCalledOnce()
	})

	it('ignores outdated failures even after switching back to the same task', async () => {
		let fail!: () => void
		mocks.read.mockReturnValueOnce(new Promise((_, reject) => {fail = () => reject({response: {status: 404}})}))
		const wrapper = open()
		await wrapper.setProps({taskId: 2})
		await wrapper.setProps({taskId: 1})
		await flushPromises()
		fail()
		await flushPromises()
		expect(mocks.replace).not.toHaveBeenCalled()
		expect(wrapper.getComponent(Description).props('modelValue').id).toBe(1)
	})

	it('does not append a previous description upload to another task', async () => {
		let finish!: () => void
		mocks.upload.mockReturnValueOnce(new Promise(resolve => {finish = () => resolve([{id: 7, taskId: 1, file: {name: 'one.png'}}])}))
		const wrapper = open()
		await flushPromises()
		const upload = wrapper.getComponent(Description).props('attachmentUpload')
		const pending = upload(new File(['image'], 'one.png'), vi.fn())
		await wrapper.setProps({taskId: 2})
		await flushPromises()
		finish()
		await pending
		expect(wrapper.getComponent(Description).props('modelValue').attachments).toEqual([])
		expect(mocks.updateBucket).not.toHaveBeenCalled()
	})
})
