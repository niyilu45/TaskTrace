import {createHash} from 'node:crypto'
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {mount, flushPromises, type VueWrapper} from '@vue/test-utils'
import Comments from './Comments.vue'
import {undoBlockReason, undoInProgress} from '@/helpers/tasktraceUndo'
import {serializeTeamCommentMarker} from '@/helpers/tasktraceTeam'

const update = vi.hoisted(() => vi.fn(async ({body}: {body: {comment: string}}) => ({data: body})))
const remove = vi.hoisted(() => vi.fn(async () => undefined))
const read = vi.hoisted(() => vi.fn())
vi.mock('@/client/generated', () => ({taskCommentsUpdate: update, taskCommentsDelete: remove, taskCommentsRead: read}))
const getAll = vi.hoisted(() => vi.fn(async () => [{id: 2, comment: 'old', author: {id: 1}, created: new Date(), updated: new Date()}]))
vi.mock('@/helpers/tasktraceLocal', () => ({isLocalBuild: true}))
vi.mock('vue-i18n', () => ({useI18n: () => ({t: (key: string) => key})}))
vi.mock('vue-router', () => ({useRoute: () => ({hash: ''})}))
vi.mock('@/components/input/AsyncEditor', () => ({default: {props: ['modelValue', 'isEditEnabled', 'bottomActions'], emits: ['update:modelValue'], template: '<div><textarea :value="modelValue" :data-edit-enabled="String(isEditEnabled)" @input="$emit(\'update:modelValue\', $event.target.value)" /><button v-for="action in bottomActions" :key="action.title" @click="action.action">{{ action.title }}</button></div>'}}))
vi.mock('./DailyProgress.vue', () => ({default: {template: '<span />', methods: {refreshHistory: vi.fn()}}}))
vi.mock('@/components/misc/CustomTransition.vue', () => ({default: {template: '<span><slot /></span>'}}))
vi.mock('@/components/input/Reactions.vue', () => ({default: {template: '<span />'}}))
vi.mock('@/components/misc/UserAvatar.vue', () => ({default: {template: '<span />'}}))
vi.mock('@/components/misc/PaginationEmit.vue', () => ({default: {template: '<span />'}}))
vi.mock('@/services/taskComment', () => ({default: class {loading = false; totalPages = 1; resultCount = 1; getAll = getAll}}))
vi.mock('@/models/taskComment', () => ({default: class {constructor(data: object = {}) {Object.assign(this, data)}}}))
vi.mock('@/stores/config', () => ({useConfigStore: () => ({taskCommentsEnabled: true, maxItemsPerPage: 100, frontendUrl: 'http://localhost/'})}))
vi.mock('@/stores/auth', () => ({useAuthStore: () => ({info: {id: 1, username: 'user1'}, settings: {frontendSettings: {commentSortOrder: 'asc'}}})}))
vi.mock('@/stores/tasktraceTeam', () => ({useTasktraceTeamStore: () => ({
	loaded: true,
	status: {username: 'user1', profiles: []},
	bindingForTask: vi.fn(() => ({owner: 'CHINA\\user1'})),
	refresh: vi.fn(async () => undefined),
	avatarFor: vi.fn(() => ''),
	displayNameFor: vi.fn((username: string) => username),
	identityTitleFor: vi.fn((username: string) => username),
})}))
vi.mock('@/helpers/attachments', () => ({uploadFile: vi.fn(), uploadFilesForEditor: vi.fn()}))
vi.mock('@/message', () => ({success: vi.fn()}))
vi.mock('@/helpers/time/formatDate', () => ({formatDateLong: () => '', formatDisplayDate: () => ''}))
vi.mock('@/models/user', () => ({getDisplayName: () => 'tester'}))
vi.mock('@/composables/useCopyToClipboard', () => ({useCopyToClipboard: () => vi.fn()}))
let wrapper: VueWrapper
const digest = (text: string) => createHash('sha256').update(text).digest('hex')
beforeEach(() => {
	vi.clearAllMocks()
	vi.useFakeTimers()
	undoInProgress.value = false
	vi.spyOn(crypto.subtle, 'digest').mockImplementation(async (_, data) => {
		const bytes = new Uint8Array(data as ArrayBuffer)
		return Uint8Array.from(createHash('sha256').update(bytes).digest()).buffer
	})
})
afterEach(() => { wrapper?.unmount(); vi.restoreAllMocks(); vi.useRealTimers(); undoInProgress.value = false })
async function open(author = {id: 1, username: 'user1'}, comment = 'old') {
	wrapper = mount(Comments, {props: {taskId: 1, projectId: 1, initialComments: [{id: 2, comment, author, created: new Date(), updated: new Date()}] as never}, global: {mocks: {$t: (key: string) => key}, directives: {tooltip: () => {}}, stubs: {Icon: true, Modal: {props: ['enabled'], template: '<button v-if="enabled" class="confirm" @click="$emit(`submit`)">confirm</button>'}, XButton: true}}})
	await flushPromises()
}
describe('comment Undo protection', () => {
	it('lets the collaboration task owner edit another member comment', async () => {
		await open({id: 2, username: 'user2'})
		expect(wrapper.findAll('textarea')[0].attributes('data-edit-enabled')).toBe('true')
		expect(wrapper.text()).toContain('misc.delete')
	})
	it('keeps archived progress readable and deletable without reopening it for editing', async () => {
		const archived = {...record(2, '<h3>每日进展 · 2026-12-16</h3><p>history only</p>'), progressArchived: true}
		const current = record(3, '<h3>每日进展 · 2026-12-16</h3><p>current branch</p>')
		getAll.mockResolvedValueOnce([archived, current])
		await open()
		expect(wrapper.text()).toContain('history only')
		expect(wrapper.text()).toContain('current branch')
		expect(wrapper.findAll('button').filter(button => button.text() === '编辑当天进展')).toHaveLength(1)
		expect(wrapper.findAll('button').filter(button => button.text() === 'misc.delete')).toHaveLength(2)
	})

	it('keeps the internal outstanding-list record out of the comment feed', async () => {
		const internal = '<h3 data-tasktrace-comment-type="outstanding">TaskTrace 遗留事项清单</h3><ul></ul>'
		getAll.mockResolvedValueOnce([record(2, internal)])
		await open({id: 1, username: 'user1'}, internal)
		expect(wrapper.text()).not.toContain('TaskTrace 遗留事项清单')
		expect(wrapper.findAll('textarea')).toHaveLength(1)
	})
	it('guards new and delayed existing comment drafts, and flushes them on normal navigation', async () => {
		await open()
		await wrapper.findAll('textarea')[1].setValue('new draft')
		expect(undoBlockReason.value).toContain('评论草稿')
		await wrapper.findAll('textarea')[1].setValue('')
		expect(undoBlockReason.value).toBe('')
		await wrapper.findAll('textarea')[0].setValue('edited')
		expect(undoBlockReason.value).toContain('评论草稿')
		wrapper.unmount()
		await flushPromises()
		expect(update).toHaveBeenCalledOnce()
		expect(update).toHaveBeenCalledWith(expect.objectContaining({
			path: {task: 1, commentid: 2},
			body: {comment: 'edited'},
			headers: {'X-TaskTrace-Comment-SHA256': digest('old')},
		}))
	})
	it('cancels the delayed write when an Undo remount disposes the editor', async () => {
		await open()
		await wrapper.findAll('textarea')[0].setValue('stale')
		undoInProgress.value = true
		wrapper.unmount()
		undoInProgress.value = false
		await vi.advanceTimersByTimeAsync(6000)
		expect(update).not.toHaveBeenCalled()
		expect(undoBlockReason.value).toBe('')
	})
})

function record(id: number, comment: string) {
	return {id, comment, author: {id: 1}, created: new Date(), updated: new Date()}
}

async function askDelete() {
	const button = wrapper.findAll('button').find(button => button.text() === 'misc.delete')
	await button!.trigger('click')
}

describe('comment synchronization', () => {
	it('keeps the shared id and author even when the editor strips HTML comments', async () => {
		const marker = serializeTeamCommentMarker({author: 'user2', id: 'shared-id'})
		getAll.mockResolvedValueOnce([record(2, '<p>old</p>' + marker)])
		await open()
		await wrapper.findAll('textarea')[0].setValue('<p>changed</p>')
		await vi.advanceTimersByTimeAsync(5001)
		expect(update).toHaveBeenCalledWith(expect.objectContaining({
			path: {task: 1, commentid: 2},
			body: {comment: '<p>changed</p>' + marker},
			headers: {'X-TaskTrace-Comment-SHA256': digest('<p>old</p>' + marker)},
		}))
		expect(undoBlockReason.value).toBe('')
	})

	it('does not silently replace a conflicting draft and allows an explicit reload', async () => {
		update.mockRejectedValueOnce({status: 409})
		await open()
		await wrapper.findAll('textarea')[0].setValue('local')
		await vi.advanceTimersByTimeAsync(5001)
		expect(wrapper.get('[role="alert"]').text()).toContain('其他地方修改')
		expect(wrapper.findAll('textarea')[0].element.value).toBe('local')
		expect(undoBlockReason.value).toContain('评论草稿')
		read.mockResolvedValueOnce({data: {comment: 'remote'}})
		await wrapper.get('[role="alert"] button').trigger('click')
		await flushPromises()
		expect(wrapper.findAll('textarea')[0].element.value).toBe('remote')
		expect(undoBlockReason.value).toBe('')
	})

	it('keeps edits when a collaborator deletes the comment until the editor discards them', async () => {
		update.mockRejectedValueOnce({status: 404})
		getAll.mockResolvedValueOnce([record(2, 'old'), record(3, 'unrelated')])
		await open()
		await wrapper.findAll('textarea')[0].setValue('draft')
		await vi.advanceTimersByTimeAsync(5001)
		expect(wrapper.get('[role="alert"]').text()).toContain('评论已删除')
		expect(wrapper.findAll('textarea')[0].element.value).toBe('draft')
		expect(undoBlockReason.value).toContain('评论草稿')
		read.mockRejectedValueOnce({status: 404})
		await wrapper.get('[role="alert"] button').trigger('click')
		await flushPromises()
		expect(wrapper.findAll('textarea')[0].element.value).toBe('unrelated')
		expect(undoBlockReason.value).toBe('')
	})

	it('uses separate timers and protects later typing from late responses', async () => {
		getAll.mockResolvedValueOnce([record(2, 'old'), record(3, 'another')])
		let finish!: (value: {data: {comment: string}}) => void
		update.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
		await open()
		await wrapper.findAll('textarea')[0].setValue('first')
		await wrapper.findAll('textarea')[1].setValue('second comment')
		await vi.advanceTimersByTimeAsync(5001)
		expect(update).toHaveBeenCalledTimes(2)
		await wrapper.findAll('textarea')[0].setValue('second revision')
		await vi.advanceTimersByTimeAsync(5001)
		expect(update).toHaveBeenCalledTimes(2)
		finish({data: {comment: 'first'}})
		await flushPromises()
		expect(update).toHaveBeenLastCalledWith(expect.objectContaining({
			path: {task: 1, commentid: 2},
			body: {comment: 'second revision'},
			headers: {'X-TaskTrace-Comment-SHA256': digest('first')},
		}))
		expect(wrapper.findAll('textarea')[0].element.value).toBe('second revision')
	})

	it('guards deletion against the version shown before confirmation', async () => {
		await open()
		await askDelete()
		getAll.mockResolvedValueOnce([record(2, 'remote')])
		await wrapper.setProps({initialComments: []})
		await flushPromises()
		remove.mockRejectedValueOnce({status: 409})
		await wrapper.get('.confirm').trigger('click')
		await flushPromises()
		expect(remove).toHaveBeenCalledWith(expect.objectContaining({
			path: {task: 1, commentid: 2},
			headers: {'X-TaskTrace-Comment-SHA256': digest('old')},
		}))
		expect(wrapper.text()).toContain('本次没有删除')
		expect(wrapper.findAll('textarea')[0].element.value).toBe('remote')
	})

	it('keeps the last row when the deleted comment has disappeared while confirming', async () => {
		await open()
		await askDelete()
		getAll.mockResolvedValueOnce([record(3, 'keep')])
		await wrapper.setProps({initialComments: []})
		await flushPromises()
		await wrapper.get('.confirm').trigger('click')
		await flushPromises()
		expect(wrapper.findAll('textarea')[0].element.value).toBe('keep')
	})

	it('flushes a delayed edit to its own task when switching tasks', async () => {
		await open()
		await wrapper.findAll('textarea')[0].setValue('edited on old task')
		getAll.mockResolvedValueOnce([record(3, 'other task')])
		await wrapper.setProps({taskId: 8})
		await flushPromises()
		expect(update).toHaveBeenCalledWith(expect.objectContaining({
			path: {task: 1, commentid: 2},
			body: {comment: 'edited on old task'},
			headers: {'X-TaskTrace-Comment-SHA256': digest('old')},
		}))
		expect(wrapper.findAll('textarea')[0].element.value).toBe('other task')
		expect(undoBlockReason.value).toBe('')
	})

	it('never applies an old deletion response to the next task', async () => {
		let finish!: () => void
		remove.mockImplementationOnce(() => new Promise<undefined>(resolve => { finish = () => resolve(undefined) }))
		await open()
		await askDelete()
		await wrapper.get('.confirm').trigger('click')
		await flushPromises()
		getAll.mockResolvedValueOnce([record(3, 'other task')])
		await wrapper.setProps({taskId: 8})
		await flushPromises()
		finish()
		await flushPromises()
		expect(wrapper.findAll('textarea')[0].element.value).toBe('other task')
	})
})
