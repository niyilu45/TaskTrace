import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {flushPromises, mount, type VueWrapper} from '@vue/test-utils'
import {reactive, nextTick} from 'vue'
import TeamConflictResolver from './TeamConflictResolver.vue'
import type {TaskTraceTeamConflict} from '@/client/generated'

const mocks = vi.hoisted(() => ({} as {store: ReturnType<typeof makeStore>}))
vi.mock('@/stores/tasktraceTeam', () => ({useTasktraceTeamStore: () => mocks.store}))
vi.mock('@/message', () => ({getErrorText: (error: Error) => error.message}))
let wrapper: VueWrapper | undefined
const first = {id: 'a', share_id: 'share', task_title: '任务甲', field: 'title', base: '原任务名', options: [{author: 'Alice', value: '新任务名'}]}
const second = {id: 'b', share_id: 'share', task_title: '任务乙', field: 'done', base: 'false', options: [{author: 'Bob', value: 'true'}]}
function makeStore() {
	return reactive({
		status: {conflicts: [first, second] as TaskTraceTeamConflict[]},
		refresh: vi.fn().mockResolvedValue({}),
		resolve: vi.fn(),
		sync: vi.fn().mockResolvedValue({}),
		displayNameFor: (name: string) => name,
	})
}

beforeEach(() => {
	mocks.store = makeStore()
	mocks.store.resolve.mockImplementation(async (_share: string, resolutions: {conflict_id: string}[]) => {
		mocks.store.status.conflicts = mocks.store.status.conflicts.filter((item: TaskTraceTeamConflict) => item.id !== resolutions[0].conflict_id)
	})
	wrapper = mount(TeamConflictResolver, {global: {stubs: {Modal: {template: '<div><slot /></div>'}, ReadonlyRichText: true}}})
})
afterEach(() => wrapper?.unmount())

function multiField(): TaskTraceTeamConflict {
	const item = (content: string, image: string) => `<span data-tasktrace-outstanding-state="true" data-progress="60" hidden></span>${content}<aside data-tasktrace-outstanding-note hidden>说明<img src="${image}"></aside>`
	return {
		id: 'item', share_id: 'share', node_id: 'node', task_id: 17, field: 'outstanding:one', task_title: '审核',
		item_fields: ['content', 'note'],
		base: item('第一版', 'tasktrace-team-attachment:base'),
		options: [
			{author: '甲', value: item('新版', 'tasktrace-team-attachment:a'), preview: item('新版', '/api/v1/tasks/1/attachments/1')},
			{author: '乙', value: item('新版', 'tasktrace-team-attachment:b'), preview: item('新版', '/api/v1/tasks/1/attachments/2')},
		],
	}
}

function updatedProgress() {
	const item = multiField()
	const update = (value?: string) => value?.replace('data-progress="60"', 'data-progress="80"')
	return {...item, id: 'updated', base: update(item.base), options: item.options!.map(option => ({
		...option, value: update(option.value), preview: update(option.preview),
	}))}
}

async function choose(field: string, index: number) {
	await wrapper!.get(`[data-field="${field}"] input[value="${index}"]`).setValue(true)
}

describe('independent choices for an outstanding item', () => {
	beforeEach(async () => {
		mocks.store.status.conflicts = [multiField(), second]
		await nextTick()
	})

	it('shows merged values separately and submits only reviewed indices, never preview HTML', async () => {
		expect(wrapper!.text()).toContain('自动保留')
		expect(wrapper!.text()).toContain('60%')
		expect(wrapper!.findAll('[data-field="content"] input')).toHaveLength(2)
		expect(wrapper!.findAll('[data-field="note"] input')).toHaveLength(3)
		expect(wrapper!.get('[data-field="note"]').html()).toContain('/api/v1/tasks/1/attachments/2')
		await choose('content', 1)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		await choose('note', 2)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeUndefined()
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{conflict_id: 'item', value: '', item_choices: {content: 1, note: 2}}])
		expect(wrapper!.get('.conflict-context h3').text()).toContain('任务乙')
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})

	it('keeps a zero baseline index on an ordinary failure and retries the same selections', async () => {
		mocks.store.resolve.mockRejectedValueOnce(new Error('共享目录不可用'))
		await choose('content', 0)
		await choose('note', 1)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(wrapper!.get('[role="alert"]').text()).toContain('共享目录不可用')
		expect(wrapper!.findAll('input:checked')).toHaveLength(2)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenLastCalledWith('share', [{conflict_id: 'item', value: '', item_choices: {content: 0, note: 1}}])
	})

	it('keeps choices as pictures arrive, but clears them when a member revises the underlying item', async () => {
		await choose('content', 1)
		await choose('note', 2)
		const conflict = multiField()
		const options = conflict.options!.map(option => ({...option, preview: option.preview?.replace('attachments/2', 'attachments/3')}))
		mocks.store.status.conflicts[0] = {...conflict, options}
		await nextTick()
		expect(wrapper!.get('[data-field="note"]').html()).toContain('/attachments/3')
		expect(wrapper!.findAll('input:checked')).toHaveLength(2)
		mocks.store.status.conflicts[0] = {...conflict, options: [options[0], {...options[1], value: '另一份内容'}]}
		await nextTick()
		expect(wrapper!.findAll('input:checked')).toHaveLength(0)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})

	it('tracks a partially reviewed item when its merged completion changes and the list reorders', async () => {
		await choose('content', 1)
		mocks.store.status.conflicts = [second, updatedProgress()]
		await nextTick()
		expect(wrapper!.get('.conflict-context h3').text()).toContain('审核')
		expect(wrapper!.text()).toContain('80%')
		expect(wrapper!.get('[data-field="content"] input:checked').attributes('value')).toBe('1')
		await choose('note', 2)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{conflict_id: 'updated', value: '', item_choices: {content: 1, note: 2}}])
	})

	it('submits the refreshed id when a retained field changes during the final check', async () => {
		await choose('content', 0)
		await choose('note', 2)
		mocks.store.refresh.mockImplementationOnce(async () => {
			mocks.store.status.conflicts = [second, updatedProgress()]
		})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{conflict_id: 'updated', value: '', item_choices: {content: 0, note: 2}}])
		expect(wrapper!.get('.conflict-context h3').text()).toContain('任务乙')
	})

	it('drops the changed field even if the original image changes behind the same preview', async () => {
		await choose('content', 1)
		await choose('note', 2)
		mocks.store.refresh.mockImplementationOnce(async () => {
			const item = updatedProgress()
			item.options[1].value = item.options[1].value!.replace('attachment:b', 'attachment:c')
			mocks.store.status.conflicts = [second, item]
		})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(wrapper!.get('.conflict-context h3').text()).toContain('审核')
		expect(wrapper!.get('[data-field="content"] input:checked').attributes('value')).toBe('1')
		expect(wrapper!.find('[data-field="note"] input:checked').exists()).toBe(false)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		expect(wrapper!.text()).toContain('重新')
		expect(mocks.store.resolve).not.toHaveBeenCalled()
	})

	it.each([{share_id: 'another'}, {node_id: 'other'}, {task_id: 18}, {field: 'outstanding:another'}])('never carries choices to another item with the same text and id (%j)', async change => {
		await choose('content', 1)
		await choose('note', 2)
		mocks.store.refresh.mockImplementationOnce(async () => {
			mocks.store.status.conflicts = [{...multiField(), ...change}, second]
		})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).not.toHaveBeenCalled()
		expect(wrapper!.findAll('input:checked')).toHaveLength(0)
	})

	it('keeps only the unchanged field after a 409 and submits the newly reviewed version once', async () => {
		await choose('content', 0)
		await choose('note', 2)
		const next = updatedProgress()
		next.options[1].value = next.options[1].value!.replace('attachment:b', 'attachment:c')
		next.options[1].preview = next.options[1].preview!.replace('attachments/2', 'attachments/3')
		mocks.store.resolve.mockRejectedValueOnce({response: {status: 409}})
		mocks.store.sync.mockImplementationOnce(async () => {
			mocks.store.status.conflicts = [second, next]
			return {}
		})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledOnce()
		expect(wrapper!.get('[data-field="content"] input:checked').attributes('value')).toBe('0')
		expect(wrapper!.get('[data-field="note"]').html()).toContain('/attachments/3')
		expect(wrapper!.find('[data-field="note"] input:checked').exists()).toBe(false)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		await choose('note', 1)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledTimes(2)
		expect(mocks.store.resolve).toHaveBeenLastCalledWith('share', [{conflict_id: 'updated', value: '', item_choices: {content: 0, note: 1}}])
	})

	it('does not guess a field index after an author reorder', async () => {
		await choose('content', 1)
		await choose('note', 2)
		const next = updatedProgress()
		next.options.reverse()
		mocks.store.status.conflicts = [second, next]
		await nextTick()
		expect(wrapper!.findAll('input:checked')).toHaveLength(0)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})

	it('discards all selections after a 409, even if sync returns the same id', async () => {
		mocks.store.resolve.mockRejectedValueOnce({status: 409, code: 4099})
		await choose('content', 1)
		await choose('note', 2)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.sync).toHaveBeenCalledOnce()
		expect(wrapper!.findAll('input:checked')).toHaveLength(0)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})

	it('requires fresh choices if the set of disputed fields changes before save', async () => {
		await choose('content', 1)
		await choose('note', 1)
		mocks.store.refresh.mockImplementationOnce(async () => {
			mocks.store.status.conflicts[0] = {...multiField(), item_fields: ['content', 'done']}
		})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).not.toHaveBeenCalled()
		expect(wrapper!.findAll('input:checked')).toHaveLength(0)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})

	it.each([
		{removedFirst: true, index: 2},
		{removedFirst: false, index: 2},
		{removedFirst: true, index: 0},
		{removedFirst: false, index: 0},
	])('offers each outcome once and submits the original whole value (removed first $removedFirst, index $index)', async ({removedFirst, index}) => {
		const item = multiField()
		const combined = {...item.options![0], author: '甲、乙、丙'}
		const removal = {author: '丁', value: ''}
		const options = removedFirst ? [removal, combined] : [combined, removal]
		mocks.store.status.conflicts = [{
			...item, item_fields: undefined, base: options[0].value, base_preview: removedFirst ? undefined : combined.preview, options,
		}]
		await nextTick()

		const headings = wrapper!.findAll('[data-field="whole"] .version-heading')
		expect(headings).toHaveLength(2)
		expect(headings[removedFirst ? 0 : 1].text()).toMatch(/移除遗留事项.*丁/)
		expect(headings[removedFirst ? 1 : 0].text()).toMatch(/保留遗留事项.*甲、乙、丙/)
		expect(wrapper!.find('input:checked').exists()).toBe(false)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		await choose('whole', index)
		const value = index === 0 ? options[0].value : options[1].value
		expect(wrapper!.find('.conflict-delete-hint').exists()).toBe(value === '')
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{conflict_id: 'item', value}])
	})

	it.each([true, false])('keeps whole-version behavior when deleting or editing a single field (deletion %s)', async deletion => {
		const value = deletion ? '' : '<p>改动</p>'
		mocks.store.status.conflicts = [{...multiField(), item_fields: deletion ? ['content', 'note'] : ['content'], options: [{author: '甲', value}]}]
		await nextTick()
		expect(wrapper!.findAll('fieldset')).toHaveLength(1)
		await wrapper!.findAll('input')[1].setValue(true)
		expect(wrapper!.find('.conflict-delete-hint').exists()).toBe(deletion)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{conflict_id: 'item', value}])
	})
})

describe('resolve one conflict at a time', () => {
	it('explains when another reviewer finishes a partially selected item and leaves the next unselected', async () => {
		mocks.store.status.conflicts = [multiField(), first, second]
		await nextTick()
		await wrapper!.findAll('.conflict-list button')[0].trigger('click')
		await choose('content', 0)
		mocks.store.status.conflicts = [first, second]
		await nextTick()
		expect(wrapper!.get('.conflict-context h3').text()).toContain('任务甲')
		expect(wrapper!.get('[role="status"]').text()).toContain('已处理')
		expect(wrapper!.get('[role="status"]').text()).toContain('未提交原选择')
		expect(wrapper!.find('input:checked').exists()).toBe(false)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		await wrapper!.findAll('.conflict-list button')[1].trigger('click')
		expect(wrapper!.get('[role="status"]').text()).toBe('尚未保存当前选择')
		expect(mocks.store.resolve).not.toHaveBeenCalled()
	})

	it('keeps the external resolution notice when the last item disappears and clears it for new conflicts', async () => {
		mocks.store.status.conflicts = [first]
		await nextTick()
		await choose('whole', 1)
		mocks.store.status.conflicts = []
		await nextTick()
		expect(wrapper!.get('.conflict-empty').text()).toContain('已处理')
		expect(wrapper!.text()).toContain('未提交原选择')
		mocks.store.status.conflicts = [second]
		await nextTick()
		expect(wrapper!.get('[role="status"]').text()).toBe('尚未保存当前选择')
		expect(mocks.store.resolve).not.toHaveBeenCalled()
	})

	it('announces a changed whole version after a reorder and clears the warning on skip and save', async () => {
		const title = {...first, node_id: 'alpha', task_id: 5}
		const revised = {...title, id: 'new-id', options: [{author: 'Alice', value: '再次更新'}]}
		mocks.store.status.conflicts = [title, second]
		await nextTick()
		await choose('whole', 0)
		mocks.store.status.conflicts = [second, revised]
		await nextTick()
		expect(wrapper!.get('[role="status"]').text()).toContain('重新核对')
		expect(wrapper!.get('[role="status"]').text()).not.toContain('已处理')
		mocks.store.status.conflicts = [{...revised, id: 'latest', options: [{author: 'Alice', value: '最终版本'}]}, second]
		await nextTick()
		expect(wrapper!.get('[role="status"]').text()).toContain('重新核对')
		expect(wrapper!.find('input:checked').exists()).toBe(false)
		await wrapper!.get('.conflict-footer .button:not(.is-primary)').trigger('click')
		expect(wrapper!.get('[role="status"]').text()).toBe('已跳过，未修改这一项')
		await choose('whole', 1)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(wrapper!.get('[role="status"]').text()).toContain('已保存 1 项')
		expect(wrapper!.text()).not.toContain('未提交原选择')
		await choose('whole', 1)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(wrapper!.get('.conflict-empty').text()).toContain('本次已处理 2 项')
		expect(wrapper!.text()).not.toContain('未提交原选择')
		expect(wrapper!.text()).not.toContain('已保存 2 项')
	})
	it('requires a choice and saves only one item, leaving the next for review', async () => {
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		await wrapper!.findAll('input[type="radio"]')[1].setValue(true)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{conflict_id: 'a', value: '新任务名'}])
		expect(wrapper!.get('.conflict-context h3').text()).toContain('任务乙')
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		expect(mocks.store.status.conflicts).toHaveLength(1)
	})
	it('skip does not write anything', async () => {
		await wrapper!.get('.conflict-footer .button:not(.is-primary)').trigger('click')
		expect(mocks.store.resolve).not.toHaveBeenCalled()
		expect(wrapper!.get('.conflict-context h3').text()).toContain('任务乙')
	})
	it.each(['refresh', '409'])('follows an updated title through a list reorder on %s without reusing the old option', async source => {
		const title = {...first, node_id: 'alpha', task_id: 5}
		const revised = {...title, id: 'new-id', options: [{author: 'Alice', value: '成员再次更新的任务名'}]}
		mocks.store.status.conflicts = [title, second]
		await nextTick()
		await choose('whole', 1)
		if (source === '409') {
			mocks.store.resolve.mockRejectedValueOnce({status: 409, code: 4099})
			mocks.store.sync.mockImplementationOnce(async () => {
				mocks.store.status.conflicts = [second, revised]
				return {}
			})
			await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
			expect(mocks.store.resolve).toHaveBeenCalledOnce()
		} else {
			mocks.store.status.conflicts = [second, revised]
			await nextTick()
			expect(mocks.store.resolve).not.toHaveBeenCalled()
		}
		expect(wrapper!.get('.conflict-context h3').text()).toContain('任务甲')
		expect(wrapper!.get('.conflict-review').text()).toContain('成员再次更新的任务名')
		expect(wrapper!.findAll('input:checked')).toHaveLength(0)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})

	it('syncs after a remote change and never submits the old selection twice', async () => {
		mocks.store.resolve.mockRejectedValueOnce({status: 409, code: 4099})
		mocks.store.sync.mockImplementationOnce(async () => {
			mocks.store.status.conflicts = [second]
			return {}
		})
		await wrapper!.findAll('input[type="radio"]')[1].setValue(true)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledTimes(1)
		expect(mocks.store.sync).toHaveBeenCalledTimes(1)
		expect(wrapper!.text()).toContain('未提交原选择')
		expect(wrapper!.get('.conflict-context h3').text()).toContain('任务乙')
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})
	it('explains sync failure without retaining a stale choice', async () => {
		mocks.store.resolve.mockRejectedValueOnce({status: 409, code: 4099})
		mocks.store.sync.mockResolvedValueOnce({bindings: [{share_id: 'share', last_error: '共享目录不可用'}]})
		await wrapper!.findAll('input[type="radio"]')[1].setValue(true)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(wrapper!.get('[role="alert"]').text()).toContain('共享目录不可用')
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})
	it('retains the chosen version after a save fails', async () => {
		mocks.store.resolve.mockRejectedValueOnce(new Error('共享目录无法连接，请重试'))
		await wrapper!.findAll('input[type="radio"]')[1].setValue(true)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(wrapper!.get('[role="alert"]').text()).toContain('共享目录')
		expect((wrapper!.findAll('input')[1].element as HTMLInputElement).checked).toBe(true)
		expect(mocks.store.status.conflicts).toHaveLength(2)
	})
	it('requires another choice when a refresh replaces the baseline under the same conflict id', async () => {
		await wrapper!.findAll('input[type="radio"]')[0].setValue(true)
		mocks.store.status.conflicts = [{...first, base: '最新基准'}, second]
		await nextTick()
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		expect(wrapper!.text()).toContain('重新')
	})
	it('does not submit a superseded baseline even if the id survives the pre-save refresh', async () => {
		mocks.store.refresh.mockImplementation(async () => {mocks.store.status.conflicts = [{...first, base: '最新基准'}, second]})
		await wrapper!.findAll('input[type="radio"]')[0].setValue(true)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).not.toHaveBeenCalled()
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})
	it('retains a reviewed value when only the local attachment preview changes', async () => {
		const conflict = {id: 'a', share_id: 'share', field: 'description', base: '<p>前<img src="tasktrace-team-attachment:pic">后</p>'}
		mocks.store.status.conflicts = [conflict]
		await nextTick()
		await wrapper!.get('input[type="radio"]').setValue(true)
		mocks.store.refresh.mockImplementation(async () => {
			mocks.store.status.conflicts = [{...conflict, base_preview: '<p>前<img src="/api/v1/tasks/1/attachments/3">后</p>'}]
		})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{conflict_id: 'a', value: conflict.base}])
	})
	it('does not submit a stale conflict after background resolution', async () => {
		mocks.store.refresh.mockImplementation(async () => {mocks.store.status.conflicts = [second]})
		await wrapper!.findAll('input[type="radio"]')[1].setValue(true)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises(); await nextTick()
		expect(mocks.store.resolve).not.toHaveBeenCalled()
		expect(wrapper!.text()).toContain('原冲突已处理或移除')
	})
})

describe('review disputed lines', () => {
	const common = {id: 'lines', share_id: 'share', node_id: 'node', task_id: 21, task_title: '方案', line_fields: [1, 3]}
	const body = (first: string, last: string) => `<p>${first}<br/>已经合并的内容</p><p>${last}</p>`
	const description = (last = '乙的结论'): TaskTraceTeamConflict => ({
		...common, field: 'description', base: body('开头', '结尾'),
		options: [{author: '甲', value: body('甲的计划', '结尾')}, {author: '乙', value: body('开头', last)}],
	})

	function editDescription(item: TaskTraceTeamConflict, lineFields: number[], edit: (html: string) => string): TaskTraceTeamConflict {
		return {
			...item, id: 'shifted', line_fields: lineFields, base: edit(item.base!),
			options: item.options!.map(option => ({...option, value: edit(option.value!)})),
		}
	}

	function shiftedDescription(last?: string, prefix = '新增说明') {
		return editDescription(description(last), [3, 6], html =>
			`<p>${prefix}<br/>新增背景</p>${html.replace('</p><p>', '</p><p>新增步骤</p><p>')}`)
	}

	it('allows new soft breaks at both paragraph edges without changing the reviewed lines', async () => {
		mocks.store.status.conflicts = [description()]
		await nextTick()
		await choose('description:1', 1)
		await choose('description:3', 2)
		mocks.store.status.conflicts = [editDescription(description(), [2, 4], html =>
			html.replace('<p>', '<p>序言<br/>').replace(/<\/p>$/, '<br/>后记</p>'))]
		await nextTick()
		expect(wrapper!.get('[data-field="description:2"] input:checked').attributes('value')).toBe('1')
		expect(wrapper!.get('[data-field="description:4"] input:checked').attributes('value')).toBe('2')
	})

	it('follows a partial decision through a reorder even when the old line number is reused', async () => {
		mocks.store.status.conflicts = [description(), second]
		await nextTick()
		await choose('description:3', 0)
		mocks.store.status.conflicts = [second, shiftedDescription()]
		await nextTick()
		expect(wrapper!.find('[data-field="description:3"] input:checked').exists()).toBe(false)
		expect(wrapper!.get('[data-field="description:6"] input:checked').attributes('value')).toBe('0')
		expect(wrapper!.text()).toContain('行号已更新')
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		expect(mocks.store.resolve).not.toHaveBeenCalled()
	})

	it.each([false, true])('submits only the updated line numbers and never repeats a rejected decision (409 %s)', async rejected => {
		mocks.store.status.conflicts = [description()]
		await nextTick()
		await choose('description:1', 1)
		await choose('description:3', 2)
		mocks.store.refresh.mockImplementationOnce(async () => {
			mocks.store.status.conflicts = [second, shiftedDescription()]
		})
		if (rejected) mocks.store.resolve.mockRejectedValueOnce({status: 409})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledOnce()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{
			conflict_id: 'shifted', value: '', item_choices: {'description:3': 1, 'description:6': 2},
		}])
		expect(mocks.store.sync).toHaveBeenCalledTimes(rejected ? 1 : 0)
		expect(wrapper!.findAll('input:checked')).toHaveLength(0)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})

	it.each([
		['changed unselected alternative', shiftedDescription('修改后的结论')],
		['repeated text', shiftedDescription(undefined, '开头')],
		['merged paragraphs at identical line numbers', editDescription(description(), [1, 3], html => html.replace('</p><p>', '<br/>'))],
		['changed paragraph attributes', editDescription(shiftedDescription(), [3, 6], html => html.replace(/<p>/g, '<p style="text-align:right">'))],
		['reordered authors', {...shiftedDescription(), options: shiftedDescription().options!.reverse()}],
	] as const)('does not submit an uncertain shift with %s', async (_reason, updated) => {
		mocks.store.status.conflicts = [description()]
		await nextTick()
		await choose('description:1', 1)
		await choose('description:3', 0)
		mocks.store.refresh.mockImplementationOnce(async () => {
			mocks.store.status.conflicts = [updated]
		})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).not.toHaveBeenCalled()
		expect(wrapper!.findAll('input:checked')).toHaveLength(0)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
	})

	it('combines lines from different members and reviews only the revised line again', async () => {
		mocks.store.status.conflicts = [description()]
		await nextTick()
		expect(wrapper!.text()).toContain('逐行选择')
		expect(wrapper!.text()).toContain('描述第 3 行')
		expect(wrapper!.text()).toContain('已经合并的内容')
		await choose('description:1', 1)
		expect(wrapper!.get('.is-primary').attributes('disabled')).toBeDefined()
		await choose('description:3', 2)
		mocks.store.refresh.mockImplementationOnce(async () => {
			mocks.store.status.conflicts = [{...description('修改结论'), id: 'new'}]
		})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).not.toHaveBeenCalled()
		expect(wrapper!.get('[data-field="description:1"] input:checked').attributes('value')).toBe('1')
		expect(wrapper!.find('[data-field="description:3"] input:checked').exists()).toBe(false)
		await choose('description:3', 2)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{
			conflict_id: 'new', value: '', item_choices: {'description:1': 1, 'description:3': 2},
		}])
	})

	it('keeps the title and first note line when only the last note line moves', async () => {
		const row = (title: string, first: string, last: string) =>
			`<span data-tasktrace-outstanding-state="true" hidden></span>${title}<aside data-tasktrace-outstanding-note hidden>${body(first, last)}</aside>`
		const item = {
			...common, field: 'outstanding:one', item_fields: ['content', 'note'],
			base: row('标题', '开头', '结尾'), options: [
				{author: '甲', value: row('新标题', '甲的计划', '结尾')},
				{author: '乙', value: row('标题', '开头', '乙的结论')},
			],
		}
		mocks.store.status.conflicts = [item]
		await nextTick()
		await choose('content', 1)
		await choose('note:1', 0)
		await choose('note:3', 2)
		const insert = (html: string) => html.replace('已经合并的内容', '新增一行<br/>已经合并的内容')
		mocks.store.refresh.mockImplementationOnce(async () => {
			mocks.store.status.conflicts = [{
				...item, id: 'note-shift', line_fields: [1, 4], base: insert(item.base),
				options: item.options.map(option => ({...option, value: insert(option.value)})),
			}]
		})
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledOnce()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{
			conflict_id: 'note-shift', value: '', item_choices: {content: 1, 'note:1': 0, 'note:4': 2},
		}])
	})

	it.each([true, false])('saves the original note line indices, with concurrent title conflict %s', async withTitle => {
		const row = (title: string, first: string, last: string) =>
			`<span data-tasktrace-outstanding-state="true" hidden></span>${withTitle ? title : '标题'}<aside data-tasktrace-outstanding-note hidden>${body(first, last)}</aside>`
		mocks.store.status.conflicts = [{
			...common, field: 'outstanding:one', item_fields: withTitle ? ['content', 'note'] : undefined,
			base: row('标题', '开头', '结尾'), options: [
				{author: '甲', value: row('新标题', '甲的计划', '结尾')},
				{author: '乙', value: row('标题', '开头', '乙的结论')},
			],
		}]
		await nextTick()
		expect(wrapper!.text()).toContain('备注第 1 行')
		if (withTitle) await choose('content', 1)
		await choose('note:1', 0)
		await choose('note:3', 2)
		await wrapper!.get('.is-primary').trigger('click'); await flushPromises()
		expect(mocks.store.resolve).toHaveBeenCalledWith('share', [{
			conflict_id: 'lines', value: '', item_choices: {...(withTitle ? {content: 1} : {}), 'note:1': 0, 'note:3': 2},
		}])
	})
})
