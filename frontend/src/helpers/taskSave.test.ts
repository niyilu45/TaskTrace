import {afterEach, describe, expect, it, vi} from 'vitest'
import {TaskSaveTimeoutError, taskSaveFailureMessage, withTaskSaveDeadline} from './taskSave'

afterEach(() => vi.useRealTimers())
describe('bounded task saves', () => {
	it('aborts a stalled request and releases its timer', async () => {
		vi.useFakeTimers()
		let signal!: AbortSignal
		const pending = withTaskSaveDeadline(value => { signal = value; return new Promise(() => {}) }, 100)
		const checked = expect(pending).rejects.toBeInstanceOf(TaskSaveTimeoutError)
		await vi.advanceTimersByTimeAsync(100)
		await checked
		expect(signal.aborted).toBe(true)
		expect(vi.getTimerCount()).toBe(0)
	})
	it('does not leave a timer after successful or rejected writes', async () => {
		vi.useFakeTimers()
		await expect(withTaskSaveDeadline(async () => 42)).resolves.toBe(42)
		await expect(withTaskSaveDeadline(async () => { throw new Error('denied') })).rejects.toThrow('denied')
		expect(vi.getTimerCount()).toBe(0)
	})
	it('distinguishes permissions, conflicts, server failures and unavailable networks', () => {
		expect(taskSaveFailureMessage({status: 403})).toContain('读写权限不足')
		expect(taskSaveFailureMessage({response: {status: 409}})).toContain('其他地方修改')
		expect(taskSaveFailureMessage({status: 503, detail: '协作数据文件正被其他程序占用'})).toContain('被其他程序占用')
		expect(taskSaveFailureMessage({status: 500, detail: 'unexpected error occurred'})).toContain('500')
		expect(taskSaveFailureMessage(new TypeError('Failed to fetch'))).toContain('连接暂时中断')
	})
})
