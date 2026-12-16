import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {enableAutoUnmount, flushPromises, shallowMount} from '@vue/test-utils'
import DeferTask from './DeferTask.vue'
import type {ITask} from '@/modelTypes/ITask'

const mocks = vi.hoisted(() => ({save: vi.fn(), error: vi.fn()}))
vi.mock('@/helpers/saveTaskFields', () => ({saveTaskFields: mocks.save}))
vi.mock('@/message', () => ({error: mocks.error}))
vi.mock('@/components/input/DatepickerInline.vue', () => ({default: {name: 'DatepickerInline'}}))

const date = (day: number) => new Date(2027, 1, day, 12)
const record = {id: 1, title: 'before', dueDate: date(1)} as ITask
function open() {
	return shallowMount(DeferTask, {
		props: {modelValue: record},
		global: {mocks: {$t: (key: string) => key}, stubs: {XButton: {template: '<button><slot /></button>'}}},
	})
}

enableAutoUnmount(afterEach)
beforeEach(() => vi.resetAllMocks())

describe('date deferral in task lists', () => {
	it('preserves live fields and applies quick successive clicks in order', async () => {
		let finish!: () => void
		mocks.save.mockReturnValueOnce(new Promise(resolve => {finish = () => resolve({data: {due_date: date(2)}})}))
		mocks.save.mockResolvedValueOnce({data: {due_date: date(5)}})
		const view = open()
		await view.findAll('button')[0].trigger('click')
		await view.findAll('button')[1].trigger('click')
		await view.setProps({modelValue: {...record, title: 'new title'}})
		finish()
		await flushPromises()
		expect(mocks.save.mock.calls).toEqual([
			[1, {due_date: date(1).toISOString()}, {due_date: date(2).toISOString()}],
			[1, {due_date: date(2).toISOString()}, {due_date: date(5).toISOString()}],
		])
		expect(view.emitted('update:modelValue')?.[1]?.[0]).toMatchObject({title: 'new title', dueDate: date(5)})
	})

	it('reports an external change and displays the saved date', async () => {
		mocks.save.mockResolvedValueOnce({data: {due_date: date(10)}, conflict: true})
		const view = open()
		await view.findAll('button')[0].trigger('click')
		await flushPromises()
		expect(mocks.error).toHaveBeenCalledOnce()
		expect(view.emitted('update:modelValue')?.[0][0]).toMatchObject({dueDate: date(10)})
	})

	it('cannot transfer an old response into another task', async () => {
		let finish!: () => void
		mocks.save.mockReturnValueOnce(new Promise(resolve => {finish = () => resolve({data: {due_date: date(2)}})}))
		const view = open()
		await view.findAll('button')[0].trigger('click')
		await view.setProps({modelValue: {...record, id: 2}})
		finish()
		await flushPromises()
		expect(view.emitted('update:modelValue')).toBeUndefined()
	})
})
