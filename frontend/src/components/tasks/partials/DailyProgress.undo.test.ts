import {createHash} from 'node:crypto'
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {createPinia, setActivePinia} from 'pinia'
import {mount, flushPromises, type VueWrapper} from '@vue/test-utils'
import DailyProgress from './DailyProgress.vue'
import ProgressDatePicker from './ProgressDatePicker.vue'
import DailyProgressMemberEditor from './DailyProgressMemberEditor.vue'
import {taskCommentsCreate, taskCommentsUpdate} from '@/client/generated'
import {changeOutstanding, readTaskHistory, sharedOutstanding} from '@/helpers/sharedOutstanding'
import {readTeamCommentMarker, serializeTeamCommentMarker} from '@/helpers/tasktraceTeam'
import {useTasktraceTeamStore} from '@/stores/tasktraceTeam'
import {serializeProgressReferences} from '@/helpers/progressReferences'
import {undoBlockReason, undoInProgress} from '@/helpers/tasktraceUndo'
import {autoSaveSettings} from '@/helpers/autoSave'
import {TaskSaveTimeoutError} from '@/helpers/taskSave'

const draftMocks = vi.hoisted(() => ({write: vi.fn(async () => {}), read: vi.fn(async () => null), remove: vi.fn(async () => {}), check: undefined as undefined | (() => Promise<void>)}))
vi.mock('@/helpers/tasktraceLocal', () => ({isLocalBuild: true}))
vi.mock('@/components/input/AsyncEditor', () => ({default: {
	name: 'ProgressTestEditor',
	props: ['modelValue'],
	emits: ['update:modelValue', 'save', 'uploading'],
	template: '<textarea class="mock-rich-editor" :value="modelValue" @input="$emit(`update:modelValue`, $event.target.value)" @keydown.ctrl.enter.prevent="$emit(`save`)" />',
}}))
vi.mock('@/helpers/autoSave', () => ({autoSaveSettings: {enabled: false}, useAutoSave: (check: () => Promise<void>) => { draftMocks.check = check }}))
vi.mock('@/client/generated', () => ({taskCommentsCreate: vi.fn(), taskCommentsUpdate: vi.fn(), taskAttachmentsUpload: vi.fn()}))
vi.mock('@/helpers/attachments', () => ({fetchAttachmentBlobUrl: vi.fn()}))
vi.mock('@/helpers/tasktraceDraftCache', () => ({
	readTaskTraceDraft: draftMocks.read,
	writeTaskTraceDraft: draftMocks.write,
	deleteTaskTraceDraft: draftMocks.remove,
	rememberTaskTraceDraft: vi.fn(),
	forgetRememberedTaskTraceDraft: vi.fn(),
	fileAsDataUrl: vi.fn(),
	dataUrlAsFile: vi.fn(),
}))
vi.mock('@/helpers/sharedOutstanding', () => ({invalidateTaskHistory: vi.fn(), readTaskHistory: vi.fn(async () => []), sharedOutstanding: vi.fn(), changeOutstanding: vi.fn()}))
vi.mock('./AutoSaveSettings.vue', () => ({default: {template: '<span />'}}))
vi.mock('./SharedOutstanding.vue', () => ({default: {template: '<section class="shared-outstanding-stub" />'}}))
vi.mock('./ReadonlyRichText.vue', () => ({default: {props: ['html'], template: '<span>{{ html }}</span>'}}))

let wrapper: VueWrapper
beforeEach(() => {
	// Resolve SHA-256 on the same event loop as Vue. flushPromises() does not
	// wait for the separate Web Crypto worker that the save-helper tests use.
	vi.spyOn(crypto.subtle, 'digest').mockImplementation(async (_, data) => {
		const bytes = new Uint8Array(data as ArrayBuffer)
		return Uint8Array.from(createHash('sha256').update(bytes).digest()).buffer
	})
	setActivePinia(createPinia())
	const teamStore = useTasktraceTeamStore()
	teamStore.loaded = true
	teamStore.status = {enabled: true, username: 'current', bindings: [], conflicts: [], notifications: []}
})
afterEach(() => {
	wrapper?.unmount()
	localStorage.clear()
	undoInProgress.value = false
	draftMocks.check = undefined
	autoSaveSettings.enabled = false
	vi.restoreAllMocks()
	vi.clearAllMocks()
})

describe('daily progress Undo drafts', () => {
	it('refuses a date switch while saving and allows it only after the save finishes', async () => {
		let finishSave!: () => void
		const saveGate = new Promise<void>(resolve => { finishSave = resolve })
		vi.mocked(sharedOutstanding).mockReturnValueOnce({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockImplementationOnce(async () => {
			await saveGate
			return {data: {id: 99}, request: new Request('http://localhost'), response: new Response()}
		})
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		const exposed = wrapper.vm as unknown as {switchDate: (date: string) => Promise<boolean>}
		expect(await exposed.switchDate('2026-09-17')).toBe(true)
		await wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea').setValue('<p>当前日期待保存的进展</p>')
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledTimes(1)
		expect(wrapper.get('#progress-date-81').attributes('disabled')).toBeDefined()
		expect(await exposed.switchDate('2026-09-16')).toBe(false)
		expect(wrapper.get<HTMLInputElement>('input[type=date]').element.value).toBe('2026-09-17')
		expect(wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea').element.value).toContain('当前日期待保存的进展')
		expect(wrapper.get('[role=status]').text()).toContain('完成后再切换日期')
		finishSave()
		await flushPromises()
		expect(wrapper.get('#progress-date-81').attributes('disabled')).toBeUndefined()
		expect(await exposed.switchDate('2026-09-16')).toBe(true)
		await flushPromises()
		expect(wrapper.get<HTMLInputElement>('input[type=date]').element.value).toBe('2026-09-16')
		expect(wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea').element.value).toBe('')
		expect(taskCommentsCreate).toHaveBeenCalledTimes(1)
	})

	it('does not create an empty outstanding-list comment while saving progress', async () => {
		vi.mocked(sharedOutstanding).mockReturnValue({id: undefined, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		await wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea').setValue('<p>Only progress</p>')
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		expect(changeOutstanding).not.toHaveBeenCalled()
		expect(taskCommentsCreate).toHaveBeenCalledTimes(1)
		expect(vi.mocked(taskCommentsCreate).mock.calls[0][0].headers).toMatchObject({
			'X-TaskTrace-Comment-SHA256': createHash('sha256').update('').digest('hex'),
		})
	})

	it('reuses the same save marker when a comment request is retried', async () => {
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate)
			.mockRejectedValueOnce(new Error('response lost'))
			.mockResolvedValueOnce({data: {id: 99}} as never)
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		await wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea').setValue('<p>save exactly once</p>')

		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()

		expect(taskCommentsCreate).toHaveBeenCalledTimes(2)
		const first = readTeamCommentMarker(vi.mocked(taskCommentsCreate).mock.calls[0][0].body?.comment || '')
		const second = readTeamCommentMarker(vi.mocked(taskCommentsCreate).mock.calls[1][0].body?.comment || '')
		expect(first?.id).toMatch(/^local-progress-/)
		expect(second?.id).toBe(first?.id)
	})

	it('shows and edits another member only on a date where that member has progress', async () => {
		const history = [
			{id: 10, created: '2026-09-20T08:00:00Z', comment: '<h3>每日进展 · 2026-09-20</h3><p>alice old</p>' + serializeTeamCommentMarker({id: 'alice-old', author: 'alice'})},
			{id: 11, created: '2026-09-20T09:00:00Z', comment: '<h3>每日进展 · 2026-09-20</h3><p>alice final</p>' + serializeTeamCommentMarker({id: 'alice-final', author: 'alice'})},
			{id: 12, created: '2026-09-20T09:30:00Z', comment: '<h3>每日进展 · 2026-09-20</h3><p>bob remains</p>' + serializeTeamCommentMarker({id: 'bob-final', author: 'bob'})},
		]
		vi.mocked(readTaskHistory).mockResolvedValue(history)
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		const teamStore = useTasktraceTeamStore()
		teamStore.status = {
			enabled: true,
			username: 'current',
			bindings: [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice', 'bob']}],
			conflicts: [],
			notifications: [],
		}

		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		const exposed = wrapper.vm as unknown as {switchDate: (date: string) => Promise<boolean>}
		expect(await exposed.switchDate('2026-09-20')).toBe(true)
		await flushPromises()
		const memberEditors = wrapper.findAll('.member-progress-editor')
		expect(memberEditors).toHaveLength(2)
		expect(wrapper.get('.daily-progress-editors').findAll('.member-progress-editor')).toHaveLength(2)
		expect(wrapper.html().indexOf('member-progress-list')).toBeLessThan(wrapper.html().indexOf('shared-outstanding-stub'))
		const alice = memberEditors.find(editor => editor.text().includes('alice'))!
		expect(alice.get<HTMLTextAreaElement>('textarea').element.value).toContain('alice final')

		await alice.get<HTMLTextAreaElement>('textarea').setValue('<p>alice corrected</p>')
		await alice.trigger('submit')
		await flushPromises()

		const calls = vi.mocked(taskCommentsCreate).mock.calls
		const request = calls[calls.length - 1]?.[0]
		const body = request?.body?.comment || ''
		expect(body).toContain('alice corrected')
		expect(body).toContain('data-tasktrace-team-merged="alice-old,alice-final"')
		expect(body).not.toContain('bob-final')
		expect(readTeamCommentMarker(body)).toMatchObject({author: 'alice', editor: 'current'})

		expect(await exposed.switchDate('2026-09-21')).toBe(true)
		await flushPromises()
		expect(wrapper.findAll('.member-progress-editor')).toHaveLength(0)
	})

	it('reuses the same marker when retrying an edit to another member progress', async () => {
		const history = [{
			id: 10,
			created: '2026-09-20T08:00:00Z',
			comment: '<h3>每日进展 · 2026-09-20</h3><p>alice old</p>' + serializeTeamCommentMarker({id: 'alice-old', author: 'alice'}),
		}]
		vi.mocked(readTaskHistory).mockResolvedValue(history)
		vi.mocked(taskCommentsCreate)
			.mockRejectedValueOnce(new Error('response lost'))
			.mockResolvedValueOnce({data: {id: 99}} as never)
		wrapper = mount(DailyProgressMemberEditor, {props: {taskId: 81, date: '2026-09-20', author: 'alice', editor: 'current', history}})
		await flushPromises()
		await wrapper.get<HTMLTextAreaElement>('textarea').setValue('<p>alice corrected once</p>')

		await wrapper.trigger('submit')
		await flushPromises()
		await wrapper.trigger('submit')
		await flushPromises()

		expect(taskCommentsCreate).toHaveBeenCalledTimes(2)
		const first = readTeamCommentMarker(vi.mocked(taskCommentsCreate).mock.calls[0][0].body?.comment || '')
		const second = readTeamCommentMarker(vi.mocked(taskCommentsCreate).mock.calls[1][0].body?.comment || '')
		expect(first?.id).toBeTruthy()
		expect(second?.id).toBe(first?.id)
	})

	it('refreshes collaborator editors after team comments are synchronized', async () => {
		vi.mocked(readTaskHistory).mockResolvedValue([])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		const exposed = wrapper.vm as unknown as {switchDate: (date: string) => Promise<boolean>, refreshHistory: () => Promise<boolean>}
		expect(await exposed.switchDate('2026-09-20')).toBe(true)
		expect(wrapper.findAll('.member-progress-editor')).toHaveLength(0)

		vi.mocked(readTaskHistory).mockResolvedValue([{
			id: 21,
			created: '2026-09-20T09:00:00Z',
			comment: '<h3>每日进展 · 2026-09-20</h3><p>alice synced</p>' + serializeTeamCommentMarker({id: 'alice-synced', author: 'alice'}),
		}])
		expect(await exposed.refreshHistory()).toBe(true)
		await flushPromises()

		const editor = wrapper.get('.member-progress-editor')
		expect(editor.text()).toContain('alice')
		expect(editor.get<HTMLTextAreaElement>('textarea').element.value).toContain('alice synced')
	})

	it('does not restore undone progress after switching to another date and back before autosave', async () => {
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		const {switchDate} = wrapper.vm as unknown as {switchDate: (date: string) => Promise<boolean>}
		await switchDate('2026-09-18')
		const field = wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea')
		const original = field.element.value
		await field.setValue('<p>discarded</p>')
		await draftMocks.check!()
		await field.setValue(original)
		await switchDate('2026-09-19')
		const cleared = draftMocks.remove.mock.calls.length > 0
		draftMocks.read.mockResolvedValueOnce(cleared ? null : {progress: '<p>discarded</p>'} as never)
		await switchDate('2026-09-18')
		expect(wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea').element.value).toBe(original)
		expect(draftMocks.remove).toHaveBeenCalledWith('progress', 81, '2026-09-18')
	})

	it('forgets a reverted day even if the first autosave is still pending at close', async () => {
		autoSaveSettings.enabled = true
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		const date = wrapper.get<HTMLInputElement>('input[type=date]').element.value
		const field = wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea')
		const original = field.element.value
		await field.setValue('<p>draft</p>')
		let finish!: () => void
		draftMocks.write.mockReturnValueOnce(new Promise<void>(resolve => {finish = resolve}))
		const pending = draftMocks.check!()
		await flushPromises()
		expect(draftMocks.write).toHaveBeenCalledOnce()
		await field.setValue(original)
		wrapper.unmount()
		finish()
		await pending
		expect(draftMocks.remove).toHaveBeenCalledWith('progress', 81, date)
	})

	it('caches changed progress without submitting it and clears the cache after explicit save', async () => {
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		const date = wrapper.get<HTMLInputElement>('input[type=date]').element.value
		await wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea').setValue('<p>discard this draft</p>')
		expect(undoBlockReason.value).toContain('每日进展')
		await draftMocks.check?.()
		await flushPromises()
		expect(draftMocks.write).toHaveBeenCalledWith('progress', 81, date, expect.objectContaining({progress: '<p>discard this draft</p>'}))
		await draftMocks.check?.()
		expect(draftMocks.write).toHaveBeenCalledTimes(1)
		expect(taskCommentsCreate).not.toHaveBeenCalled()
		expect(wrapper.get('[role=status]').text()).toContain('尚未保存')
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledTimes(1)
		expect(draftMocks.remove).toHaveBeenCalledWith('progress', 81, date)
	})
})

it('refreshes saved member progress without replacing an in-progress local edit', async () => {
	const record = (id: number, text: string) => ({id, created: '2026-10-13T10:00:00Z', comment: '<h3>每日进展 · 2026-10-13</h3><p>' + text + '</p>' + serializeTeamCommentMarker({id: 'revision-' + id, author: 'alice'})})
	wrapper = mount(DailyProgressMemberEditor, {props: {taskId: 81, date: '2026-10-13', author: 'alice', editor: 'current', history: [record(10, 'saved')]}})
	await flushPromises()
	await wrapper.setProps({history: [record(11, 'remote latest')]})
	await flushPromises()
	expect(wrapper.get<HTMLTextAreaElement>('textarea').element.value).toContain('remote latest')
	await wrapper.get<HTMLTextAreaElement>('textarea').setValue('<p>my unsaved correction</p>')
	await wrapper.setProps({history: [record(12, 'another remote update')]})
	await flushPromises()
	expect(wrapper.get<HTMLTextAreaElement>('textarea').element.value).toBe('<p>my unsaved correction</p>')
	expect(wrapper.get('button[type=submit]').attributes('disabled')).toBeUndefined()
	expect(taskCommentsCreate).not.toHaveBeenCalled()
})


describe('web progress save reliability', () => {
	it('recovers a transient history failure with one click on the own-progress editor', async () => {
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		await wrapper.get('.daily-progress__editor textarea').setValue('<p>save once</p>')
		vi.mocked(readTaskHistory).mockRejectedValueOnce({status: 503})
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await vi.waitFor(() => expect(wrapper.get('[role=status]').text()).toContain('已正式保存'))
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		expect(taskCommentsCreate).toHaveBeenCalledWith(expect.objectContaining({body: expect.objectContaining({comment: expect.stringContaining('save once')})}))
	})

	it('recovers a transient history failure on the first submit for a member revision', async () => {
		const history = [{id: 21, comment: '<h3>每日进展 · 2026-12-02</h3><p>member old</p>' + serializeTeamCommentMarker({id: 'member-old', author: 'alice'})}]
		vi.mocked(readTaskHistory).mockReset().mockRejectedValueOnce({status: 503}).mockResolvedValue(history)
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		wrapper = mount(DailyProgressMemberEditor, {props: {taskId: 81, date: '2026-12-02', author: 'alice', editor: 'current', history}})
		await flushPromises()
		await wrapper.get('textarea').setValue('<p>member edited</p>')
		await wrapper.trigger('submit')
		await vi.waitFor(() => expect(wrapper.get('[role=status]').text()).toContain('当天进展已保存'))
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		expect(taskCommentsCreate).toHaveBeenCalledWith(expect.objectContaining({body: expect.objectContaining({comment: expect.stringContaining('data-tasktrace-team-merged="member-old"')})}))
	})
	it('prevents saving a partial draft while pasted images are being inserted', async () => {
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		const editor = wrapper.getComponent({name: 'ProgressTestEditor'})
		const area = editor.get('textarea')
		const button = wrapper.get('.daily-progress__heading-row button')
		await area.setValue('<p>Text and pasted image</p>')
		editor.vm.$emit('uploading', true)
		await flushPromises()

		expect(button.attributes('disabled')).toBeDefined()
		expect(button.text()).toContain('正在插入')
		await area.trigger('keydown', {key: 'Enter', ctrlKey: true})
		expect(taskCommentsCreate).not.toHaveBeenCalled()

		await area.setValue('<p>Text and pasted image</p><img src="/api/v1/tasks/81/attachments/9">')
		editor.vm.$emit('uploading', false)
		await flushPromises()
		await button.trigger('click')
		await flushPromises()

		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		expect(taskCommentsCreate).toHaveBeenCalledWith(expect.objectContaining({body: expect.objectContaining({comment: expect.stringContaining('/attachments/9')})}))
	})
	it('reports a committed save as successful when its follow-up history read fails', async () => {
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		await wrapper.get('.daily-progress__editor textarea').setValue('<p>saved successfully</p>')
		vi.mocked(readTaskHistory).mockResolvedValueOnce([]).mockRejectedValueOnce(new Error('history unavailable'))
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		expect(wrapper.get('[role=status]').text()).toContain('已正式保存')
		const exposed = wrapper.vm as unknown as {refreshHistory: () => Promise<boolean>}
		expect(await exposed.refreshHistory()).toBe(false)
		expect(wrapper.get('[role=status]').text()).toContain('已正式保存')
		expect(wrapper.emitted('saved')).toHaveLength(1)
	})
	it('keeps edits made while the write reply is pending as an unsaved draft', async () => {
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		let finish!: (result: never) => void
		vi.mocked(taskCommentsCreate).mockImplementationOnce(() => new Promise<never>(resolve => {finish = resolve}))
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		const editor = wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea')
		await editor.setValue('<p>submitted version</p>')
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		await editor.setValue('<p>newer unsaved edit</p>')
		finish({data: {id: 99}} as never)
		await flushPromises()
		expect(editor.element.value).toBe('<p>newer unsaved edit</p>')
		expect(undoBlockReason.value).toContain('每日进展')
		expect(wrapper.get('[role=status]').text()).toContain('尚未保存')
	})
})

it('does not overwrite another member date after changing editor identity during a save', async () => {
	vi.mocked(readTaskHistory).mockReset().mockResolvedValue([])
	let finish!: (value: never) => void
	vi.mocked(taskCommentsCreate).mockImplementationOnce(() => new Promise<never>(resolve => {finish = resolve}))
	wrapper = mount(DailyProgressMemberEditor, {props: {taskId: 81, date: '2026-12-01', author: 'alice', editor: 'current', history: []}})
	await flushPromises()
	await wrapper.get('textarea').setValue('<p>alice submitted</p>')
	await wrapper.trigger('submit'); await flushPromises()
	await wrapper.setProps({taskId: 82, date: '2026-12-02', author: 'bob', history: [{id: 25, comment: '<h3>每日进展 · 2026-12-02</h3><p>bob latest</p>' + serializeTeamCommentMarker({id: 'bob', author: 'bob'})}]})
	await flushPromises()
	finish({data: {id: 99}} as never); await flushPromises()
	expect(wrapper.get<HTMLTextAreaElement>('textarea').element.value).toContain('bob latest')
	expect(wrapper.get('[role=status]').text()).not.toContain('alice')
	const calls = vi.mocked(taskCommentsCreate).mock.calls
	expect(calls[calls.length - 1][0].path.task).toBe(81)
})

it('does not rewrite unchanged progress just because its saved heading references older revisions', async () => {
	vi.mocked(readTaskHistory).mockReset().mockResolvedValue([{id: 21, comment: '<h3 data-tasktrace-merged="10">每日进展 · 2026-12-02</h3><p>already saved</p>' + serializeTeamCommentMarker({id: 'existing-saved', author: 'current'})}])
	wrapper = mount(DailyProgress, {props: {taskId: 81}})
	await flushPromises()
	const exposed = wrapper.vm as unknown as {switchDate: (day: string) => Promise<boolean>}
	await exposed.switchDate('2026-12-02')
	const before = vi.mocked(readTaskHistory).mock.calls.length
	await wrapper.get('.daily-progress__heading-row button').trigger('click')
	await flushPromises()
	expect(readTaskHistory).toHaveBeenCalledTimes(before)
	expect(taskCommentsCreate).not.toHaveBeenCalled()
	expect(wrapper.get('[role=status]').text()).toContain('没有需要保存的修改')
})

describe('daily progress editor isolation', () => {
	const day = '2026-12-01'
	const member = {id: 10, comment: '<h3>每日进展 · 2026-12-01</h3><p>member text</p>' + serializeTeamCommentMarker({id: 'alice-first', author: 'alice'})}
	const controls = () => wrapper.vm as unknown as {switchDate: (day: string) => Promise<boolean>, refreshHistory: () => Promise<boolean>}
	async function openDay() {
		wrapper = mount(DailyProgress, {props: {taskId: 81}})
		await flushPromises()
		expect(await controls().switchDate(day)).toBe(true)
		await flushPromises()
	}

	it('updates a clean editor and its status when only the archive flag changes', async () => {
		const row = {id: 20, comment: '<h3>每日进展 · 2026-12-01</h3><p>my text</p>' + serializeTeamCommentMarker({id: 'mine', author: 'current'})}
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([row])
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea')
		expect(editor.element.value).toContain('my text')
		for (const archived of [true, false]) {
			const next = {...row, progress_archived: archived}
			vi.mocked(readTaskHistory).mockResolvedValue([next])
			await controls().refreshHistory()
			await flushPromises()
			expect(editor.element.value).toBe(archived ? '' : '<p>my text</p>')
			expect(wrapper.get('[role=status]').text()).toContain(archived ? '尚无进展' : '已载入')
			expect(wrapper.getComponent(ProgressDatePicker).props('markedDates')).toEqual(archived ? [] : [day])
		}
		expect(undoBlockReason.value).toBe('')
	})

	it('removes archived dates, references and clean member editors without clearing a dirty draft', async () => {
		const current = {id: 20, comment: '<h3>每日进展 · 2026-12-01</h3><p>my text</p>' + serializeTeamCommentMarker({id: 'mine', author: 'current'})}
		const earlier = {id: 19, comment: '<h3>每日进展 · 2026-11-30</h3><p>previous</p>' + serializeTeamCommentMarker({id: 'earlier', author: 'current'})}
		const history = [member, current, earlier]
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue(history)
		await openDay()
		const picker = () => wrapper.getComponent(ProgressDatePicker).props('markedDates')
		expect(picker()).toContain(day)
		expect(wrapper.findComponent(DailyProgressMemberEditor).exists()).toBe(true)
		expect(wrapper.get('.reference-picker button').attributes('disabled')).toBeUndefined()
		const editor = wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea')
		await editor.setValue('<p>work in progress</p>')
		vi.mocked(readTaskHistory).mockResolvedValue(history.map(row => ({...row, progress_archived: true})))
		await controls().refreshHistory()
		await flushPromises()
		expect(picker()).toEqual([])
		expect(wrapper.get('.reference-picker button').attributes('disabled')).toBeDefined()
		expect(wrapper.findComponent(DailyProgressMemberEditor).exists()).toBe(false)
		expect(editor.element.value).toContain('work in progress')
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		expect(taskCommentsCreate).not.toHaveBeenCalled()
		expect(taskCommentsUpdate).not.toHaveBeenCalled()
		expect(wrapper.get('[role=status]').text()).toContain('已在其他地方修改')
		expect(editor.element.value).toContain('work in progress')
	})

	it('keeps missing-source quotes visible and separate from the editor through a shared save', async () => {
		const teamStore = useTasktraceTeamStore()
		teamStore.status.bindings = [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice']}]
		const quote = serializeProgressReferences([{id: 'r0123456789abcdef0123456789abcdef', taskId: 81, date: '2026-11-30', commentIds: [], sourceMissing: true, html: '<p>历史快照</p><p><img src="/api/v2/tasks/81/attachments/4"></p>'}])
		const marker = serializeTeamCommentMarker({id: 'old-team-id', author: 'current'})
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([{id: 5, comment: '<h3>每日进展 · 2026-12-01</h3><p>更正</p>' + quote + marker}])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		await openDay()
		await wrapper.get('.reference-toggle').trigger('click')
		expect(wrapper.get('.reference-heading').text()).toContain('原记录已不可用')
		expect(wrapper.find('.reference-heading a').exists()).toBe(false)
		expect(wrapper.get('.progress-reference').text()).toContain('历史快照')
		const editor = wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea')
		expect(editor.element.value).toBe('<p>更正</p>')
		await editor.setValue('<p>再次更正</p>')
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		expect(vi.mocked(taskCommentsCreate).mock.calls[0][0].body?.comment).toContain('<p>再次更正</p>' + quote)
	})

	it('submits a new revision with exactly one fresh marker when only a reference is removed', async () => {
		const teamStore = useTasktraceTeamStore()
		teamStore.status.bindings = [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice']}]
		const marker = serializeTeamCommentMarker({id: 'old-team-id', author: 'current'})
		const quote = serializeProgressReferences([{id: 'r0123456789abcdef0123456789abcdef', taskId: 81, date: '2026-11-30', commentIds: [1], html: '<p>already fixed</p>'}])
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([{id: 5, comment: '<h3>每日进展 · 2026-12-01</h3><p>unchanged body' + marker + '</p>' + quote}])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		await openDay()
		await wrapper.get('.reference-toggle').trigger('click')
		await wrapper.get('.reference-heading button').trigger('click')
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		const body = vi.mocked(taskCommentsCreate).mock.calls[0][0].body?.comment || ''
		expect(body).toContain('data-tasktrace-team-merged="old-team-id"')
		expect(body).toContain('<p>unchanged body</p>')
		expect(body).not.toContain('already fixed')
		expect(body).not.toContain(marker)
		expect(body.match(/<!--tasktrace-team:/g)).toHaveLength(1)
	})

	it('keeps a member editor mounted while paste and save are pending', async () => {
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([member])
		let release!: () => void
		const gate = new Promise<void>(resolve => {release = resolve})
		vi.mocked(taskCommentsCreate).mockImplementationOnce(async () => {
			await gate
			return {data: {id: 99}} as never
		})
		await openDay()
		const second = {id: 11, comment: '<h3>每日进展 · 2026-12-01</h3><p>another editor</p>' + serializeTeamCommentMarker({id: 'bob-first', author: 'bob'})}
		vi.mocked(readTaskHistory).mockResolvedValue([member, second])
		await controls().refreshHistory()
		await flushPromises()
		const form = wrapper.findAllComponents(DailyProgressMemberEditor).find(child => child.props('author') === 'bob')!
		const editor = form.getComponent({name: 'ProgressTestEditor'})
		editor.vm.$emit('uploading', true)
		await flushPromises()
		expect(wrapper.get('#progress-date-81').attributes('disabled')).toBeDefined()
		expect(await controls().switchDate('2026-12-02')).toBe(false)
		await form.get('textarea').setValue('<p>revised</p><img src="/api/v1/tasks/81/attachments/7">')
		editor.vm.$emit('uploading', false)
		await flushPromises()
		await form.trigger('submit')
		await flushPromises()
		expect(wrapper.get('#progress-date-81').attributes('disabled')).toBeDefined()
		expect(await controls().switchDate('2026-12-02')).toBe(false)
		release()
		await flushPromises()
		expect(draftMocks.remove).toHaveBeenCalledWith('progress', 81, day + '--bob')
		expect(await controls().switchDate('2026-12-02')).toBe(true)
	})

	it('checks the original ordinary progress version even after a refresh and date switch', async () => {
		const marker = serializeTeamCommentMarker({id: 'local-progress-original', author: 'current'})
		const original = '<h3>每日进展 · 2026-12-01</h3>\r\n<p>我的原文</p>' + marker
		const remote = original.replace('我的原文', '另一个窗口的修改')
		const checksum = async (text: string) => {
			const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text))
			return [...new Uint8Array(digest)].map(byte => byte.toString(16).padStart(2, '0')).join('')
		}
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([{id: 20, comment: original}])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsUpdate).mockRejectedValueOnce({status: 409, code: 4098, detail: 'Progress changed'})
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea')
		await editor.setValue('<p>my unsaved edit</p>')
		vi.mocked(readTaskHistory).mockResolvedValue([{id: 20, comment: remote}])
		await controls().refreshHistory()
		await controls().switchDate('2026-12-02')
		await controls().switchDate(day)
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await vi.waitFor(() => expect(wrapper.get('[role=status]').text()).toContain('已在其他地方修改'))
		expect(taskCommentsUpdate).toHaveBeenCalledOnce()
		expect(vi.mocked(taskCommentsUpdate).mock.calls[0][0].headers).toMatchObject({'X-TaskTrace-Comment-SHA256': await checksum(original)})
		expect(editor.element.value).toContain('my unsaved edit')
		expect(wrapper.emitted('saved')).toBeUndefined()
		expect(taskCommentsCreate).not.toHaveBeenCalled()
		await wrapper.get('details.progress-reference button').trigger('click')
		expect(editor.element.value).toContain('my unsaved edit')
		expect(taskCommentsUpdate).toHaveBeenCalledOnce()
		vi.mocked(taskCommentsUpdate).mockResolvedValueOnce({data: {id: 20}} as never)
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await vi.waitFor(() => expect(wrapper.emitted('saved')).toHaveLength(1))
		expect(vi.mocked(taskCommentsUpdate).mock.calls[1][0].headers).toMatchObject({'X-TaskTrace-Comment-SHA256': await checksum(remote)})
	})

	it('removes the cached member draft when a user undoes all changes', async () => {
		autoSaveSettings.enabled = true
		wrapper = mount(DailyProgressMemberEditor, {props: {taskId: 81, date: day, author: 'alice', editor: 'current', history: [member]}})
		await flushPromises()
		const text = wrapper.get<HTMLTextAreaElement>('textarea')
		const original = text.element.value
		await text.setValue('<p>do not restore this reverted edit</p>')
		await draftMocks.check!()
		expect(draftMocks.write).toHaveBeenCalledOnce()
		await text.setValue(original)
		await draftMocks.check!()
		expect(draftMocks.remove).toHaveBeenCalledWith('progress', 81, day + '--alice')
		expect(undoBlockReason.value).toBe('')
	})

	it('uses a valid stable draft key for the same member across account formats', async () => {
		wrapper = mount(DailyProgressMemberEditor, {props: {taskId: 81, date: day, author: 'CHINA\\Alice', editor: 'current', history: [member]}})
		await flushPromises()
		expect(draftMocks.read).toHaveBeenCalledWith('progress', 81, day + '--alice')
		await wrapper.get('textarea').setValue('<p>still editing</p>')
		await wrapper.setProps({author: 'alice@example.com'})
		await flushPromises()
		expect(wrapper.get<HTMLTextAreaElement>('textarea').element.value).toContain('still editing')
		await wrapper.setProps({author: 'CHINA\\中文账号'})
		await flushPromises()
		expect(draftMocks.read).toHaveBeenLastCalledWith('progress', 81, expect.stringMatching(/^[A-Za-z0-9._-]{1,120}$/))
	})

	it.each(['current', 'alice'])('loads the combined progress of %s and supersedes only reviewed branches on save', async author => {
		useTasktraceTeamStore().status.bindings = [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice']}]
		const history = ['z-last', 'a-first'].map((key, index) => ({
			id: 10 + index,
			created: day + 'T10:00:00.326Z',
			comment: '<h3 data-tasktrace-team-merged="base">每日进展 · 2026-12-01</h3><p>shared</p><p>' + key + '</p>' + serializeTeamCommentMarker({id: key, author}),
		}))
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue(history)
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>(author === 'current' ? '.daily-progress__editor textarea' : '.member-progress-editor textarea')
		expect(editor.element.value).toBe('<p>shared</p><p>a-first</p><p>z-last</p>')
		await editor.setValue(editor.element.value + '<p>reviewed</p>')
		vi.mocked(readTaskHistory).mockResolvedValue([...history].reverse())
		if (author === 'current') await wrapper.get('.daily-progress__heading-row button').trigger('click')
		else await wrapper.get('.member-progress-editor').trigger('submit')
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		const saved = vi.mocked(taskCommentsCreate).mock.calls[0][0]
		expect(saved.headers).toMatchObject({'X-TaskTrace-Comment-SHA256': createHash('sha256').update(history[0].comment).digest('hex')})
		expect(saved.body?.comment).toContain('<p>shared</p><p>a-first</p><p>z-last</p><p>reviewed</p>')
		expect(readTeamCommentMarker(saved.body?.comment || '')?.author).toBe(author)
	})

	it.each(['current', 'alice'])('requires review for %s when a late common parent changes only the merged body', async author => {
		useTasktraceTeamStore().status.bindings = [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice']}]
		const revision = (id: number, key: string, body: string) => ({
			id, created: day + 'T10:00:00Z',
			comment: '<h3' + (key === 'base' ? '' : ' data-tasktrace-team-merged="base"') + '>每日进展 · ' + day + '</h3>' + body + serializeTeamCommentMarker({id: key, author}),
		})
		const base = revision(9, 'base', '<p>A0</p><p>B0</p>')
		const left = revision(10, 'left', '<p>A1</p><p>B0</p>')
		const right = revision(11, 'right', '<p>A0</p><p>B1</p>')
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([right, left])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>(author === 'current' ? '.daily-progress__editor textarea' : '.member-progress-editor textarea')
		const submit = () => author === 'current' ? wrapper.get('.daily-progress__heading-row button').trigger('click') : wrapper.get('.member-progress-editor').trigger('submit')
		expect(editor.element.value).toBe('<p>A1</p><p>B0</p><p>A0</p><p>B1</p>')
		await editor.setValue('<p>keep this draft</p>')
		vi.mocked(readTaskHistory).mockResolvedValue([left, base, right])
		await submit()
		await flushPromises()
		expect(taskCommentsCreate).not.toHaveBeenCalled()
		expect(editor.element.value).toBe('<p>keep this draft</p>')
		const preview = wrapper.get('details.progress-reference')
		expect(preview.text()).toContain('A1')
		expect(preview.text()).toContain('B1')
		expect(preview.text()).not.toMatch(/A0|B0/)
		await preview.get('button').trigger('click')
		await editor.setValue('<p>A1</p><p>B1</p><p>reviewed draft</p>')
		await submit()
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		expect(vi.mocked(taskCommentsCreate).mock.calls[0][0].headers).toMatchObject({
			'X-TaskTrace-Comment-SHA256': createHash('sha256').update(right.comment).digest('hex'),
		})
	})

	it.each(['current', 'alice'])('guards %s against a concurrent branch arriving behind the primary version', async author => {
		const teamStore = useTasktraceTeamStore()
		teamStore.status.bindings = [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice']}]
		const revision = (id: number, key: string) => ({
			id,
			created: '2026-12-01T10:00:00Z',
			comment: '<h3 data-tasktrace-team-merged="base">每日进展 · 2026-12-01</h3><p>' + key + '</p>' + serializeTeamCommentMarker({id: key, author}),
		})
		const primary = revision(10, 'z-last')
		const late = revision(11, 'a-first')
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([primary])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>(author === 'current' ? '.daily-progress__editor textarea' : '.member-progress-editor textarea')
		const submit = () => author === 'current' ? wrapper.get('.daily-progress__heading-row button').trigger('click') : wrapper.get('.member-progress-editor').trigger('submit')
		await editor.setValue('<p>unsaved draft</p>')
		vi.mocked(readTaskHistory).mockResolvedValue([primary, late])
		await submit()
		await flushPromises()
		expect(taskCommentsCreate).not.toHaveBeenCalled()
		expect(editor.element.value).toContain('unsaved draft')
		const preview = wrapper.get('details.progress-reference')
		expect(preview.text()).toContain('a-first')
		expect(preview.text()).toContain('z-last')
		await preview.get('button').trigger('click')
		await editor.setValue('<p>both branches reviewed</p>')
		await submit()
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		const saved = vi.mocked(taskCommentsCreate).mock.calls[0][0]
		expect(saved.headers).toMatchObject({'X-TaskTrace-Comment-SHA256': createHash('sha256').update(primary.comment).digest('hex')})
		const html = new DOMParser().parseFromString(saved.body?.comment || '', 'text/html')
		expect(html.querySelector('h3')?.getAttribute('data-tasktrace-team-merged')?.split(',').sort()).toEqual(['a-first', 'base', 'z-last'])
	})

	it.each(['current', 'alice'])('keeps the draft for %s until a concurrent shared revision is reviewed', async author => {
		const teamStore = useTasktraceTeamStore()
		teamStore.status.bindings = [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice']}]
		const note = (id: number, content: string) => ({id, comment: '<h3>每日进展 · 2026-12-01</h3><p>' + content + '</p>' + serializeTeamCommentMarker({id: 'shared-' + id, author})})
		const first = note(11, 'original')
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([first])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockResolvedValue({data: {id: 99}} as never)
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>(author === 'current' ? '.daily-progress__editor textarea' : '.member-progress-editor textarea')
		const submit = () => author === 'current' ? wrapper.get('.daily-progress__heading-row button').trigger('click') : wrapper.get('.member-progress-editor').trigger('submit')
		await editor.setValue('<p>local draft</p>')
		vi.mocked(readTaskHistory).mockResolvedValue([first, note(12, 'remote revision')])
		await controls().refreshHistory()
		await submit()
		await flushPromises()
		expect(taskCommentsCreate).not.toHaveBeenCalled()
		expect(editor.element.value).toContain('local draft')
		await wrapper.get('details.progress-reference button').trigger('click')
		expect(taskCommentsCreate).not.toHaveBeenCalled()
		await editor.setValue('<p>local draft and remote revision</p>')
		await submit()
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		const body = vi.mocked(taskCommentsCreate).mock.calls[0][0].body?.comment
		expect(body).toContain('local draft and remote revision')
		expect(body).toContain('shared-12')
		expect(vi.mocked(taskCommentsCreate).mock.calls[0][0].headers).toMatchObject({
			'X-TaskTrace-Comment-SHA256': createHash('sha256').update(note(12, 'remote revision').comment).digest('hex'),
		})
	})

	it('offers review when the server rejects a member revision changed between the read and write', async () => {
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([member])
		await openDay()
		const form = wrapper.get('.member-progress-editor')
		await form.get('textarea').setValue('<p>do not overwrite</p>')
		vi.mocked(taskCommentsCreate).mockImplementationOnce(async () => {
			vi.mocked(readTaskHistory).mockResolvedValue([{...member, comment: member.comment.replace('member text', 'changed after preflight')}])
			throw {status: 409, code: 4098}
		})
		await form.trigger('submit')
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		expect(form.get('details.progress-reference').text()).toContain('请核对')
		expect(form.get<HTMLTextAreaElement>('textarea').element.value).toContain('do not overwrite')
		expect(wrapper.emitted('saved')).toBeUndefined()
	})

	it('keeps a dirty member editor visible when a refresh removes its last revision', async () => {
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([member])
		await openDay()
		await wrapper.get('.member-progress-editor textarea').setValue('<p>do not lose this</p>')
		vi.mocked(readTaskHistory).mockResolvedValue([])
		await controls().refreshHistory()
		await flushPromises()
		await wrapper.get('.member-progress-editor').trigger('submit')
		await flushPromises()
		expect(taskCommentsCreate).not.toHaveBeenCalled()
		expect(wrapper.get<HTMLTextAreaElement>('.member-progress-editor textarea').element.value).toContain('do not lose this')
		expect(wrapper.get('details.progress-reference').text()).toContain('已被删除')
	})

	it.each(['current', 'alice'])('reviews a correction to the same marker before retrying a lost save for %s', async author => {
		useTasktraceTeamStore().status.bindings = [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice']}]
		const initial = author === 'current' ? [] : [member]
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue(initial)
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockReset().mockRejectedValueOnce(new TaskSaveTimeoutError()).mockResolvedValue({data: {id: 100}} as never)
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>(author === 'current' ? '.daily-progress__editor textarea' : '.member-progress-editor textarea')
		const submit = () => author === 'current' ? wrapper.get('.daily-progress__heading-row button').trigger('click') : wrapper.get('.member-progress-editor').trigger('submit')
		await editor.setValue('<p>first attempt</p>')
		await submit()
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		const sent = vi.mocked(taskCommentsCreate).mock.calls[0][0].body!.comment!
		const correction = sent.replace('first attempt', 'correction on another device')
		vi.mocked(readTaskHistory).mockResolvedValue([...initial, {id: 99, comment: correction}])
		await editor.setValue('<p>my later edits</p>')
		await submit()
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		expect(wrapper.emitted('saved')).toBeUndefined()
		expect(editor.element.value).toContain('my later edits')
		expect(wrapper.get('details.progress-reference').text()).toContain('correction on another device')
		await wrapper.get('details.progress-reference button').trigger('click')
		await editor.setValue('<p>first attempt</p>')
		await submit()
		await flushPromises()
		const next = vi.mocked(taskCommentsCreate).mock.calls[1][0]
		expect(readTeamCommentMarker(next.body!.comment!)?.id).not.toBe(readTeamCommentMarker(sent)?.id)
		expect(next.headers).toMatchObject({'X-TaskTrace-Comment-SHA256': createHash('sha256').update(correction).digest('hex')})
	})

	it('acknowledges a first shared save on the next click without submitting a self-referencing revision', async () => {
		useTasktraceTeamStore().status.bindings = [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice']}]
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		vi.mocked(taskCommentsCreate).mockReset().mockRejectedValueOnce(new TaskSaveTimeoutError()).mockResolvedValue({data: {id: 99}} as never)
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea')
		const submit = () => wrapper.get('.daily-progress__heading-row button').trigger('click')
		await editor.setValue('<p>late reply</p>')
		await submit()
		await flushPromises()
		const first = vi.mocked(taskCommentsCreate).mock.calls[0][0].body!.comment!
		const received = first.replace('<h3>', '<h3 data-tasktrace-team-merged="tasktrace-empty-day-v1">')
		vi.mocked(readTaskHistory).mockResolvedValue([{id: 99, comment: received}])
		await submit()
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		expect(wrapper.emitted('saved')).toHaveLength(1)
		expect(undoBlockReason.value).toBe('')
		await editor.setValue('<p>follow-up</p>')
		await submit()
		await flushPromises()
		const next = vi.mocked(taskCommentsCreate).mock.calls[1][0]
		expect(next.body!.comment).toContain(readTeamCommentMarker(first)!.id)
		expect(readTeamCommentMarker(next.body!.comment!)?.id).not.toBe(readTeamCommentMarker(first)!.id)
		expect(next.headers).toMatchObject({'X-TaskTrace-Comment-SHA256': createHash('sha256').update(received).digest('hex')})
	})

	it('ignores changes to a different author or date and recognizes an acknowledged member retry', async () => {
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([member])
		await openDay()
		const form = wrapper.get('.member-progress-editor')
		await form.get('textarea').setValue('<p>safe edit</p>')
		const other = {...member, id: 21, comment: member.comment.replace('2026-12-01', '2026-12-02').replace('member text', 'unrelated date')}
		const another = {id: 22, comment: '<h3>每日进展 · 2026-12-01</h3><p>other author</p>' + serializeTeamCommentMarker({id: 'bob-new', author: 'bob'})}
		vi.mocked(readTaskHistory).mockResolvedValue([member, other, another])
		vi.mocked(taskCommentsCreate).mockRejectedValueOnce(new Error('lost response')).mockResolvedValueOnce({data: {id: 99}} as never)
		await form.trigger('submit')
		await flushPromises()
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
		const first = vi.mocked(taskCommentsCreate).mock.calls[0][0].body!.comment!
		vi.mocked(readTaskHistory).mockResolvedValue([member, other, another, {id: 99, comment: first}])
		await form.trigger('submit')
		await flushPromises()
		expect(wrapper.find('details.progress-reference').exists()).toBe(false)
		expect(wrapper.emitted('saved')).toHaveLength(1)
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
	})

	it('does not label a saved copy as an unsaved draft after a close during save', async () => {
		const marker = serializeTeamCommentMarker({id: 'existing', author: 'current'})
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([{id: 20, comment: '<h3>每日进展 · 2026-12-01</h3><p>saved</p>' + marker}])
		draftMocks.read.mockResolvedValueOnce(null).mockResolvedValueOnce({progress: '<p>saved' + marker + '</p>'} as never)
		await openDay()
		expect(wrapper.get('[role=status]').text()).toContain('已载入')
		expect(undoBlockReason.value).toBe('')
	})

	it.each(['current', 'alice'])('applies a deferred sync when %s undoes the last local edit', async author => {
		const original = {id: 10, comment: '<h3>每日进展 · ' + day + '</h3><p>original</p>' + serializeTeamCommentMarker({id: 'original', author})}
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([original])
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>(author === 'current' ? '.daily-progress__editor textarea' : '.member-progress-editor textarea')
		await editor.setValue('<p>typing</p>')
		vi.mocked(readTaskHistory).mockResolvedValue([{...original, comment: original.comment.replace('<p>original</p>', '<p>corrected</p>')}])
		expect(await controls().refreshHistory()).toBe(true)
		await flushPromises()
		expect(editor.element.value).toBe('<p>typing</p>')
		await editor.setValue('<p>original</p>')
		await flushPromises()
		expect(editor.element.value).toBe('<p>corrected</p>')
		expect(undoBlockReason.value).toBe('')
		expect(taskCommentsCreate).not.toHaveBeenCalled()
	})

	async function startDelayedSave() {
		useTasktraceTeamStore().status.bindings = [{root_task_id: 81, task_ids: [], owner: 'current', members: ['alice']}]
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([member])
		vi.mocked(sharedOutstanding).mockReturnValue({id: 1, items: []})
		let finish!: (result: never) => void
		vi.mocked(taskCommentsCreate).mockReset().mockImplementationOnce(() => new Promise<never>(resolve => {finish = resolve}))
		await openDay()
		const editor = wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea')
		await editor.setValue('<p>submitted</p>')
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		const saved = {id: 99, comment: vi.mocked(taskCommentsCreate).mock.calls[0][0].body!.comment!}
		return {editor, saved, finish: () => finish({data: saved} as never)}
	}

	it.each(['edit', 'deletion'])('preserves a synchronized member %s when an earlier save returns', async change => {
		const {editor, finish} = await startDelayedSave()
		const rows = change === 'edit' ? [{...member, comment: member.comment.replace('member text', 'remote correction')}] : []
		vi.mocked(readTaskHistory).mockResolvedValueOnce(rows).mockRejectedValue(new Error('temporarily offline'))
		const memberText = () => wrapper.findAll<HTMLTextAreaElement>('.member-progress-editor textarea')[0]?.element.value
		expect(await controls().refreshHistory()).toBe(true)
		await flushPromises()
		const expected = change === 'edit' ? '<p>remote correction</p>' : undefined
		expect(memberText()).toBe(expected)
		finish()
		await flushPromises()
		expect(memberText()).toBe(expected)
		expect(editor.element.value).toBe('<p>submitted</p>')
		expect(wrapper.emitted('saved')).toHaveLength(1)
	})

	it.each(['correction', 'archive', 'deletion'])('honors a remote %s of the new row before the save response arrives', async change => {
		const {editor, saved, finish} = await startDelayedSave()
		const rows = change === 'deletion' ? [] : [{...saved, comment: saved.comment.replace('submitted', 'corrected'), progress_archived: change === 'archive'}]
		vi.mocked(readTaskHistory).mockResolvedValue(rows)
		expect(await controls().refreshHistory()).toBe(true)
		finish()
		await flushPromises()
		expect(editor.element.value).toBe(change === 'correction' ? '<p>corrected</p>' : '')
		expect(wrapper.getComponent(ProgressDatePicker).props('markedDates')).toEqual(change === 'correction' ? [day] : [])
		expect(undoBlockReason.value).toBe('')
		expect(wrapper.emitted('saved')).toHaveLength(1)
	})

	it('keeps later typing based on the submitted version until the synchronized correction is reviewed', async () => {
		const {editor, saved, finish} = await startDelayedSave()
		vi.mocked(readTaskHistory).mockResolvedValue([{...saved, comment: saved.comment.replace('submitted', 'remote correction')}])
		await controls().refreshHistory()
		await editor.setValue('<p>still typing</p>')
		finish()
		await flushPromises()
		expect(editor.element.value).toBe('<p>still typing</p>')
		expect(undoBlockReason.value).toContain('每日进展')
		await wrapper.get('.daily-progress__heading-row button').trigger('click')
		await flushPromises()
		expect(wrapper.get('details.progress-reference').text()).toContain('remote correction')
		expect(taskCommentsCreate).toHaveBeenCalledOnce()
	})

	it('reconciles a read that preceded the commit without replacing newer typing', async () => {
		const {editor, saved, finish} = await startDelayedSave()
		expect(await controls().refreshHistory()).toBe(true)
		let release!: () => void
		vi.mocked(readTaskHistory).mockImplementationOnce(() => new Promise(resolve => {release = () => resolve([saved])}))
		finish()
		await flushPromises()
		expect(readTaskHistory).toHaveBeenLastCalledWith(81, {fresh: true})
		await editor.setValue('<p>typed during verification</p>')
		release()
		await flushPromises()
		expect(wrapper.find('.member-progress-editor').exists()).toBe(false)
		expect(wrapper.getComponent(ProgressDatePicker).props('markedDates')).toEqual([day])
		expect(editor.element.value).toBe('<p>typed during verification</p>')
		expect(undoBlockReason.value).toContain('每日进展')
	})

	it.each(['task', 'day'])('ignores delayed save verification after switching %s', async target => {
		const {saved, finish} = await startDelayedSave()
		await controls().refreshHistory()
		let release!: () => void
		vi.mocked(readTaskHistory).mockImplementationOnce(() => new Promise(resolve => {release = () => resolve([member, saved])})).mockResolvedValue([])
		finish()
		await flushPromises()
		expect(release).toBeDefined()
		if (target === 'task') await wrapper.setProps({taskId: 82})
		else expect(await controls().switchDate('2026-12-02')).toBe(true)
		await flushPromises()
		release()
		await flushPromises()
		expect(wrapper.getComponent(ProgressDatePicker).props('markedDates')).toEqual([])
		expect(wrapper.find('.member-progress-editor').exists()).toBe(false)
		expect(wrapper.get<HTMLTextAreaElement>('.daily-progress__editor textarea').element.value).toBe('')
	})

	it('does not reopen an archived member revision when an old reference picker request completes', async () => {
		const earlier = {...member, id: 5, comment: member.comment.replace(day, '2026-11-30')}
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([member, earlier])
		await openDay()
		let release!: () => void
		vi.mocked(readTaskHistory).mockImplementationOnce(() => new Promise(resolve => {release = () => resolve([member, earlier])})).mockResolvedValue([earlier])
		await wrapper.get('.reference-picker button').trigger('click')
		await controls().refreshHistory()
		await flushPromises()
		expect(wrapper.find('.member-progress-editor').exists()).toBe(false)
		release()
		await flushPromises()
		expect(wrapper.find('.member-progress-editor').exists()).toBe(false)
	})

	it('ignores an old refresh arriving after a new date has loaded', async () => {
		vi.mocked(readTaskHistory).mockReset().mockResolvedValue([member])
		await openDay()
		let finish!: () => void
		const gate = new Promise<void>(resolve => {finish = resolve})
		vi.mocked(readTaskHistory).mockImplementationOnce(async () => {
			await gate
			return []
		})
		const earlier = controls().refreshHistory()
		await controls().switchDate('2026-12-02')
		await controls().switchDate(day)
		await flushPromises()
		expect(wrapper.find('.member-progress-editor').exists()).toBe(true)
		finish()
		await earlier
		await flushPromises()
		expect(wrapper.find('.member-progress-editor').exists()).toBe(true)
	})
})
