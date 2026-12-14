import {beforeEach, describe, expect, it, vi} from 'vitest'

const http = vi.hoisted(() => ({get: vi.fn(), put: vi.fn(), delete: vi.fn()}))
vi.mock('@/helpers/fetcher', () => ({
	apiV2Url: (value: string) => value,
	AuthenticatedHTTPFactory: () => http,
}))

import {deleteTaskTraceDraft, readTaskTraceDraft, rememberTaskTraceDraft, writeTaskTraceDraft} from './tasktraceDraftCache'

beforeEach(() => {
	localStorage.clear()
	http.get.mockReset()
	http.put.mockReset()
	http.delete.mockReset()
})

describe('TaskTrace emergency drafts', () => {
	it('does not revive a stale draft read that overlapped an explicit save', async () => {
		let finish!: (input: unknown) => void
		http.get.mockImplementationOnce(() => new Promise(resolve => { finish = resolve })).mockResolvedValue({data: {exists: false}})
		rememberTaskTraceDraft('progress', 42, 'today', {progress: 'old'})
		const reading = readTaskTraceDraft('progress', 42, 'today')
		await vi.waitFor(() => expect(http.get).toHaveBeenCalledOnce())
		await deleteTaskTraceDraft('progress', 42, 'today')
		finish({data: {exists: true, content: JSON.stringify({progress: 'old'})}})
		await expect(reading).resolves.toBeNull()
	})

	it('prefers the newer editor input written while a cache read was waiting', async () => {
		let finish!: (input: unknown) => void
		http.get.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
		const reading = readTaskTraceDraft('progress', 42, 'today')
		await vi.waitFor(() => expect(http.get).toHaveBeenCalledOnce())
		rememberTaskTraceDraft('progress', 42, 'today', {progress: 'new'})
		finish({data: {exists: false}})
		await expect(reading).resolves.toEqual({progress: 'new'})
	})

	it('restores the latest browser draft when the server was stopped', async () => {
		rememberTaskTraceDraft('progress', 42, '2026-09-24', {progress: 'last input'})
		http.get.mockRejectedValue(new Error('server stopped'))
		await expect(readTaskTraceDraft<{progress: string}>('progress', 42, '2026-09-24')).resolves.toEqual({progress: 'last input'})
	})

	it('remembers a draft before starting the asynchronous cache request', async () => {
		http.put.mockRejectedValue(new Error('process killed'))
		await expect(writeTaskTraceDraft('progress', 42, 'today', {progress: 'recover me'})).rejects.toThrow('process killed')
		http.get.mockRejectedValue(new Error('still offline'))
		await expect(readTaskTraceDraft<{progress: string}>('progress', 42, 'today')).resolves.toEqual({progress: 'recover me'})
	})

	it('clears the emergency copy after an explicit save', async () => {
		rememberTaskTraceDraft('outstanding', 42, 'item', {text: 'saved'})
		http.delete.mockResolvedValue({})
		await deleteTaskTraceDraft('outstanding', 42, 'item')
		http.get.mockResolvedValue({data: {exists: false}})
		await expect(readTaskTraceDraft('outstanding', 42, 'item')).resolves.toBeNull()
	})
})

it('finishes an old cache write before removing the saved draft', async () => {
	let release!: () => void
	let remote: string | undefined
	http.put.mockImplementation(async (_path, body) => { await new Promise<void>(resolve => {release = resolve}); remote = body.content })
	http.delete.mockImplementation(async () => {remote = undefined})
	http.get.mockImplementation(async () => ({data: {exists: !!remote, content: remote}}))
	const writing = writeTaskTraceDraft('progress', 42, 'today', {progress: 'already submitted'})
	await Promise.resolve(); await Promise.resolve()
	const clearing = deleteTaskTraceDraft('progress', 42, 'today')
	expect(http.delete).not.toHaveBeenCalled()
	release()
	await Promise.all([writing, clearing])
	await expect(readTaskTraceDraft('progress', 42, 'today')).resolves.toBeNull()
})
it('lets a newer edit survive an earlier save cleanup', async () => {
	http.put.mockResolvedValue({})
	http.delete.mockResolvedValue({})
	const clearing = deleteTaskTraceDraft('outstanding', 42, 'same')
	const newer = writeTaskTraceDraft('outstanding', 42, 'same', {text: 'newer unsaved edit'})
	await Promise.all([clearing, newer])
	http.get.mockRejectedValue(new Error('offline'))
	await expect(readTaskTraceDraft('outstanding', 42, 'same')).resolves.toEqual({text: 'newer unsaved edit'})
	expect(http.delete.mock.invocationCallOrder[0]).toBeLessThan(http.put.mock.invocationCallOrder[0])
})
