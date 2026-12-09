import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {createPinia, setActivePinia} from 'pinia'
import {mount, flushPromises, type VueWrapper} from '@vue/test-utils'
import DailyProgress from './DailyProgress.vue'
import DailyProgressMemberEditor from './DailyProgressMemberEditor.vue'
import {taskCommentsCreate} from '@/client/generated'
import {changeOutstanding, readTaskHistory, sharedOutstanding} from '@/helpers/sharedOutstanding'
import {readTeamCommentMarker, serializeTeamCommentMarker} from '@/helpers/tasktraceTeam'
import {useTasktraceTeamStore} from '@/stores/tasktraceTeam'
import {undoBlockReason, undoInProgress} from '@/helpers/tasktraceUndo'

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
vi.mock('./ReadonlyRichText.vue', () => ({default: {template: '<span />'}}))

let wrapper: VueWrapper
beforeEach(() => {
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

		const request = vi.mocked(taskCommentsCreate).mock.calls.at(-1)?.[0]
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
