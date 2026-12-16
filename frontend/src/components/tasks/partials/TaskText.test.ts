import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {enableAutoUnmount, flushPromises, shallowMount} from '@vue/test-utils'
import Heading from './Heading.vue'
import Description from './Description.vue'
import TaskModel from '@/models/task'
import {saveTaskText} from '@/helpers/saveTaskText'
import {loadEditorDraft} from '@/helpers/editorDraftStorage'

const api = vi.hoisted(() => ({read: vi.fn(), patch: vi.fn(), undo: vi.fn()}))
vi.mock('@/client/generated', async original => ({...await original<typeof import('@/client/generated')>(), tasksRead: api.read, patchTasksRead: api.patch}))
vi.mock('@/helpers/tasktraceUndo', () => ({undoGroupHeaders: api.undo, useTasktraceUndoGuard: vi.fn(), undoInProgress: {value: false}}))
vi.mock('vue-router', async original => ({...await original<typeof import('vue-router')>(), useRouter: () => ({})}))
vi.mock('vue-i18n', async original => ({
	...await original<typeof import('vue-i18n')>(),
	useI18n: () => ({t: (key: string) => key}),
}))
vi.mock('@/helpers/attachments', () => ({uploadFilesForEditor: vi.fn()}))
vi.mock('@/components/input/AsyncEditor', () => ({default: {
	name: 'TaskEditor', props: ['modelValue', 'isEditEnabled'], emits: ['save', 'discard', 'update:modelValue'], template: '<div>{{modelValue}}</div>',
}}))
vi.mock('@/message', () => ({error: vi.fn()}))
vi.mock('@/composables/useCopyToClipboard', () => ({useCopyToClipboard: vi.fn()}))
const global = {mocks: {$t: (key: string) => key}, stubs: {Icon: true, CustomTransition: {template: '<slot />'}}}
const task = () => new TaskModel({id: 4, title: 'Before', projectId: 1, description: '<p>Base</p>'})
const openDescription = () => shallowMount(Description, {props: {modelValue: task(), canWrite: true, attachmentUpload: vi.fn()}, global})
const openHeading = () => shallowMount(Heading, {props: {task: task(), canWrite: true, hasClose: false}, global})

enableAutoUnmount(afterEach)
beforeEach(() => {
	vi.resetAllMocks()
	localStorage.clear()
	api.undo.mockReturnValue({'X-TaskTrace-Undo-Group': 'one'})
})

describe('task text on an open card', () => {
	it('saves only the edited title, even when the response contains other changes', async () => {
		const wrapper = openHeading()
		const title = wrapper.get('h1')
		title.element.textContent = 'Mine'
		await title.trigger('input')
		api.patch.mockResolvedValueOnce({data: {title: 'Mine', description: 'unrelated'}})
		await title.trigger('blur')
		await flushPromises()
		expect(api.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/title', value: 'Before'}, {op: 'replace', path: '/title', value: 'Mine'},
		])
		expect(wrapper.emitted('update:task')).toEqual([[{title: 'Mine'}]])
	})

	it('leaves the draft intact across a refresh and checks the displayed competing title on explicit resubmission', async () => {
		const wrapper = openHeading()
		const title = wrapper.get('h1')
		title.element.textContent = 'Mine'
		await title.trigger('input')
		await wrapper.setProps({task: new TaskModel({...task(), title: 'Other'})})
		api.patch.mockRejectedValueOnce({status: 412})
		api.read.mockResolvedValueOnce({data: {title: 'Other'}})
		await title.trigger('blur')
		await flushPromises()
		expect(api.patch.mock.calls[0][0].body[0].value).toBe('Before')
		expect(title.text()).toBe('Mine')
		expect(wrapper.get('[role=alert]').text()).toContain('Other')
		expect(wrapper.emitted('update:task')).toBeUndefined()
		api.patch.mockResolvedValueOnce({data: {title: 'Mine'}})
		await wrapper.get('[role=alert] .is-primary').trigger('click')
		await flushPromises()
		expect(api.patch.mock.calls[1][0].body[0].value).toBe('Other')
		expect(wrapper.emitted('update:task')).toEqual([[{title: 'Mine'}]])
	})

	it('keeps the description draft until the user chooses the competing version', async () => {
		const wrapper = openDescription()
		const editor = wrapper.getComponent({name: 'TaskEditor'})
		editor.vm.$emit('update:modelValue', '<p>Mine</p>')
		await wrapper.setProps({modelValue: new TaskModel({...task(), description: '<p>Peer</p>'})})
		api.patch.mockRejectedValueOnce({status: 422})
		api.read.mockResolvedValueOnce({data: {description: '<p>Peer</p>'}})
		editor.vm.$emit('save', '<p>Mine</p>')
		await flushPromises()
		expect(api.patch.mock.calls[0][0].body).toEqual([
			{op: 'test', path: '/description', value: '<p>Base</p>'}, {op: 'replace', path: '/description', value: '<p>Mine</p>'},
		])
		expect(wrapper.findAllComponents({name: 'TaskEditor'}).map(c => c.props('modelValue'))).toEqual(['<p>Mine</p>', '<p>Peer</p>'])
		expect(loadEditorDraft('task-description-4')).toBe('<p>Mine</p>')
		await wrapper.get('[role=alert] button').trigger('click')
		expect(editor.props('modelValue')).toBe('<p>Peer</p>')
		expect(loadEditorDraft('task-description-4')).toBeNull()
		expect(api.patch).toHaveBeenCalledOnce()
	})

	it('does not clear edits made before the previous description request completed', async () => {
		const wrapper = openDescription()
		const editor = wrapper.getComponent({name: 'TaskEditor'})
		editor.vm.$emit('update:modelValue', '<p>One</p>')
		let finish!: () => void
		api.patch.mockReturnValueOnce(new Promise(resolve => {finish = () => resolve({data: {description: '<p>One</p>'}})}))
		editor.vm.$emit('save')
		editor.vm.$emit('update:modelValue', '<p>Two</p>')
		finish()
		await flushPromises()
		expect(wrapper.emitted('update:modelValue')).toEqual([[{description: '<p>One</p>'}]])
		expect(editor.props('modelValue')).toBe('<p>Two</p>')
		expect(loadEditorDraft('task-description-4')).toBe('<p>Two</p>')
		api.patch.mockResolvedValueOnce({data: {description: '<p>Two</p>'}})
		editor.vm.$emit('save')
		await flushPromises()
		expect(api.patch.mock.calls[1][0].body[0].value).toBe('<p>One</p>')
		expect(loadEditorDraft('task-description-4')).toBeNull()
	})

	it('merges independent paragraphs once and checks the merged result after a lost response', async () => {
		const base = '<p>A</p><p>B</p>', mine = '<p>A1</p><p>B</p>', peer = '<p>A</p><p>B1</p>', merged = '<p>A1</p><p>B1</p>'
		api.patch.mockRejectedValueOnce({status: 422}).mockRejectedValueOnce(new TypeError('Failed to fetch'))
		api.read.mockResolvedValueOnce({data: {description: peer}}).mockResolvedValueOnce({data: {description: merged}})
		expect(await saveTaskText(task(), 'description', base, mine)).toEqual({value: merged, conflict: false})
		expect(api.patch.mock.calls[1][0].body).toEqual([
			{op: 'test', path: '/description', value: peer}, {op: 'replace', path: '/description', value: merged},
		])
		expect(api.undo).toHaveBeenCalledOnce()
		expect(api.patch).toHaveBeenCalledTimes(2)
	})

	it('keeps a formatting-only change visible when someone else edits the paragraph', async () => {
		const peer = '<p style="text-align:right">A</p>'
		api.patch.mockRejectedValueOnce({status: 422})
		api.read.mockResolvedValueOnce({data: {description: peer}})
		expect(await saveTaskText(task(), 'description', '<p>A</p>', '<p>B</p>')).toEqual({value: peer, conflict: true})
		expect(api.patch).toHaveBeenCalledOnce()
	})

	it('confirms a title write after a lost response without a duplicate PATCH', async () => {
		api.patch.mockRejectedValueOnce(new TypeError('Failed to fetch'))
		api.read.mockResolvedValueOnce({data: {title: 'Mine'}})
		expect(await saveTaskText(task(), 'title', 'Before', 'Mine')).toEqual({value: 'Mine', conflict: false})
		expect(api.patch).toHaveBeenCalledOnce()
	})
})
