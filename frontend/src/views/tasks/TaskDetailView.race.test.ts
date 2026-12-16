import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {enableAutoUnmount, flushPromises, shallowMount} from '@vue/test-utils'
import {createPinia} from 'pinia'
import TaskModel from '@/models/task'
import TaskReminderModel from '@/models/taskReminder'
import Datepicker from '@/components/input/Datepicker.vue'
import RepeatAfter from '@/components/tasks/partials/RepeatAfter.vue'
import Reminders from '@/components/tasks/partials/Reminders.vue'
import PercentDoneSelect from '@/components/tasks/partials/PercentDoneSelect.vue'
import Description from '@/components/tasks/partials/Description.vue'
import TaskDetailView from './TaskDetailView.vue'

const mocks = vi.hoisted(() => ({
	legacy: vi.fn(), shortcuts: vi.fn(), patch: vi.fn(), latest: vi.fn(), error: vi.fn(), success: vi.fn(),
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
vi.mock('@/components/input/Datepicker.vue', () => ({default: {name: 'Datepicker', props: ['modelValue']}}))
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
vi.mock('@/services/task', () => ({default: class {get = mocks.read; update = mocks.legacy}}))
vi.mock('@/helpers/attachments', async original => ({
	...await original<typeof import('@/helpers/attachments')>(),
	uploadFile: mocks.upload,
}))
vi.mock('@/stores/kanban', () => ({useKanbanStore: () => ({setTaskInBucket: mocks.updateBucket, ensureTaskIsInCorrectBucket: mocks.updateBucket})}))
vi.mock('@/composables/useTasktraceTaskChanges', () => ({useTasktraceTaskChanges: vi.fn()}))
vi.mock('@/composables/useTaskDetailShortcuts', () => ({useTaskDetailShortcuts: mocks.shortcuts}))
vi.mock('@/composables/useTitle', () => ({useTitle: vi.fn()}))
vi.mock('@/helpers/scrollIntoView', () => ({scrollIntoView: vi.fn()}))

enableAutoUnmount(afterEach)
beforeEach(() => {
	vi.clearAllMocks()
	mocks.latest.mockReset()
	mocks.patch.mockReset()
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

describe('task detail field edits', () => {
	const due = '2027-03-06T06:30:00Z'
	const changed = '2027-03-07T06:30:00Z'
	function fields() {
		mocks.read.mockResolvedValueOnce(new TaskModel({id: 1, maxPermission: 1, dueDate: new Date(due), description: 'local', repeatAfter: 86400}))
		return open()
	}

	it('does not perform a whole task save when Ctrl+S is pressed with no staged dates', async () => {
		const wrapper = fields()
		await flushPromises()
		mocks.shortcuts.mock.calls[0][0].onSave()
		await flushPromises()
		expect(mocks.legacy).not.toHaveBeenCalled()
		expect(mocks.patch).not.toHaveBeenCalled()
		expect(wrapper.getComponent(Description).props('modelValue')).toMatchObject({description: 'local'})
	})

	it('only writes the selected date and ignores unrelated fields in the receipt', async () => {
		const wrapper = fields()
		await flushPromises()
		mocks.latest.mockResolvedValueOnce({data: {due_date: due, title: 'Other'}})
		mocks.patch.mockResolvedValueOnce({data: {due_date: changed, description: 'remote', title: 'Other'}})
		const picker = wrapper.getComponent(Datepicker)
		picker.vm.$emit('update:modelValue', new Date(changed))
		await flushPromises()
		expect(mocks.patch).not.toHaveBeenCalled()
		picker.vm.$emit('closeOnChange', false)
		await flushPromises()
		expect(mocks.legacy).not.toHaveBeenCalled()
		expect(mocks.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/due_date', value: due},
			{op: 'replace', path: '/due_date', value: new Date(changed).toISOString()},
		])
		expect(wrapper.getComponent(Description).props('modelValue')).toMatchObject({dueDate: new Date(changed), description: 'local'})
	})

	it('displays a competing due date without replacing it or losing local text', async () => {
		const wrapper = fields()
		await flushPromises()
		mocks.latest.mockResolvedValueOnce({data: {due_date: changed, description: 'remote'}})
		const picker = wrapper.getComponent(Datepicker)
		picker.vm.$emit('update:modelValue', null)
		picker.vm.$emit('closeOnChange', false)
		await flushPromises()
		expect(mocks.patch).not.toHaveBeenCalled()
		expect(mocks.error).toHaveBeenCalledWith({message: expect.stringContaining('已修改')})
		expect(wrapper.getComponent(Description).props('modelValue')).toMatchObject({dueDate: new Date(changed), description: 'local'})
	})

	it('tests both schedule fields when changing repeat mode and ignores stale title data', async () => {
		const wrapper = fields()
		await flushPromises()
		mocks.latest.mockResolvedValueOnce({data: {repeat_after: 86400, repeat_mode: 0}})
		mocks.patch.mockResolvedValueOnce({data: {repeat_after: 86400, repeat_mode: 1, title: 'Other'}})
		wrapper.getComponent(RepeatAfter).vm.$emit('update:modelValue', {repeatMode: 1, repeatAfter: {type: 'days', amount: 1}})
		await flushPromises()
		expect(mocks.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/repeat_mode', value: 0},
			{op: 'test', path: '/repeat_after', value: 86400},
			{op: 'replace', path: '/repeat_mode', value: 1},
		])
		expect(wrapper.getComponent(Description).props('modelValue')).toMatchObject({repeatMode: 1, description: 'local'})
	})

	it('does not apply a previous field save to an already reopened card', async () => {
		const wrapper = fields()
		await flushPromises()
		let finish!: () => void
		mocks.latest.mockResolvedValueOnce({data: {due_date: due}})
		mocks.patch.mockReturnValueOnce(new Promise(resolve => {finish = () => resolve({data: {due_date: changed}})}))
		const picker = wrapper.getComponent(Datepicker)
		picker.vm.$emit('update:modelValue', new Date(changed))
		picker.vm.$emit('closeOnChange', false)
		await flushPromises()
		await wrapper.setProps({taskId: 2})
		await flushPromises()
		await wrapper.setProps({taskId: 1})
		await flushPromises()
		finish()
		await flushPromises()
		expect(wrapper.getComponent(Description).props('modelValue')).toMatchObject({id: 1, dueDate: null})
	})
})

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
