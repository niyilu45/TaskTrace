import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {flushPromises, mount, type VueWrapper} from '@vue/test-utils'
import {TaskSaveTimeoutError} from '@/helpers/taskSave'
import {taskAttachmentsDownload, taskAttachmentsList, taskAttachmentsUpload, taskCommentsCreate, taskCommentsDelete, taskCommentsList, taskCommentsUpdate, tasksPersonalPriorityUpdate, tasksRead, patchTasksRead} from '@/client/generated'
import SharedOutstanding from './SharedOutstanding.vue'
import {publishTasktraceTaskChanges} from '@/helpers/tasktraceTaskEvents'
import {readTaskHistory} from '@/helpers/sharedOutstanding'
import {dataUrlAsFile, fileAsDataUrl, readTaskTraceDraft, deleteTaskTraceDraft, writeTaskTraceDraft} from '@/helpers/tasktraceDraftCache'
import {fetchAttachmentBlobUrl} from '@/helpers/attachments'
import {autoSaveSettings} from '@/helpers/autoSave'

vi.mock('vue-i18n', async original => ({...await original<typeof import('vue-i18n')>(), useI18n: () => ({t: (key: string) => key})}))
vi.mock('@/client/generated', () => ({
	taskAttachmentsDownload: vi.fn(),
	taskAttachmentsList: vi.fn(),
	taskAttachmentsUpload: vi.fn(),
	taskCommentsCreate: vi.fn(),
	taskCommentsDelete: vi.fn(),
	taskCommentsList: vi.fn(),
	taskCommentsUpdate: vi.fn(),
	tasksPersonalPriorityUpdate: vi.fn(),
	tasksRead: vi.fn(),
	patchTasksRead: vi.fn(),
}))
vi.mock('@/message', () => ({getErrorText: (cause: {message?: string, detail?: string}) => cause.message || cause.detail || ''}))
vi.mock('@/helpers/autoSave', () => ({autoSaveSettings: {enabled: false}, useAutoSave: () => {}}))
vi.mock('@/helpers/tasktraceLocal', () => ({isLocalBuild: true}))
vi.mock('@/helpers/attachments', () => ({fetchAttachmentBlobUrl: vi.fn(async ({id}: {id: number}) => `blob:attachment-${id}`)}))
vi.mock('@/helpers/tasktraceDraftCache', () => ({
	readTaskTraceDraft: vi.fn(async () => null),
	writeTaskTraceDraft: vi.fn(async () => {}),
	deleteTaskTraceDraft: vi.fn(async () => {}),
	fileAsDataUrl: vi.fn(),
	dataUrlAsFile: vi.fn(),
}))
vi.mock('@/components/input/AsyncEditor', () => ({default: {
	props: ['modelValue'],
	emits: ['update:modelValue', 'save'],
	template: '<textarea class="mock-note-editor" :value="modelValue" @input="$emit(`update:modelValue`, $event.target.value)" @keydown.ctrl.enter.prevent="$emit(`save`)" />',
}}))
vi.mock('./ReadonlyRichText.vue', () => ({default: {props: ['html'], template: '<div class="rendered-outstanding" v-html="html" />'}}))

let wrapper: VueWrapper
let history: {id: number, comment: string}[]
let attachmentId: number
let root: HTMLDivElement
const priorityUpdate = vi.mocked(tasksPersonalPriorityUpdate)
const upload = vi.mocked(taskAttachmentsUpload)
const attachments = vi.mocked(taskAttachmentsList)
const update = vi.mocked(taskCommentsUpdate)
const create = vi.mocked(taskCommentsCreate)
const removeComment = vi.mocked(taskCommentsDelete)
const list = vi.mocked(taskCommentsList)
const shared = (items: string) => `<h3>TaskTrace 遗留事项清单</h3><ul>${items}</ul>`

async function open(disabled = false) {
	wrapper = mount(SharedOutstanding, {props: {taskId: 42, disabled}, attachTo: root, global: {stubs: {ReminderDetail: true}}})
	await flushPromises()
}

async function click(label: string) {
	const button = wrapper.findAll('button').find(button => button.text() === label)
	expect(button, `Missing button: ${label}`).toBeDefined()
	await button!.trigger('click')
	await flushPromises()
}

async function clickWithLateReceiptCheck(label: string) {
	vi.useFakeTimers()
	await click(label)
	await vi.runAllTimersAsync()
	vi.useRealTimers()
	await flushPromises()
}

async function refreshItem() {
	vi.useFakeTimers()
	vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
	publishTasktraceTaskChanges([{task_id: 42, project_id: 0}])
	await vi.advanceTimersByTimeAsync(400)
	vi.useRealTimers()
	await flushPromises()
}

async function startNew() {
	await click('新增遗留事项')
}

async function paste(...names: string[]) {
	const event = new Event('paste', {bubbles: true, cancelable: true})
	Object.defineProperty(event, 'clipboardData', {value: {items: names.map(name => ({kind: 'file', type: 'image/png', getAsFile: () => new File(['png'], name, {type: 'image/png'})}))}})
	wrapper.get('textarea').element.dispatchEvent(event)
	await flushPromises()
	return event
}

beforeEach(() => {
	vi.clearAllMocks()
	autoSaveSettings.enabled = false
	// The save-helper suite checks actual Web Crypto digests. Make this UI
	// suite's fake timers independent of the native crypto worker queue.
	vi.spyOn(crypto.subtle, 'digest').mockResolvedValue(new ArrayBuffer(32))
	vi.mocked(readTaskTraceDraft).mockResolvedValue(null)
	history = []
	attachmentId = 0
	attachments.mockResolvedValue({data: {items: [], total_pages: 1}} as never)
	root = document.createElement('div')
	document.body.appendChild(root)
	vi.stubGlobal('URL', class extends URL {
		static createObjectURL(file: File) { return `blob:${file.name}` }
		static revokeObjectURL = vi.fn()
	})
	list.mockImplementation(async () => ({data: {items: structuredClone(history), total_pages: 1}}) as never)
	create.mockImplementation(async ({body}) => {
		const note = {id: 1, comment: body.comment!}
		history.push(note)
		return {data: note} as never
	})
	update.mockImplementation(async ({body, path}) => {
		const note = history.find(note => note.id === path.commentid)!
		note.comment = body.comment!
		return {data: note} as never
	})
	removeComment.mockImplementation(async ({path}) => {
		history = history.filter(note => note.id !== path.commentid)
		return {data: {message: 'success'}} as never
	})
	vi.mocked(taskAttachmentsDownload).mockImplementation(async () => ({data: new Blob(['png'])}) as never)
	upload.mockImplementation(async () => ({data: {success: [{id: ++attachmentId}]}}) as never)
	priorityUpdate.mockImplementation(async ({body}) => ({data: {task_id: 42, priority: body.priority, outstanding_id: body.outstanding_id}}) as never)
})

afterEach(() => {
	wrapper?.unmount()
	root.remove()
	vi.useRealTimers()
	vi.unstubAllGlobals()
	vi.restoreAllMocks()
})

describe('concurrent outstanding item actions', () => {
	const time = '2026-12-18T08:00:00Z'
	const initial = `<li data-id="first" data-progress="30" data-reminder="${time}">第一条</li>`
	const progress = 'select[aria-label="第 1 条遗留事项的填写完成度"]'
	const mirror = {reminder: time}
	beforeEach(async () => {
		history = [{id: 1, comment: shared(initial)}]
		vi.mocked(tasksRead).mockResolvedValue({data: {reminders: [mirror]}} as never)
		vi.mocked(patchTasksRead).mockResolvedValue({} as never)
		await open()
	})

	it('leaves the task mirror alone when the checklist write fails', async () => {
		update.mockRejectedValueOnce({status: 403, message: 'read only'})
		await click('移除提醒')
		expect(update).toHaveBeenCalledTimes(1)
		expect(patchTasksRead).not.toHaveBeenCalled()
		expect(wrapper.text()).toContain('提醒保存失败')
	})

	it('does not remove a rescheduled reminder on a stale-list retry', async () => {
		update.mockImplementationOnce(async () => {
			history[0].comment = shared(initial.replace('data-progress', 'data-reminder-repeat="weekly" data-progress'))
			throw {status: 409, code: 4097}
		})
		await click('移除提醒')
		expect(update).toHaveBeenCalledTimes(1)
		expect(patchTasksRead).not.toHaveBeenCalled()
		expect(wrapper.text()).toContain('已修改')
	})

	it('checks newly arrived sibling reminders before removing a legacy mirror', async () => {
		history[0].comment = shared(initial + initial.replace('first', 'second').replace('00Z', '00.000Z'))
		await click('移除提醒')
		expect(update).toHaveBeenCalledTimes(1)
		expect(patchTasksRead).not.toHaveBeenCalled()
	})

	it('removes only one absolute mirror after the checklist was saved', async () => {
		const relative = {...mirror, relative_to: 'due_date', relative_period: 60}
		const previous = [relative, mirror, mirror]
		vi.mocked(tasksRead).mockResolvedValue({data: {reminders: previous}} as never)
		await click('移除提醒')
		expect(update.mock.invocationCallOrder[0]).toBeLessThan(vi.mocked(patchTasksRead).mock.invocationCallOrder[0])
		expect(patchTasksRead).toHaveBeenCalledWith(expect.objectContaining({body: [
			{op: 'test', path: '/reminders', value: previous},
			{op: 'replace', path: '/reminders', value: [relative, mirror]},
		]}))
	})

	it('reports a failed legacy cleanup separately from the successful edit', async () => {
		vi.mocked(patchTasksRead).mockRejectedValueOnce({status: 409})
		await click('移除提醒')
		expect(update).toHaveBeenCalledTimes(1)
		expect(history[0].comment).not.toContain('data-reminder')
		expect(wrapper.text()).toContain('旧提醒')
		expect(wrapper.text()).not.toContain('提醒保存失败')
		expect(wrapper.emitted('saved')).toHaveLength(1)
	})

	it('keeps a competing manual percentage, and allows an explicit retry after showing it', async () => {
		history[0].comment = shared(initial.replace('"30"', '"60"'))
		await wrapper.get(progress).setValue('70')
		await flushPromises()
		expect(update).not.toHaveBeenCalled()
		expect(wrapper.text()).toContain('已修改')
		expect((wrapper.get(progress).element as HTMLSelectElement).value).toBe('60')
		await wrapper.get(progress).setValue('70')
		await flushPromises()
		expect(update).toHaveBeenCalledTimes(1)
		expect(history[0].comment).toContain('data-progress="70"')
	})

	it('prevents a stale removal after a member changed only the manual percentage', async () => {
		history[0].comment = shared(initial.replace('"30"', '"60"'))
		await click('移除')
		expect(removeComment).not.toHaveBeenCalled()
		expect(update).not.toHaveBeenCalled()
		expect(wrapper.get('[role="alert"]').text()).toContain('已被修改')
	})

	it('retries removal after a format-only change and preserves a peer’s legacy sibling', async () => {
		const first = `<li data-id="first"><span data-tasktrace-outstanding-state="true" hidden data-progress="30" data-reminder="${time}"></span>第一条</li>`
		const second = `<li data-id="second" data-priority="3"><span data-tasktrace-outstanding-state="true" hidden data-done="true" data-completed-at="${time}" data-reminder="${time}" data-reminder-repeat="weekly" data-progress="50"></span>第二条</li>`
		removeComment.mockImplementationOnce(async () => {
			history[0].comment = shared(first + second)
			throw {status: 409, code: 4097}
		})
		await click('移除')
		expect(removeComment).toHaveBeenCalledOnce()
		expect(update).toHaveBeenCalledOnce()
		expect(history[0].comment).not.toContain('第一条')
		expect(history[0].comment).not.toContain('data-tasktrace-outstanding-state')
		const row = new DOMParser().parseFromString(history[0].comment, 'text/html').querySelector('li')!
		expect(row.innerHTML).toBe('第二条')
		expect(row.dataset).toMatchObject({id: 'second', priority: '3', done: 'true', completedAt: time, reminder: time, reminderRepeat: 'weekly', progress: '50'})
	})

	it('keeps a peer’s note and picture while retrying a rejected completion change', async () => {
		const content = '<img src="/api/v1/tasks/42/attachments/7"><aside data-tasktrace-outstanding-note="true" hidden><p>Peer note</p></aside>'
		update.mockImplementationOnce(async () => {
			history[0].comment = shared(initial.replace('</li>', content + '</li>'))
			throw {status: 409, code: 4097}
		})
		await wrapper.get('input[aria-label="完成第 1 条遗留事项"]').setValue(true)
		await flushPromises()
		expect(update).toHaveBeenCalledTimes(2)
		expect(history[0].comment).toContain('data-done="true"')
		expect(history[0].comment).toContain('data-progress="30"')
		expect(history[0].comment.match(/attachments\/7/g)).toHaveLength(1)
		expect(history[0].comment.match(/Peer note/g)).toHaveLength(1)
	})

	it('does not stamp a second completion when a member already completed the item', async () => {
		history[0].comment = shared(initial.replace('data-progress', `data-done="true" data-completed-at="${time}" data-progress`))
		await wrapper.get('input[aria-label="完成第 1 条遗留事项"]').setValue(true)
		await flushPromises()
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment).toContain(`data-completed-at="${time}"`)
	})
})

describe('shared reminders across devices', () => {
	const stamp = '2026-12-18T08:00:00Z'
	const sameStamp = '2026-12-18T16:00:00.0000000+08:00'
	const rule = {weekdays: [1, 5], startDate: '2026-12-18', endDate: '2026-12-28', time: '16:00', times: {1: '08:00'}}
	const weekly = JSON.stringify(rule)
	const equivalent = JSON.stringify({times: {5: '16:00', 1: '08:00'}, time: rule.time, startDate: rule.startDate, endDate: rule.endDate, weekdays: [5, 1, 5]}, null, 1)
	const row = (at = stamp, repeat = weekly, text = '事项') => `<li data-id="one" data-reminder="${at}" data-reminder-repeat='${repeat}'>${text}</li>`
	const editor = () => wrapper.getComponent({name: 'ReminderDetail'})
	const mirror = {reminder: sameStamp, repeat_rule: equivalent}

	beforeEach(async () => {
		history = [{id: 1, comment: shared(row())}]
		vi.mocked(tasksRead).mockResolvedValue({data: {reminders: [mirror]}} as never)
		vi.mocked(patchTasksRead).mockResolvedValue({} as never)
		await open()
	})

	it('clears an equivalent rule after a peer edits the row and preserves its new content', async () => {
		update.mockImplementationOnce(async () => {
			history[0].comment = shared(row(sameStamp, equivalent, '<p>同事改名</p><aside data-tasktrace-outstanding-note="true">备注</aside>'))
			throw {status: 409, code: 4097}
		})
		await click('移除提醒')
		expect(update).toHaveBeenCalledTimes(2)
		expect(history[0].comment).toContain('同事改名')
		expect(history[0].comment).toContain('备注')
		expect(history[0].comment).not.toContain('data-reminder')
		expect(patchTasksRead).toHaveBeenCalledWith(expect.objectContaining({body: [
			{op: 'test', path: '/reminders', value: [mirror]},
			{op: 'replace', path: '/reminders', value: []},
		]}))
	})

	it('keeps a mirror when a sibling has an equivalent schedule', async () => {
		vi.mocked(tasksRead).mockResolvedValue({data: {reminders: [{reminder: stamp, repeat_rule: weekly}]}} as never)
		history[0].comment = shared(row() + row(sameStamp, equivalent).replace('"one"', '"two"'))
		await click('移除提醒')
		expect(update).toHaveBeenCalledOnce()
		expect(patchTasksRead).not.toHaveBeenCalled()
	})

	it('leaves a task mirror alone when a rejected edit was already applied by a peer', async () => {
		vi.mocked(tasksRead).mockResolvedValue({data: {reminders: [{reminder: stamp, repeat_rule: weekly}]}} as never)
		update.mockImplementationOnce(async () => {
			history[0].comment = shared('<li data-id="one">已清除</li>')
			throw {status: 409, code: 4097}
		})
		await click('移除提醒')
		expect(update).toHaveBeenCalledOnce()
		expect(patchTasksRead).not.toHaveBeenCalled()
		expect(wrapper.text()).toContain('已清除')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
	})

	it('accepts a re-encoded receipt with an intervening peer edit after a lost reply', async () => {
		history[0].comment = shared('<li data-id="one">原文</li>')
		await refreshItem()
		update.mockImplementationOnce(async () => {
			history[0].comment = shared(row(sameStamp, equivalent, '新内容'))
			throw new TaskSaveTimeoutError()
		})
		editor().vm.$emit('update:modelValue', {reminder: new Date(stamp), repeatRule: weekly})
		await flushPromises()
		expect(update).toHaveBeenCalledOnce()
		expect(wrapper.text()).toContain('新内容')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
		expect(wrapper.emitted('saved')).toHaveLength(1)
	})

	async function openWeeklyEditor() {
		wrapper.unmount()
		wrapper = mount(SharedOutstanding, {props: {taskId: 42}, attachTo: root, global: {
			mocks: {$t: (key: string) => key},
			directives: {tooltip: () => {}},
			stubs: {
				Popup: {
					data: () => ({open: false}),
					methods: {
						toggle() { this.open = !this.open; this.$emit('update:open', this.open) },
					},
					template: '<div><slot name="trigger" :toggle="toggle" /><slot v-if="open" name="content" :is-open="open" :close="toggle" /></div>',
				},
				Card: {template: '<div><slot /></div>'},
				SimpleButton: {template: '<button><slot /></button>'},
				XButton: {template: '<button><slot /></button>'},
			},
		}})
		await flushPromises()
		await wrapper.get('.outstanding-actions button').trigger('click')
		await wrapper.get('.weekly-reminder input[type=time]').setValue('12:30')
	}

	it('keeps the open editor through content and encoding changes, then warns on a real change', async () => {
		await openWeeklyEditor()
		history[0].comment = shared(row(sameStamp, equivalent, '新内容'))
		await refreshItem()
		expect(wrapper.get<HTMLInputElement>('.weekly-reminder input[type=time]').element.value).toBe('12:30')
		expect(wrapper.text()).toContain('新内容')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
		history[0].comment = shared(row('2026-12-18T08:00:00.0000001Z'))
		await refreshItem()
		expect(wrapper.find('.weekly-reminder').exists()).toBe(false)
		expect(wrapper.get('[role="alert"]').text()).toContain('提醒')
		expect(update).not.toHaveBeenCalled()
	})

	it('keeps the confirmed reminder on the trigger when a proposed change is rejected', async () => {
		await openWeeklyEditor()
		update.mockRejectedValueOnce({status: 403, message: 'read only'})
		await click('misc.confirm')
		expect(wrapper.get('[role="alert"]').text()).toContain('提醒保存失败')
		expect(wrapper.get('.outstanding-actions button').text()).toContain('16:00')
		expect(wrapper.get('.outstanding-actions button').text()).not.toContain('12:30')
	})

	it.each([
		['2026-12-18T08:00:00.0000001Z', weekly],
		[stamp, JSON.stringify({...rule, times: {1: '08:01'}})],
		[stamp, JSON.stringify({...rule, endDate: '2026-12-29'})],
		[stamp, JSON.stringify({...rule, timezone: 'UTC'})],
		[stamp, 'invalid'],
	])('refuses a stale edit after a real change to %s %s', async (at, repeat) => {
		update.mockImplementationOnce(async () => {
			history[0].comment = shared(row(at, repeat))
			throw {status: 409, code: 4097}
		})
		editor().vm.$emit('update:modelValue', {reminder: new Date('2026-12-19T00:00:00Z')})
		await flushPromises()
		expect(update).toHaveBeenCalledOnce()
		expect(history[0].comment).toBe(shared(row(at, repeat)))
		expect(patchTasksRead).not.toHaveBeenCalled()
		expect(wrapper.get('[role="alert"]').text()).toContain('已修改')
	})
})

describe('reopening a completed outstanding item', () => {
	const row = (at?: string) => shared(`<li data-id="first" data-done="true"${at ? ` data-completed-at="${at}"` : ''}>First</li>`)

	async function reopen(seen?: string, current?: string) {
		history = [{id: 1, comment: row(seen)}]
		await open()
		await click('显示已完成的遗留事项（1）')
		history[0].comment = row(current)
		await wrapper.get('input[aria-label="恢复第 1 条遗留事项"]').setValue(false)
		await flushPromises()
	}

	it.each([
		['2026-12-18T08:00:00.1234560Z', '2026-12-18T16:00:00.123456+08:00'],
		['2026-12-18T08:00:00Z', '2026-12-18T08:00:00.0000000Z'],
		[undefined, undefined],
	])('allows the same completion time (%s vs %s)', async (seen, current) => {
		await reopen(seen, current)
		expect(update).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain('data-done="false"')
		expect(history[0].comment).not.toContain('data-completed-at')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
	})

	it.each([
		['2026-12-18T08:00:00.1234567Z', '2026-12-18T08:00:00.1234568Z'],
		['2026-12-18T08:00:00.123Z', '2026-12-18T16:00:00.1230001+08:00'],
		[undefined, '2026-12-18T08:00:00Z'],
		['2026-12-18T08:00:00Z', undefined],
	])('protects a changed completion time (%s vs %s)', async (seen, current) => {
		await reopen(seen, current)
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment).toBe(row(current))
		expect(wrapper.get('[role="alert"]').text()).toContain('已修改这条遗留事项的完成状态')
	})
})

describe('outstanding draft recovery', () => {

	it.each([[412, '其他窗口已改动草稿'], [413, '草稿缓存失败']] as const)('warns if a draft cannot be cached (%s)', async (status, warning) => {
		autoSaveSettings.enabled = true
		await open()
		await startNew()
		vi.useFakeTimers()
		vi.mocked(writeTaskTraceDraft).mockRejectedValueOnce({status})
		await wrapper.get('textarea').setValue('Draft')
		await vi.advanceTimersByTimeAsync(800)
		expect(wrapper.text()).toContain(warning)
		expect(wrapper.get('textarea').element.value).toBe('Draft')
		expect(create).not.toHaveBeenCalled()
	})

	it('clears a draft reverted while its cache write is pending', async () => {
		autoSaveSettings.enabled = true
		await open()
		await startNew()
		vi.useFakeTimers()
		let finish!: () => void
		vi.mocked(writeTaskTraceDraft).mockReturnValueOnce(new Promise<void>(resolve => {finish = resolve}))
		await wrapper.get('textarea').setValue('Draft')
		await vi.advanceTimersByTimeAsync(800)
		expect(writeTaskTraceDraft).toHaveBeenCalledOnce()
		await wrapper.get('textarea').setValue('')
		wrapper.unmount()
		finish()
		await flushPromises()
		expect(deleteTaskTraceDraft).toHaveBeenCalledWith('outstanding', 42, 'new')
	})

	it.each([false, true])('can still edit the title when an image preview fails, cached %s', async cached => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Original</p><img src="/api/v1/tasks/42/attachments/8"></li>')}]
		await open()
		if (cached) {
			vi.mocked(readTaskTraceDraft).mockResolvedValueOnce({text: 'Cached', images: [{attachmentId: 8}], itemId: 'first'})
			vi.mocked(fetchAttachmentBlobUrl).mockResolvedValueOnce('blob:attachment-8')
		}
		vi.mocked(fetchAttachmentBlobUrl).mockRejectedValueOnce(new Error('offline'))
		await click('编辑')
		expect(wrapper.get('textarea').element.value).toBe(cached ? 'Cached' : 'Original')
		expect(wrapper.text()).toContain('暂时无法预览')
		await wrapper.get('textarea').setValue('Edited')
		await click('保存修改')
		expect(history[0].comment).toContain('attachments/8')
		expect(history[0].comment).toContain('Edited')
		expect(upload).not.toHaveBeenCalled()
	})

	it('retains embedded and cross-task image references when appending another picture', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Original</p><img src="data:image/png;base64,AA=="><img src="/api/v1/tasks/11/attachments/8"></li>')}]
		await open()
		await click('编辑')
		await paste('extra.png')
		await click('保存修改')
		expect(history[0].comment).toContain('data:image/png;base64,AA==')
		expect(history[0].comment).toContain('/tasks/11/attachments/8')
		expect(history[0].comment).toContain('/tasks/42/attachments/1')
		expect(upload).toHaveBeenCalledOnce()
	})

	it('keeps the last selected item when a previous draft loads late', async () => {
		history = [{id: 3, comment: shared('<li data-id="slow">Slow</li><li data-id="fast">Fast</li>')}]
		await open()
		let complete!: () => void
		const gate = new Promise<null>(resolve => {complete = () => resolve(null)})
		vi.mocked(readTaskTraceDraft).mockReturnValueOnce(gate)
		const edit = wrapper.findAll('button').filter(button => button.text() === '编辑')
		await edit[0].trigger('click')
		await flushPromises()
		await edit[1].trigger('click')
		await flushPromises()
		await wrapper.get('textarea').setValue('Last selected')
		complete()
		await flushPromises()
		expect(wrapper.get('textarea').element.value).toBe('Last selected')
		await click('保存修改')
		expect(history[0].comment).toContain('Slow')
		expect(history[0].comment).toContain('Last selected')
	})

	it('caches all open drafts even when the component is immediately closed', async () => {
		autoSaveSettings.enabled = true
		history = [{id: 1, comment: shared('<li data-id="first">Existing</li>')}]
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Draft one')
		await click('编辑')
		await wrapper.get('textarea').setValue('Draft two')
		wrapper.unmount()
		await flushPromises()
		expect(vi.mocked(writeTaskTraceDraft).mock.calls.map(call => call[2]).sort()).toEqual(['first', 'new'])
	})

	it.each([true, false])('keeps the original edit baseline across cache restore when overlapping edits are %s', async overlap => {
		autoSaveSettings.enabled = true
		history = [{id: 1, comment: shared('<li data-id="first">Existing</li>')}]
		await open()
		await click('编辑')
		if (overlap) await wrapper.get('textarea').setValue('My title')
		else {
			await click('添加遗留事项备注')
			await wrapper.get('.mock-note-editor').setValue('<p>My note</p>')
		}
		wrapper.unmount()
		await flushPromises()
		const cached = vi.mocked(writeTaskTraceDraft).mock.calls[0][3]
		vi.mocked(readTaskTraceDraft).mockResolvedValueOnce(cached)
		history[0].comment = shared('<li data-id="first">Title from another member</li>')
		await open()
		await click('编辑')
		await click('保存修改')
		expect(history[0].comment).toContain('Title from another member')
		if (overlap) {
			expect(update).not.toHaveBeenCalled()
			expect(wrapper.get('textarea').element.value).toBe('My title')
			expect(wrapper.get('[role="alert"]').text()).toContain('同一内容')
		} else {
			expect(history[0].comment).toContain('My note')
		}
	})
})

describe('outstanding item images', () => {
	it('does not reuse a pre-sync read or replace a draft when another member adds an item', async () => {
		history = [{id: 1, comment: shared('<li data-id="one">Before</li>')}]
		await open()
		await click('编辑')
		await wrapper.get('textarea').setValue('My draft')
		vi.useFakeTimers()
		vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
		let finish!: (value: never) => void
		list.mockImplementationOnce(() => new Promise<never>(resolve => {finish = resolve}))
		const stale = readTaskHistory(42)
		const before = structuredClone(history)
		history[0].comment = shared('<li data-id="one">Before</li><li data-id="two">From another member</li>')
		publishTasktraceTaskChanges([{task_id: 42, project_id: 0}])
		await vi.advanceTimersByTimeAsync(350)
		finish({data: {items: before, total_pages: 1}} as never)
		await stale
		await vi.advanceTimersByTimeAsync(50)
		expect(wrapper.text()).toContain('From another member')
		expect(wrapper.get('textarea').element.value).toBe('My draft')
	})

	it('allows a shared-task reader to update only their personal item priority', async () => {
		history = [{id: 1, comment: shared('<li data-id="first" data-priority="7">Read-only item</li>')}]
		await open(true)
		const select = wrapper.get('select[aria-label="第 1 条遗留事项的个人优先级"]')
		expect(select.attributes('disabled')).toBeUndefined()
		await select.setValue('2')
		await flushPromises()
		expect(priorityUpdate).toHaveBeenCalledWith(expect.objectContaining({path: {task: 42}, body: {outstanding_id: 'first', priority: 2}}))
		expect(wrapper.text()).toContain('个人优先级已保存，仅影响本机')
		expect(update).not.toHaveBeenCalled()
		expect(create).not.toHaveBeenCalled()
		expect(wrapper.get('input[type="checkbox"]').attributes('disabled')).toBeDefined()
	})

	it('saves an editor-only priority change without posting content or comments', async () => {
		history = [{id: 1, comment: shared('<li data-id="first" data-priority="7">Existing</li>')}]
		await open()
		await click('编辑')
		await wrapper.get('.outstanding-priority-select').setValue('1')
		const readsBeforeSave = list.mock.calls.length
		await click('保存修改')
		expect(list).toHaveBeenCalledTimes(readsBeforeSave)
		expect(wrapper.text()).toContain('个人优先级已保存')
		expect(priorityUpdate).toHaveBeenCalledWith(expect.objectContaining({body: {outstanding_id: 'first', priority: 1}}))
		expect(update).not.toHaveBeenCalled()
		expect(create).not.toHaveBeenCalled()
	})

	it('verifies an item priority after a lost reply without sending a second write', async () => {
		history = [{id: 1, comment: shared('<li data-id="first" data-priority="7">Existing</li>')}]
		await open()
		await click('编辑')
		await wrapper.get('.outstanding-priority-select').setValue('0')
		priorityUpdate.mockImplementationOnce(async () => {
			history[0].comment = shared('<li data-id="first" data-priority="0">Existing</li>')
			throw new TaskSaveTimeoutError()
		})
		await click('保存修改')
		expect(priorityUpdate).toHaveBeenCalledOnce()
		expect(wrapper.text()).toContain('个人优先级已保存')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
		expect(wrapper.find('.outstanding-composer').exists()).toBe(false)
		expect(update).not.toHaveBeenCalled()
	})

	it('does not treat a blank priority receipt as confirmation for a different item', async () => {
		history = [{id: 1, comment: shared('<li data-id="first" data-priority="7">First</li><li data-id="other" data-priority="2">Second</li>')}]
		await open()
		await click('编辑')
		await wrapper.get('.outstanding-priority-select').setValue('2')
		priorityUpdate.mockResolvedValueOnce({data: {}} as never)
		await clickWithLateReceiptCheck('保存修改')
		expect(priorityUpdate).toHaveBeenCalledOnce()
		expect(wrapper.find('[role="alert"]').exists()).toBe(true)
		expect(wrapper.find('.outstanding-composer').exists()).toBe(true)
		expect(wrapper.emitted('saved')).toBeUndefined()
	})

	it('shows a direct API read/write denial and keeps the unsaved item content', async () => {
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Keep my text')
		create.mockRejectedValueOnce({status: 403, detail: '此协作任务不具备写权限'})
		await click('添加遗留事项')
		expect(wrapper.get('[role="alert"]').text()).toContain('不具备写权限')
		expect(wrapper.get('textarea').element).toHaveProperty('value', 'Keep my text')
	})

	it('opens a compact composer with a collapsed note without marking the empty draft dirty', async () => {
		await open()
		await startNew()
		const header = wrapper.get('.outstanding-composer-header')
		expect(header.get('label').text()).toBe('新增遗留事项')
		expect(header.get<HTMLSelectElement>('select').element.value).toBe('7')
		expect(header.get('button').text()).toBe('添加遗留事项')
		expect(header.get('button').attributes('disabled')).toBeDefined()
		expect(wrapper.find('input[type="file"]').exists()).toBe(false)
		expect(wrapper.text()).not.toContain('选择图片')
		expect(wrapper.find('.mock-note-editor').exists()).toBe(false)
		expect(wrapper.get('.outstanding-note-toggle').attributes('aria-expanded')).toBe('false')
		await click('添加遗留事项备注')
		expect(wrapper.get('.outstanding-note-toggle').attributes('aria-expanded')).toBe('true')
		expect(wrapper.find('.mock-note-editor').exists()).toBe(true)
		await click('收起遗留事项备注')
		const event = new Event('beforeunload', {cancelable: true})
		window.dispatchEvent(event)
		expect(event.defaultPrevented).toBe(false)
		expect(create).not.toHaveBeenCalled()
	})

	it('preserves a collapsed note and its images when only text and priority change', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Original</p><aside data-tasktrace-outstanding-note="true" hidden><p>Keep note</p><img src="/api/v1/tasks/42/attachments/8"></aside></li>')}]
		await open()
		await click('编辑')
		expect(wrapper.find('.mock-note-editor').exists()).toBe(false)
		await wrapper.get('textarea').setValue('Renamed')
		await wrapper.get('.outstanding-priority-select').setValue('3')
		await click('保存修改')
		expect(history[0].comment).toContain('Renamed')
		expect(history[0].comment).toContain('data-priority="3"')
		expect(history[0].comment).toContain('Keep note')
		expect(history[0].comment).toContain('attachments/8')
		expect(upload).not.toHaveBeenCalled()
	})

	it('retains a new note across collapse and item switches and saves it from the header', async () => {
		history = [{id: 1, comment: shared('<li data-id="first">Existing</li>')}]
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('New item')
		await click('添加遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>New note</p>')
		await click('收起遗留事项备注')
		await click('查看/编辑遗留事项备注')
		expect(wrapper.get<HTMLTextAreaElement>('.mock-note-editor').element.value).toBe('<p>New note</p>')
		await click('编辑')
		expect(wrapper.find('.mock-note-editor').exists()).toBe(false)
		await click('返回新增事项')
		expect(wrapper.find('.mock-note-editor').exists()).toBe(false)
		await click('添加遗留事项')
		expect(history[0].comment).toContain('New item')
		expect(history[0].comment).toContain('New note')
		expect(history[0].comment).toContain('Existing')
	})

	it('announces busy synchronously throughout image upload and releases it after saving', async () => {
		let finishUpload!: (result: never) => void
		upload.mockImplementationOnce(() => new Promise<never>(resolve => { finishUpload = resolve }))
		await open()
		await startNew()
		await paste('pending.png')
		await click('添加遗留事项')
		expect(wrapper.emitted('busy')).toEqual([[true]])
		expect(create).not.toHaveBeenCalled()
		finishUpload({data: {success: [{id: 5}]}} as never)
		await flushPromises()
		expect(wrapper.emitted('busy')).toEqual([[true], [false]])
		expect(create).toHaveBeenCalledTimes(1)
	})

	it('clears busy when the component is unmounted during an upload', async () => {
		let finishUpload!: (result: never) => void
		upload.mockImplementationOnce(() => new Promise<never>(resolve => { finishUpload = resolve }))
		await open()
		await startNew()
		await paste('pending.png')
		await click('添加遗留事项')
		expect(wrapper.emitted('busy')).toEqual([[true]])
		wrapper.unmount()
		expect(wrapper.emitted('busy')?.slice(-1)[0]).toEqual([false])
		finishUpload({data: {success: [{id: 5}]}} as never)
		await flushPromises()
	})

	it('saves an image-only item and consumes paste before the daily progress form', async () => {
		const parentPaste = vi.fn()
		root.addEventListener('paste', parentPaste)
		await open()
		await startNew()
		const event = await paste('screenshot.png')
		expect(event.defaultPrevented).toBe(true)
		expect(parentPaste).not.toHaveBeenCalled()
		expect(wrapper.findAll('.outstanding-images img')).toHaveLength(1)
		await click('添加遗留事项')
		expect(upload).toHaveBeenCalledTimes(1)
		expect(history[0].comment).toContain('src="/api/v1/tasks/42/attachments/1"')
		await vi.waitFor(() => expect(wrapper.findAll('ol.outstanding-list > li')).toHaveLength(1))
		expect(wrapper.findAll('.outstanding-images img')).toHaveLength(0)
		expect(wrapper.emitted('saved')).toHaveLength(1)
	})

	it('recovers a committed picture after the upload times out and suppresses simultaneous submits', async () => {
		await open()
		await startNew()
		await paste('pending.png')
		vi.useFakeTimers()
		upload.mockReturnValueOnce(new Promise<never>(() => {}))
		attachments.mockImplementation(async ({query}) => {
			const file = upload.mock.calls[0][0].body.files[0] as File
			const items = query?.page === 1
				? [{id: 40, file: {name: file.name, size: file.size + 1}}]
				: [{id: 41, file: {name: file.name, size: file.size}}]
			return {data: {items, total_pages: 2}} as never
		})
		const save = wrapper.get('.outstanding-composer-header button')
		await Promise.all([save.trigger('click'), save.trigger('click')])
		await vi.advanceTimersByTimeAsync(30_100)
		expect(upload).toHaveBeenCalledOnce()
		expect(upload.mock.calls[0][0].signal?.aborted).toBe(true)
		expect(attachments).toHaveBeenCalledTimes(2)
		expect(create).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain('/tasks/42/attachments/41')
		expect(wrapper.emitted('busy')).toEqual([[true], [false]])
	})

	it('checks for a late upload receipt before retrying a picture after a network failure', async () => {
		await open()
		await startNew()
		await paste('late.png')
		upload.mockRejectedValueOnce(new TypeError('Failed to fetch'))
		await click('添加遗留事项')
		expect(create).not.toHaveBeenCalled()
		expect(wrapper.findAll('.outstanding-images img')).toHaveLength(1)
		const file = upload.mock.calls[0][0].body.files[0] as File
		attachments.mockResolvedValue({data: {items: [{id: 91, file: {name: file.name, size: file.size}}], total_pages: 1}} as never)
		await click('添加遗留事项')
		expect(upload).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain('/tasks/42/attachments/91')
	})

	it('checks the original picture bytes if two receipts have the same generated name and length', async () => {
		await open()
		await startNew()
		await paste('pasted.png')
		upload.mockRejectedValueOnce(new TypeError('Failed to fetch'))
		attachments.mockImplementation(async () => {
			const file = upload.mock.calls[0][0].body.files[0] as File
			const items = [48, 49].map(id => ({id, file: {name: file.name, size: file.size}}))
			return {data: {items, total_pages: 1}} as never
		})
		vi.mocked(taskAttachmentsDownload).mockResolvedValueOnce({data: new Blob(['gif'])} as never)
		await click('添加遗留事项')
		expect(upload).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain('/tasks/42/attachments/49')
	})

	it('keeps a concurrent cross-task picture with the same number as my new attachment', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Original</p></li>')}]
		await open()
		await click('编辑')
		await paste('new.png')
		history[0].comment = shared('<li data-id="first"><p>Original</p><img src="/api/v1/tasks/11/attachments/1"></li>')
		await click('保存修改')
		expect(history[0].comment).toContain('/tasks/11/attachments/1')
		expect(history[0].comment).toContain('/tasks/42/attachments/1')
		expect(upload).toHaveBeenCalledOnce()
	})

	it('keeps a newer draft when a timed-out first save arrives after the receipt check', async () => {
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Submitted')
		create.mockRejectedValueOnce(new TaskSaveTimeoutError())
		await clickWithLateReceiptCheck('添加遗留事项')
		expect(wrapper.get('[role="alert"]').text()).toContain('超时')
		await wrapper.get('textarea').setValue('Newer draft')
		history = [{id: 70, comment: create.mock.calls[0][0].body.comment!}]
		await click('添加遗留事项')
		expect(create).toHaveBeenCalledOnce()
		expect(update).toHaveBeenCalledOnce()
		expect(history[0].comment.match(/data-id=/g)).toHaveLength(1)
		expect(history[0].comment).toContain('Newer draft')
		expect(wrapper.find('.outstanding-composer').exists()).toBe(false)
	})

	it('restores the upload identity from a cached draft when the first receipt was unavailable', async () => {
		autoSaveSettings.enabled = true
		await open()
		await startNew()
		vi.mocked(fileAsDataUrl).mockResolvedValue('data:image/png;base64,cG5n')
		await paste('pasted.png')
		upload.mockRejectedValueOnce(new TypeError('Failed to fetch'))
		attachments.mockRejectedValueOnce(new Error('Unavailable'))
		await click('添加遗留事项')
		wrapper.unmount()
		await flushPromises()
		const calls = vi.mocked(writeTaskTraceDraft).mock.calls
		const cached = calls[calls.length - 1]?.[3]
		expect(cached).toBeDefined()
		vi.mocked(readTaskTraceDraft).mockResolvedValueOnce(cached)
		vi.mocked(dataUrlAsFile).mockResolvedValueOnce(new File(['png'], 'pasted.png', {type: 'image/png'}))
		const file = upload.mock.calls[0][0].body.files[0] as File
		attachments.mockResolvedValueOnce({data: {items: [{id: 92, file: {name: file.name, size: file.size}}], total_pages: 1}} as never)
		await open()
		await startNew()
		await click('添加遗留事项')
		expect(upload).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain('/tasks/42/attachments/92')
	})

	it('keeps an unconfirmed picture without uploading it again while the receipt check fails', async () => {
		await open()
		await startNew()
		await paste('late.png')
		upload.mockRejectedValueOnce(new TaskSaveTimeoutError())
		await click('添加遗留事项')
		attachments.mockRejectedValueOnce(new TypeError('Failed to fetch'))
		await click('添加遗留事项')
		expect(upload).toHaveBeenCalledOnce()
		expect(create).not.toHaveBeenCalled()
		expect(wrapper.findAll('.outstanding-images img')).toHaveLength(1)
	})

	it('never treats a picture permission denial as a lost upload reply', async () => {
		await open()
		await startNew()
		await paste('protected.png')
		upload.mockRejectedValueOnce({status: 403, detail: 'Access denied'})
		await click('添加遗留事项')
		expect(attachments).not.toHaveBeenCalled()
		expect(create).not.toHaveBeenCalled()
		expect(wrapper.get('[role="alert"]').text()).toContain('权限不足')
		expect(wrapper.findAll('.outstanding-images img')).toHaveLength(1)
	})

	it('accepts a lost create reply when a member already completed the new item', async () => {
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Submitted')
		await paste('detail.png')
		create.mockImplementationOnce(async ({body}) => {
			history = [{id: 70, comment: body.comment!.replace('data-done="false"', 'data-done="true" data-completed-at="2026-12-18T08:00:00Z"')}]
			throw new TaskSaveTimeoutError()
		})
		await click('添加遗留事项')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
		expect(wrapper.find('.outstanding-composer').exists()).toBe(false)
		expect(upload).toHaveBeenCalledOnce()
		expect(create).toHaveBeenCalledOnce()
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment).toContain('data-completed-at="2026-12-18T08:00:00Z"')
	})

	it('keeps a peer’s completion and manual percentage when editing a late first save', async () => {
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Submitted')
		create.mockRejectedValueOnce(new TaskSaveTimeoutError())
		await clickWithLateReceiptCheck('添加遗留事项')
		await click('添加遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>New note</p>')
		const completed = 'data-done="true" data-completed-at="2026-12-18T08:00:00Z"'
		history = [{id: 70, comment: create.mock.calls[0][0].body.comment!.replace('data-done="false"', completed).replace('data-progress="0"', 'data-progress="60"')}]
		await click('添加遗留事项')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
		expect(create).toHaveBeenCalledOnce()
		expect(update).toHaveBeenCalledOnce()
		expect(history[0].comment.match(/data-id=/g)).toHaveLength(1)
		expect(history[0].comment).toContain('data-done="true"')
		expect(history[0].comment).toContain('data-completed-at="2026-12-18T08:00:00Z"')
		expect(history[0].comment).toContain('data-progress="60"')
		expect(history[0].comment).toContain('New note')
	})

	it('merges a changed title with an independent note and photo after a timed-out first save', async () => {
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Submitted')
		create.mockRejectedValueOnce(new TaskSaveTimeoutError())
		await clickWithLateReceiptCheck('添加遗留事项')
		await wrapper.get('textarea').setValue('My next draft')
		const extra = '<img src="/api/v1/tasks/42/attachments/7"><aside data-tasktrace-outstanding-note="true" hidden><p>Colleague note</p></aside>'
		history = [{id: 70, comment: create.mock.calls[0][0].body.comment!.replace('</li>', extra + '</li>')}]
		await click('添加遗留事项')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
		expect(create).toHaveBeenCalledOnce()
		expect(update).toHaveBeenCalledOnce()
		expect(history[0].comment.match(/data-id=/g)).toHaveLength(1)
		expect(history[0].comment).toContain('My next draft')
		expect(history[0].comment).toContain('Colleague note')
		expect(history[0].comment.match(/attachments\/7/g)).toHaveLength(1)
	})

	it.each(['title', 'note', 'picture'])('keeps a timed-out draft when the receipt replaced its %s', async field => {
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Submitted')
		await click('添加遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>Original note</p>')
		await paste('photo.png')
		create.mockImplementationOnce(async ({body}) => {
			const original = field === 'title' ? 'Submitted' : field === 'note' ? 'Original note' : 'attachments/1'
			history = [{id: 70, comment: body.comment!.replace(original, 'Other content')}]
			throw new TaskSaveTimeoutError()
		})
		await click('添加遗留事项')
		expect(wrapper.get('[role="alert"]').text()).toContain('同一内容')
		expect(wrapper.get('textarea').element.value).toBe('Submitted')
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment).toContain('Other content')
	})

	it('does not replace a late first save when another member already edited it', async () => {
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Submitted')
		create.mockRejectedValueOnce(new TaskSaveTimeoutError())
		await clickWithLateReceiptCheck('添加遗留事项')
		await wrapper.get('textarea').setValue('My next draft')
		history = [{id: 70, comment: create.mock.calls[0][0].body.comment!.replace('Submitted', 'Colleague edit')}]
		await click('添加遗留事项')
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment).toContain('Colleague edit')
		expect(wrapper.get('textarea').element.value).toBe('My next draft')
		expect(wrapper.get('[role="alert"]').text()).toContain('同一内容')
	})

	it('retains a failed draft and retries only images which were not uploaded', async () => {
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Keep this note')
		await paste('one.png', 'two.png')
		upload.mockResolvedValueOnce({data: {success: [{id: 11}]}} as never).mockRejectedValueOnce(new Error('Network unavailable')).mockResolvedValueOnce({data: {success: [{id: 12}]}} as never)
		await click('添加遗留事项')
		expect(wrapper.get('textarea').element.value).toBe('Keep this note')
		expect(wrapper.findAll('.outstanding-images img')).toHaveLength(2)
		expect(wrapper.get('[role="alert"]').text()).toContain('输入和图片已保留')
		expect(create).not.toHaveBeenCalled()
		await click('添加遗留事项')
		expect(upload).toHaveBeenCalledTimes(3)
		expect(history[0].comment).toContain('Keep this note')
		expect(history[0].comment).toContain('attachments/11')
		expect(history[0].comment).toContain('attachments/12')
		expect(wrapper.find('.outstanding-composer').exists()).toBe(false)
	})

	it('edits text and images without losing other items or duplicating an uncertain save', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Original</p><p><img src="/api/v1/tasks/42/attachments/8" alt="旧图"></p></li>')}]
		await open()
		await click('编辑')
		expect(wrapper.get('textarea').element.value).toBe('Original')
		expect(wrapper.get('.outstanding-images img').attributes('src')).toBe('blob:attachment-8')
		await wrapper.get('textarea').setValue('Image caption')
		await paste('detail.png')
		history[0].comment = shared('<li data-id="first"><p>Original</p><p><img src="/api/v1/tasks/42/attachments/8" alt="旧图"></p></li><li data-id="second">Concurrent item</li>')
		update.mockImplementationOnce(async ({body}) => {
			history[0].comment = body.comment!
			throw new Error('Response lost after server save')
		})
		await click('保存修改')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
		expect(wrapper.find('.outstanding-composer').exists()).toBe(false)
		expect(wrapper.emitted('saved')).toHaveLength(1)
		expect(update).toHaveBeenCalledOnce()
		expect(upload).toHaveBeenCalledTimes(1)
		expect(history[0].comment).toContain('Concurrent item')
		expect(history[0].comment.match(/Image caption/g)).toHaveLength(1)
		expect(history[0].comment.match(/<img /g)).toHaveLength(2)
	})

	it.each(['sync', 'cache'])('keeps my title and accepts a newer note, photo and priority after %s', async source => {
		autoSaveSettings.enabled = source === 'cache'
		history = [{id: 1, comment: shared('<li data-id="first"><p>Title</p><aside data-tasktrace-outstanding-note="true" hidden><p>Old</p></aside></li>')}]
		await open()
		await click('编辑')
		await wrapper.get('textarea').setValue('My title')
		history[0].comment = shared('<li data-id="first" data-priority="2"><p>Title</p><img src="/api/v1/tasks/42/attachments/9"><aside data-tasktrace-outstanding-note="true" hidden><p>From Bob</p></aside></li>')
		if (source === 'cache') {
			wrapper.unmount()
			await flushPromises()
			vi.mocked(readTaskTraceDraft).mockResolvedValueOnce(vi.mocked(writeTaskTraceDraft).mock.calls[0][3])
			await open()
			await click('编辑')
		} else {
			await refreshItem()
		}
		await click('查看/编辑遗留事项备注')
		expect(wrapper.get('textarea').element.value).toBe('My title')
		expect(wrapper.get<HTMLTextAreaElement>('.mock-note-editor').element.value).toBe('<p>From Bob</p>')
		expect(wrapper.get<HTMLSelectElement>('.outstanding-priority-select').element.value).toBe('2')
		expect(wrapper.get('.outstanding-images img').attributes('src')).toBe('blob:attachment-9')
		await wrapper.get('.mock-note-editor').setValue('<p>From Bob and me</p>')
		await click('保存修改')
		expect(history[0].comment).toContain('My title')
		expect(history[0].comment).toContain('From Bob and me')
		expect(history[0].comment).toContain('attachments/9')
	})

	it.each([true, false])('combines edits on different note paragraphs, sync before saving = %s', async synced => {
		const row = (note: string) => shared(`<li data-id="first"><p>Title</p><aside data-tasktrace-outstanding-note="true" hidden>${note}</aside></li>`)
		history = [{id: 1, comment: row('<p>Before</p><p>After</p>')}]
		await open()
		await click('编辑')
		await click('查看/编辑遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>Mine</p><p>After</p>')
		history[0].comment = row('<p>Before</p><p>Bob</p>')
		const expected = '<p>Mine</p><p>Bob</p>'
		if (synced) {
			await refreshItem()
			expect(wrapper.get<HTMLTextAreaElement>('.mock-note-editor').element.value).toBe(expected)
			expect(update).not.toHaveBeenCalled()
		}
		await click('保存修改')
		expect(update).toHaveBeenCalledTimes(1)
		expect(history[0].comment).toContain(expected)
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
	})

	it('combines independent trailing note and gallery additions only once after a lost save response', async () => {
		const image = (id: number) => `<img src="/api/v1/tasks/42/attachments/${id}">`
		const row = (note: string, gallery = '') => shared(`<li data-id="first"><p>Title</p>${gallery}<aside data-tasktrace-outstanding-note="true" hidden><p>Shared</p>${note}</aside></li>`)
		history = [{id: 1, comment: row('')}]
		await open()
		await click('编辑')
		await paste('gallery.png')
		await click('查看/编辑遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>Shared</p><p>Mine</p>' + image(71))
		history[0].comment = row('<p>Bob</p>' + image(72), image(73))
		update.mockImplementationOnce(async ({body}) => {
			history[0].comment = body.comment!
			throw new Error('Reply lost')
		})
		await click('保存修改')
		expect(wrapper.find('.outstanding-composer').exists()).toBe(false)
		expect(upload).toHaveBeenCalledTimes(1)
		expect(update).toHaveBeenCalledTimes(1)
		expect(history[0].comment).toContain('<p>Shared</p><p>Bob</p>' + image(72) + '<p>Mine</p>' + image(71))
		expect(history[0].comment).toContain(image(73))
		expect(history[0].comment).toContain('attachments/1"')
		expect(history[0].comment.match(/<img /g)).toHaveLength(4)
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
	})

	it('recognizes a paragraph edit already saved together with an independent trailing picture', async () => {
		const row = (note: string) => shared(`<li data-id="first"><p>Title</p><aside data-tasktrace-outstanding-note="true" hidden>${note}</aside></li>`)
		const picture = '<img src="/api/v1/tasks/42/attachments/7">'
		history = [{id: 1, comment: row('<p>A</p>')}]
		await open()
		await click('编辑')
		await click('查看/编辑遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>Mine</p>')
		history[0].comment = row('<p>A</p>' + picture)
		update.mockImplementationOnce(async ({body}) => {
			history[0].comment = body.comment!
			throw new Error('Reply lost')
		})
		await click('保存修改')
		expect(history[0].comment).toContain('<p>Mine</p>' + picture)
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
		expect(wrapper.find('.outstanding-composer').exists()).toBe(false)
		expect(update).toHaveBeenCalledOnce()
	})

	it('refuses an overlapping second edit after an independent note refresh', async () => {
		const row = (a: string, b: string) => shared(`<li data-id="first"><p>Title</p><aside data-tasktrace-outstanding-note="true" hidden><p>${a}</p><p>${b}</p></aside></li>`)
		history = [{id: 1, comment: row('A', 'B')}]
		await open()
		await click('编辑')
		await click('查看/编辑遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>Mine</p><p>B</p>')
		history[0].comment = row('A', 'Bob')
		await refreshItem()
		history[0].comment = row('Carl', 'Bob')
		await click('保存修改')
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment).toContain('<p>Carl</p><p>Bob</p>')
		expect(wrapper.get<HTMLTextAreaElement>('.mock-note-editor').element.value).toBe('<p>Mine</p><p>Bob</p>')
		expect(wrapper.get('[role="alert"]').text()).toContain('同一内容')
	})

	it('keeps the old baseline for a disputed note as other fields refresh', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Title</p><aside data-tasktrace-outstanding-note="true" hidden><p>Old</p></aside></li>')}]
		await open()
		await click('编辑')
		await click('查看/编辑遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>My note</p>')
		history[0].comment = shared('<li data-id="first"><p>Bob title</p><aside data-tasktrace-outstanding-note="true" hidden><p>Bob note</p></aside></li>')
		await refreshItem()
		expect(wrapper.get('textarea').element.value).toBe('Bob title')
		expect(wrapper.get<HTMLTextAreaElement>('.mock-note-editor').element.value).toBe('<p>My note</p>')
		await click('保存修改')
		expect(update).not.toHaveBeenCalled()
		expect(wrapper.get('[role="alert"]').text()).toContain('同一内容')
		expect(history[0].comment).toContain('Bob note')
	})

	it('does not rewrite untouched native line breaks or image positions on a no-op or note-only save', async () => {
		const body = '<p><br>前<img src="/api/v1/tasks/42/attachments/8" alt="示意图">后<br></p>'
		history = [{id: 1, comment: shared('<li data-id="first">' + body + '</li>')}]
		await open()
		await click('编辑')
		await click('保存修改')
		expect(update).not.toHaveBeenCalled()
		await click('编辑')
		await click('添加遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>New note</p>')
		await click('保存修改')
		expect(update).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain(body)
		expect(history[0].comment).toContain('New note')
	})

	it('retains unsaved picture edits while a sync replaces the untouched title and note', async () => {
		const oldPicture = '<p><img src="/api/v1/tasks/42/attachments/7"></p>'
		const keep = '<img src="/api/v1/tasks/42/attachments/8" alt="位置不变">'
		history = [{id: 1, comment: shared(`<li data-id="first"><p>Original${keep}</p>${oldPicture}</li>`)}]
		await open()
		await click('编辑')
		await click('移除图片 2')
		await paste('new.png')
		const title = `<p><br>Updated${keep}title<br></p>`
		history[0].comment = shared(`<li data-id="first">${title}${oldPicture}<aside data-tasktrace-outstanding-note="true" hidden><p>Other note</p></aside></li>`)
		await refreshItem()
		expect(wrapper.get('textarea').element.value).toBe('Updatedtitle')
		expect(wrapper.findAll('.outstanding-images img').map(image => image.attributes('src'))).toEqual(['blob:attachment-8', 'blob:new.png'])
		await click('保存修改')
		expect(upload).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain(title)
		expect(history[0].comment).not.toContain('attachments/7')
		expect(history[0].comment).toContain('attachments/1')
		expect(history[0].comment).toContain('Other note')
	})

	it('preserves a competing title exactly when I save only a note before the refresh arrives', async () => {
		history = [{id: 1, comment: shared('<li data-id="first">Initial</li>')}]
		await open()
		await click('编辑')
		await click('添加遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>My note</p>')
		const body = '<p><br>New<br><br>Title<br></p><img src="/api/v1/tasks/42/attachments/9">'
		history[0].comment = shared('<li data-id="first">' + body + '</li>')
		await click('保存修改')
		expect(history[0].comment).toContain(body)
		expect(history[0].comment).toContain('My note')
	})

	it.each([true, false])('blocks an empty item after competing removals, local title cleared = %s', async clearTitle => {
		const title = '<p>Title</p>'
		const image = '<p><img src="/api/v1/tasks/42/attachments/9"></p>'
		const row = (body: string) => shared('<li data-id="first">' + body + '<aside data-tasktrace-outstanding-note="true" hidden><p>Keep note</p></aside></li>')
		history = [{id: 1, comment: row(title + image)}]
		await open()
		await click('编辑')
		if (clearTitle) await wrapper.get('textarea').setValue('')
		else await click('移除图片 1')
		const concurrent = row(clearTitle ? title : image)
		history[0].comment = concurrent
		await click('保存修改')
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment).toBe(concurrent)
		expect(wrapper.get('[role="alert"]').text()).toContain('正文会为空')
		expect(wrapper.get('textarea').element.value).toBe(clearTitle ? '' : 'Title')
		if (clearTitle) await wrapper.get('textarea').setValue('Correction')
		else await paste('replacement.png')
		await click('保存修改')
		expect(update).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain(clearTitle ? 'Correction' : 'attachments/1')
		expect(history[0].comment).not.toContain('attachments/9')
		expect(history[0].comment).toContain('Keep note')
	})

	it('merges non-overlapping changes to the same item from another window', async () => {
		history = [{id: 1, comment: shared('<li data-id="first" data-priority="5"><p>Original</p><aside data-tasktrace-outstanding-note="true" hidden><p>Old note</p></aside></li>')}]
		await open()
		await click('编辑')
		await click('查看/编辑遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>My updated note</p>')
		history[0].comment = shared('<li data-id="first" data-priority="2"><p>Renamed elsewhere</p><aside data-tasktrace-outstanding-note="true" hidden><p>Old note</p></aside></li>')
		await click('保存修改')
		expect(history[0].comment).toContain('Renamed elsewhere')
		expect(history[0].comment).toContain('My updated note')
		expect(history[0].comment).toContain('data-priority="2"')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
	})

	it('refuses only an overlapping edit to the same field and keeps the draft', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Original</p></li>')}]
		await open()
		await click('编辑')
		await wrapper.get('textarea').setValue('My version')
		history[0].comment = shared('<li data-id="first"><p>Other version</p></li>')
		await click('保存修改')
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment).toContain('Other version')
		expect(wrapper.get('textarea').element.value).toBe('My version')
		expect(wrapper.get('[role="alert"]').text()).toContain('同一内容已在其他窗口修改')
	})

	it('preserves separate drafts when switching between new and existing items', async () => {
		history = [{id: 1, comment: shared('<li data-id="first">Existing</li>')}]
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('New outstanding draft')
		await paste('new.png')
		await click('编辑')
		expect(wrapper.get('textarea').element.value).toBe('Existing')
		await paste('existing.png')
		await click('返回新增事项')
		expect(wrapper.get('textarea').element.value).toBe('New outstanding draft')
		expect(wrapper.get('.outstanding-images img').attributes('src')).toBe('blob:new.png')
		await click('编辑')
		expect(wrapper.get('.outstanding-images img').attributes('src')).toBe('blob:existing.png')
	})

	it('edits a private rich note without showing it in the outstanding list', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Visible item</p><aside data-tasktrace-outstanding-note="true" hidden><p>Existing note</p></aside></li>')}]
		await open()
		expect(wrapper.get('.rendered-outstanding').text()).toBe('(注) Visible item')
		expect(wrapper.text()).not.toContain('Existing note')
		await click('编辑')
		await click('查看/编辑遗留事项备注')
		const note = wrapper.get('.mock-note-editor')
		expect((note.element as HTMLTextAreaElement).value).toContain('Existing note')
		await note.setValue('<p>Updated note</p><p><img src="/api/v1/tasks/42/attachments/9"></p>')
		await click('保存修改')
		expect(history[0].comment).toContain('data-tasktrace-outstanding-note="true"')
		expect(history[0].comment).toContain('Updated note')
		expect(history[0].comment).not.toContain('outstanding-note-indicator')
		expect(history[0].comment).toContain('attachments/9')
		expect(wrapper.get('.rendered-outstanding').text()).toBe('(注) Visible item')
		expect(wrapper.text()).not.toContain('Updated note')
	})

	it('keeps the selected priority after saving and reloading a new item', async () => {
		await open()
		await startNew()
		await wrapper.get('textarea').setValue('Priority item')
		await wrapper.get('select').setValue('2')
		await click('添加遗留事项')
		expect(history[0].comment).toContain('data-priority="2"')

		wrapper.unmount()
		await open()
		expect(wrapper.text()).toContain('P2')
	})

	it('keeps every embedded note image after saving and reloading', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Visible item</p></li>')}]
		await open()
		await click('编辑')
		await click('添加遗留事项备注')
		await wrapper.get('.mock-note-editor').setValue('<p>Note</p><img src="#" data-src="/api/v1/tasks/42/attachments/8"><p>between</p><img src="#" data-src="/api/v1/tasks/42/attachments/9">')
		await click('保存修改')
		expect(history[0].comment.match(/<img /g)).toHaveLength(2)
		expect(history[0].comment).toContain('attachments/8')
		expect(history[0].comment).toContain('attachments/9')

		wrapper.unmount()
		await open()
		await click('编辑')
		await click('查看/编辑遗留事项备注')
		const note = (wrapper.get('.mock-note-editor').element as HTMLTextAreaElement).value
		expect(note.match(/<img /g)).toHaveLength(2)
	})

	it('does not delete a newly edited item when a stale removal has to be rebased', async () => {
		history = [{id: 1, comment: shared('<li data-id="first">Only item</li>')}]
		await open()
		removeComment.mockImplementationOnce(async () => {
			history[0].comment = shared('<li data-id="first">Edited elsewhere</li>')
			throw {status: 409, code: 4097}
		})
		await click('移除')
		await vi.waitFor(() => expect(wrapper.get('[role="alert"]').text()).toContain('修改'))
		expect(removeComment).toHaveBeenCalledOnce()
		expect(history[0].comment).toContain('Edited elsewhere')
	})

	it('does not overwrite a conflicting item with the same id as a restored new draft', async () => {
		vi.mocked(readTaskTraceDraft).mockResolvedValueOnce({text: 'My version', images: [], itemId: 'same'})
		history = [{id: 1, comment: shared('<li data-id="same">Other version</li>')}]
		await open()
		await startNew()
		await click('添加遗留事项')
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment).toContain('Other version')
		expect(wrapper.get('textarea').element.value).toBe('My version')
		expect(wrapper.get('[role="alert"]').text()).toContain('同一内容已在其他窗口修改')
	})

	it('deletes the canonical list comment when its last item is removed', async () => {
		history = [{id: 1, comment: shared('<li data-id="first">Only item</li>')}]
		await open()
		await click('移除')
		expect(removeComment).toHaveBeenCalledWith(expect.objectContaining({path: {task: 42, commentid: 1}}))
		expect(history).toEqual([])
		expect(wrapper.text()).toContain('暂无遗留事项')
	})

	it('does not re-create an item that was moved or removed while its images were being added', async () => {
		history = [{id: 1, comment: shared('<li data-id="first">Existing</li>')}]
		await open()
		await click('编辑')
		await paste('unsaved.png')
		history[0].comment = shared('')
		await click('保存修改')
		expect(update).not.toHaveBeenCalled()
		expect(wrapper.get('[role="alert"]').text()).toContain('已被移除或移动')
		expect(wrapper.findAll('.outstanding-images img')).toHaveLength(1)
		await click('重新读取')
		expect(wrapper.text()).not.toContain('第 0 条')
		await click('另存为新遗留事项')
		await click('添加遗留事项')
		expect(upload).toHaveBeenCalledTimes(1)
		expect(history[0].comment).toContain('attachments/1')
		expect(history[0].comment).not.toContain('data-id="first"')
		expect(history[0].comment).toMatch(/data-id="[a-zA-Z0-9-]+"/)
	})

	it('keeps an unverified legacy note out of the current shared item until reviewed', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Current</p><aside data-tasktrace-outstanding-note="true" hidden><p>Team note</p></aside></li>')}]
		await open()
		vi.mocked(readTaskTraceDraft).mockResolvedValueOnce({text: 'Cached', note: '<p>Old note</p>', images: [], itemId: 'first'})
		await click('编辑')
		await wrapper.get('textarea').setValue('My newer title')
		await click('保存修改')
		expect(update).not.toHaveBeenCalled()
		expect(wrapper.get('[role="alert"]').text()).toContain('缺少编辑前的记录')
		await click('另存为新遗留事项')
		await click('添加遗留事项')
		const html = history[0].comment
		expect(html.match(/data-id="first"/g)).toHaveLength(1)
		expect(html.match(/<li /g)).toHaveLength(2)
		expect(html).toContain('Team note')
		expect(html).toContain('Old note')
		expect(html).toContain('My newer title')
	})

	it('does not bypass a newer edit when confirming an old draft', async () => {
		history = [{id: 1, comment: shared('<li data-id="first">Original</li>')}]
		await open()
		vi.mocked(readTaskTraceDraft).mockResolvedValueOnce({text: 'Cached', images: [], itemId: 'first'})
		await click('编辑')
		await click('已核对，允许保存')
		history[0].comment = shared('<li data-id="first">Changed during review</li>')
		await click('保存修改')
		expect(update).not.toHaveBeenCalled()
		expect(wrapper.get('[role="alert"]').text()).toContain('同一内容')
		expect(wrapper.get('textarea').element.value).toBe('Cached')
	})

	it('does not leak a disabled image paste to the parent form', async () => {
		const parentPaste = vi.fn()
		root.addEventListener('paste', parentPaste)
		await open(true)
		const event = new Event('paste', {bubbles: true, cancelable: true})
		Object.defineProperty(event, 'clipboardData', {value: {items: [{kind: 'file', type: 'image/png', getAsFile: () => new File(['png'], 'disabled.png', {type: 'image/png'})}]}})
		wrapper.get('section').element.dispatchEvent(event)
		await flushPromises()
		expect(parentPaste).not.toHaveBeenCalled()
		expect(wrapper.findAll('.outstanding-images img')).toHaveLength(0)
		expect(upload).not.toHaveBeenCalled()
	})

	it('keeps the editor hidden until add or edit is requested', async () => {
		history = [{id: 1, comment: shared('<li data-id="first">Existing</li>')}]
		await open()
		expect(wrapper.find('.outstanding-composer').exists()).toBe(false)
		await startNew()
		expect(wrapper.find('.outstanding-composer').exists()).toBe(true)
		await wrapper.get('textarea').setValue('New item')
		await click('添加遗留事项')
		expect(wrapper.find('.outstanding-composer').exists()).toBe(false)
		await click('编辑')
		expect(wrapper.find('.outstanding-composer').exists()).toBe(true)
	})

	it('discards an empty cached new item instead of reporting an unsaved change', async () => {
		vi.mocked(readTaskTraceDraft).mockImplementation(async () => ({text: '', note: '<p></p>', images: [], itemId: 'stale', priority: 9}))
		await open()
		await startNew()
		expect(readTaskTraceDraft).toHaveBeenCalledWith('outstanding', 42, 'new')
		expect(wrapper.find('[aria-live="polite"]').exists()).toBe(false)
		expect(wrapper.get<HTMLSelectElement>('select').element.value).toBe('7')
		expect(deleteTaskTraceDraft).toHaveBeenCalledWith('outstanding', 42, 'new')
	})

	it('does not report browser-normalized rich text as an unsaved edit', async () => {
		history = [{id: 1, comment: shared('<li data-id="first"><p>Visible item</p><aside data-tasktrace-outstanding-note="true" hidden><P class="editor-paragraph" style="margin: 0" contenteditable="true">Existing note</P></aside></li>')}]
		await open()
		await click('编辑')
		await click('查看/编辑遗留事项备注')
		const opened = new Event('beforeunload', {cancelable: true})
		window.dispatchEvent(opened)
		expect(opened.defaultPrevented).toBe(false)
		await wrapper.get('.mock-note-editor').setValue('<p>Existing note</p>')
		await flushPromises()

		const event = new Event('beforeunload', {cancelable: true})
		window.dispatchEvent(event)
		expect(event.defaultPrevented).toBe(false)
		expect(wrapper.find('[aria-live="polite"]').exists()).toBe(false)
	})

	it('hides completed items without leaving a gap and numbers them after unfinished items when expanded', async () => {
		history = [{id: 1, comment: shared('<li data-id="done" data-done="true" data-completed-at="2026-09-18T08:00:00.000Z">Completed</li><li data-id="pending" data-done="false">Pending</li><li data-id="pending-two">Pending two</li>')}]
		await open()
		expect(wrapper.text()).toContain('Pending')
		expect(wrapper.text()).not.toContain('Completed')
		expect(wrapper.findAll('ol.outstanding-list > li').map(item => item.attributes('value'))).toEqual(['1', '2'])
		await click('显示已完成的遗留事项（1）')
		expect(wrapper.text()).toContain('Completed')
		const completed = wrapper.get('ol.completed-list > li')
		expect(completed.attributes('value')).toBe('3')
		expect((completed.get('input[type="checkbox"]').element as HTMLInputElement).checked).toBe(true)
		expect(update).not.toHaveBeenCalled()
		expect(history[0].comment.indexOf('data-id="done"')).toBeLessThan(history[0].comment.indexOf('data-id="pending"'))
	})

	it('renumbers immediately during the five-second completion delay and after reopening', async () => {
		vi.useFakeTimers()
		history = [{id: 1, comment: shared('<li data-id="first">First</li><li data-id="second">Second</li>')}]
		await open()
		await wrapper.get('input[aria-label="完成第 1 条遗留事项"]').setValue(true)
		await flushPromises()
		let visible = wrapper.findAll('ol.outstanding-list > li')
		expect(visible.map(item => item.attributes('value'))).toEqual(['1', '2'])
		expect(visible[0].text()).toContain('Second')
		expect(visible[1].text()).toContain('First')
		vi.advanceTimersByTime(5000)
		await wrapper.vm.$nextTick()
		visible = wrapper.findAll('ol.outstanding-list > li')
		expect(visible).toHaveLength(1)
		expect(visible[0].attributes('value')).toBe('1')
		await click('显示已完成的遗留事项（1）')
		await wrapper.get('input[aria-label="恢复第 2 条遗留事项"]').setValue(false)
		await flushPromises()
		visible = wrapper.findAll('ol.outstanding-list > li')
		expect(visible.map(item => item.attributes('value'))).toEqual(['1', '2'])
		expect(visible[0].text()).toContain('First')
	})

	it('moves a checked item into completed items after five seconds and allows restoring it', async () => {
		vi.useFakeTimers()
		history = [{id: 1, comment: shared('<li data-id="pending" data-done="false">Pending</li>')}]
		await open()
		await wrapper.get('input[aria-label="完成第 1 条遗留事项"]').setValue(true)
		await flushPromises()
		expect(wrapper.text()).toContain('Pending')
		expect(history[0].comment).toContain('data-done="true"')
		vi.advanceTimersByTime(4999)
		await wrapper.vm.$nextTick()
		expect(wrapper.text()).toContain('Pending')
		vi.advanceTimersByTime(1)
		await wrapper.vm.$nextTick()
		expect(wrapper.text()).not.toContain('Pending')
		await click('显示已完成的遗留事项（1）')
		await wrapper.get('input[aria-label="恢复第 1 条遗留事项"]').setValue(false)
		await flushPromises()
		expect(wrapper.text()).toContain('Pending')
		expect(history[0].comment).toContain('data-done="false"')
		expect(history[0].comment).not.toContain('data-completed-at')
	})
})


it('persists a new shared item and its priority in one content write without a second failing preference request', async () => {
	await open()
	await startNew()
	await wrapper.get('textarea').setValue('Member-created outstanding item')
	await wrapper.get('.outstanding-priority-select').setValue('2')
	priorityUpdate.mockRejectedValueOnce({status: 409, message: 'The outstanding list changed while saving priority'})
	try {
		await click('添加遗留事项')
		expect(create).toHaveBeenCalledTimes(1)
		expect(history[0].comment).toContain('Member-created outstanding item')
		expect(history[0].comment).toContain('data-priority="2"')
		expect(wrapper.find('[role="alert"]').exists()).toBe(false)
		expect(wrapper.text()).toContain('遗留事项已保存')
		expect(priorityUpdate).not.toHaveBeenCalled()
	} finally {priorityUpdate.mockReset()}
})


it('keeps the member input and gives an actionable message after repeated internal server failures', async () => {
	await open()
	await startNew()
	await wrapper.get('textarea').setValue('Keep this shared item')
	create.mockRejectedValue({status: 500, detail: 'unexpected error occurred'})
	vi.useFakeTimers()
	await click('添加遗留事项')
	await vi.runAllTimersAsync()
	await flushPromises()
	expect(create).toHaveBeenCalledTimes(3)
	expect(wrapper.get('[role="alert"]').text()).toContain('服务错误 500')
	expect(wrapper.get('[role="alert"]').text()).toContain('server.log')
	expect(wrapper.get('textarea').element).toHaveProperty('value', 'Keep this shared item')
	expect(history).toEqual([])
})


it('retains the draft and stops after one failed check of the shared permissions', async () => {
	await open()
	await startNew()
	await wrapper.get('textarea').setValue('Keep my unsent edit')
	await paste('preserved.png')
	const problem = {status: 503, code: 5033, detail: '暂时无法读取协作权限，请检查共享目录后重试。'}
	create.mockRejectedValue(problem)
	vi.useFakeTimers()
	await click('添加遗留事项')
	await vi.runAllTimersAsync()
	await flushPromises()
	expect(create).toHaveBeenCalledOnce()
	expect(wrapper.get('[role="alert"]').text()).toContain(problem.detail + ' 输入和图片已保留。')
	expect(wrapper.get('textarea').element).toHaveProperty('value', 'Keep my unsent edit')
	expect(wrapper.get('.outstanding-images img').attributes('src')).toBe('blob:preserved.png')
	expect(wrapper.emitted('saved')).toBeUndefined()
})

it('identifies a read-only entry without claiming images were retained on a text-only edit', async () => {
	history = [{id: 1, comment: shared('<li data-id="first"><p>Before</p></li>')}]
	await open()
	await click('编辑')
	await wrapper.get('textarea').setValue('New version')
	const problem = {code: 4036, detail: '要修改的遗留事项是只读的，请联系任务所属人开放该条目的写权限。'}
	update.mockRejectedValueOnce({response: {status: 403, data: problem}})
	await click('保存修改')
	expect(update).toHaveBeenCalledOnce()
	expect(wrapper.get('[role="alert"]').text()).toContain(problem.detail + ' 输入已保留。')
	expect(wrapper.get('textarea').element).toHaveProperty('value', 'New version')
})

it('shows the specific shared-file busy reason while retaining the draft', async () => {
	await open()
	await startNew()
	await wrapper.get('textarea').setValue('Keep while another program holds the shared file')
	create.mockRejectedValue({status: 503, code: 5032, detail: '协作数据文件正被其他程序占用，请稍后重试。'})
	vi.useFakeTimers()
	await click('添加遗留事项')
	await vi.runAllTimersAsync()
	await flushPromises()
	expect(create).toHaveBeenCalledTimes(3)
	expect(wrapper.get('[role="alert"]').text()).toContain('协作数据文件正被其他程序占用')
	expect(wrapper.get('[role="alert"]').text()).not.toContain('服务错误 503')
	expect(wrapper.get('textarea').element).toHaveProperty('value', 'Keep while another program holds the shared file')
})
