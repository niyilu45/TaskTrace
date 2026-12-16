import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {enableAutoUnmount, flushPromises, shallowMount} from '@vue/test-utils'
import {createPinia} from 'pinia'
import TaskModel from '@/models/task'
import TaskReminderModel from '@/models/taskReminder'
import Reminders from '@/components/tasks/partials/Reminders.vue'
import PercentDoneSelect from '@/components/tasks/partials/PercentDoneSelect.vue'
import Description from '@/components/tasks/partials/Description.vue'
import TaskDetailView from './TaskDetailView.vue'

const mocks = vi.hoisted(() => ({
	patch: vi.fn(), latest: vi.fn(), error: vi.fn(), success: vi.fn(),
	read: vi.fn(), replace: vi.fn(), upload: vi.fn(), updateBucket: vi.fn(), reminders: vi.fn(),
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
vi.mock('@/helpers/saveTaskReminders', () => ({saveTaskReminders: mocks.reminders}))
vi.mock('@/client/generated', async original => ({
	...await original<typeof import('@/client/generated')>(),
	patchTasksRead: mocks.patch,
	tasksRead: mocks.latest,
}))
vi.mock('@/message', async original => ({
	...await original<typeof import('@/message')>(),
	error: mocks.error, success: mocks.success,
}))
vi.mock('@/helpers/playPop', () => ({playPopSound: vi.fn()}))
vi.mock('@/services/task', () => ({default: class {get = mocks.read}}))
vi.mock('@/helpers/attachments', async original => ({
	...await original<typeof import('@/helpers/attachments')>(),
	uploadFile: mocks.upload,
}))
vi.mock('@/stores/kanban', () => ({useKanbanStore: () => ({setTaskInBucket: mocks.updateBucket, ensureTaskIsInCorrectBucket: mocks.updateBucket})}))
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
			stubs: {CustomTransition: {template: '<slot />'}, Icon: true, Modal: true, XButton: true, RouterLink: true, 'i18n-t': true},
			directives: {tooltip: () => {}, shortcut: () => {}, cy: () => {}},
		},
	})
}

describe('task detail navigation', () => {
	it('updates only status and reloads a concurrent change without touching the description', async () => {
		mocks.read.mockResolvedValueOnce(new TaskModel({id: 1, maxPermission: 1, description: 'draft'}))
		mocks.patch.mockRejectedValueOnce({status: 422})
		mocks.latest.mockResolvedValueOnce({data: {status: 'hold', done: false, description: 'another'}})
		const wrapper = open()
		await flushPromises()
		await wrapper.get('.task-status-select').setValue('doing')
		await flushPromises()
		expect(mocks.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/status', value: 'to-do'}, {op: 'replace', path: '/status', value: 'doing'},
		])
		expect(wrapper.getComponent(Description).props('modelValue')).toMatchObject({status: 'hold', description: 'draft'})
		expect(mocks.error).toHaveBeenCalledWith({message: expect.stringContaining('任务状态未保存')})
	})

	it('checks the previous percentage and displays the latest percentage on conflict', async () => {
		mocks.read.mockResolvedValueOnce(new TaskModel({id: 1, maxPermission: 1, percentDone: 0.3}))
		mocks.patch.mockRejectedValueOnce({status: 422})
		mocks.latest.mockResolvedValueOnce({data: {percent_done: 0.5}})
		const wrapper = open()
		await flushPromises()
		wrapper.getComponent(PercentDoneSelect).vm.$emit('update:modelValue', 0.9)
		await flushPromises()
		expect(mocks.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/percent_done', value: 0.3}, {op: 'replace', path: '/percent_done', value: 0.9},
		])
		expect(wrapper.getComponent(PercentDoneSelect).props('modelValue')).toBe(0.5)
		expect(mocks.error).toHaveBeenCalledWith({message: expect.stringContaining('完成度未保存')})
	})

	it.each([{repeatAfter: 86400}, {repeatMode: 1 as const}])('keeps the rescheduled occurrence after marking a repeating task done (%j)', async repeat => {
		mocks.read.mockResolvedValueOnce(new TaskModel({id: 1, maxPermission: 1, ...repeat}))
		mocks.latest.mockResolvedValueOnce({data: {done_at: '0001-01-01T00:00:00Z'}})
		const due = '2030-03-01T12:00:00Z'
		mocks.patch.mockResolvedValueOnce({data: {status: 'to-do', done: false, due_date: due, reminders: [{reminder: due}]}})
		const wrapper = open()
		await flushPromises()
		await wrapper.get('.button--mark-done').trigger('click')
		await flushPromises()
		expect(mocks.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/status', value: 'to-do'},
			{op: 'test', path: '/done_at', value: '0001-01-01T00:00:00Z'},
			{op: 'replace', path: '/status', value: 'done'},
		])
		expect(wrapper.getComponent(Description).props('modelValue')).toMatchObject({
			status: 'to-do', done: false, dueDate: new Date(due), reminders: [{reminder: new Date(due)}],
		})
	})

	it('keeps the confirmed reminder as the baseline and reports a failed save separately', async () => {
		const old = new TaskReminderModel({reminder: new Date('2030-03-01T00:00:00Z')})
		mocks.read.mockResolvedValueOnce(new TaskModel({id: 1, maxPermission: 1, reminders: [old]}))
		const wrapper = open()
		await flushPromises()
		let fail!: () => void
		mocks.reminders.mockReturnValueOnce(new Promise((_, reject) => {fail = () => reject({status: 403})}))
		const editor = wrapper.getComponent(Reminders)
		editor.vm.$emit('update:modelValue', [])
		await flushPromises()
		expect(mocks.reminders).toHaveBeenCalledWith(1, [old], [])
		expect(editor.props('disabled')).toBe(true)
		expect(wrapper.text()).toContain('正在保存提醒')
		fail()
		await flushPromises()
		expect(editor.props('disabled')).toBe(false)
		expect(editor.props('modelValue')).toEqual([old])
		expect(wrapper.get('[role=alert]').text()).toContain('没有写入权限')
	})

	it('ignores a delayed reminder save result after switching to a different task', async () => {
		const previous = new TaskReminderModel({reminder: new Date('2030-03-01T00:00:00Z')})
		mocks.read.mockResolvedValueOnce(new TaskModel({id: 1, maxPermission: 1, reminders: [previous]}))
		const wrapper = open()
		await flushPromises()
		let finish!: () => void
		mocks.reminders.mockReturnValueOnce(new Promise(resolve => {finish = () => resolve({reminders: [previous], error: '旧任务冲突'})}))
		wrapper.getComponent(Reminders).vm.$emit('update:modelValue', [])
		await wrapper.setProps({taskId: 2})
		await flushPromises()
		finish()
		await flushPromises()
		expect(wrapper.text()).not.toContain('旧任务冲突')
		expect(wrapper.findComponent(Reminders).exists()).toBe(false)
		expect(wrapper.getComponent(Description).props('modelValue').id).toBe(2)
	})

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
