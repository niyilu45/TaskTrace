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
		const reading = readTaskTraceDraft('progress', 42, 'pending-read')
		await vi.waitFor(() => expect(http.get).toHaveBeenCalledOnce())
		rememberTaskTraceDraft('progress', 42, 'pending-read', {progress: 'new'})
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
		await expect(writeTaskTraceDraft('progress', 42, 'pending-write', {progress: 'recover me'})).rejects.toThrow('process killed')
		http.get.mockRejectedValue(new Error('still offline'))
		await expect(readTaskTraceDraft<{progress: string}>('progress', 42, 'pending-write')).resolves.toEqual({progress: 'recover me'})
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

describe('TaskTrace draft revisions', () => {
	it.each(['progress', 'outstanding'] as const)('keeps a new %s emergency copy when an older tab saves or undoes', async kind => {
		const args = [kind, 123, 'shared-key'] as const
		http.get.mockResolvedValue({data: {exists: false}})
		await readTaskTraceDraft(...args)
		vi.resetModules()
		const other = await import('./tasktraceDraftCache')
		await other.readTaskTraceDraft(...args)
		http.put.mockResolvedValue({headers: {etag: '"new"'}})
		await other.writeTaskTraceDraft(...args, {text: 'new'})
		await expect(writeTaskTraceDraft(...args, {text: 'old'})).rejects.toThrow('其他窗口')
		await deleteTaskTraceDraft(...args)
		expect(http.put).toHaveBeenCalledOnce()
		expect(http.delete).not.toHaveBeenCalled()
		http.get.mockRejectedValue(new Error('offline'))
		await expect(other.readTaskTraceDraft(...args)).resolves.toEqual({text: 'new'})
	})

	it('uses the last successful revision inside the queue, including old local copies', async () => {
		const args = ['progress', 43, 'legacy'] as const
		const key = 'tasktrace-emergency-draft:progress:43:legacy'
		localStorage.setItem(key, JSON.stringify({updated: Date.now(), value: {text: 'old'}}))
		http.get.mockResolvedValue({headers: {etag: '"first"'}, data: {exists: true, content: '{"text":"old"}'}})
		await expect(readTaskTraceDraft(...args)).resolves.toEqual({text: 'old'})
		http.put.mockResolvedValueOnce({headers: {etag: '"second"'}}).mockResolvedValueOnce({headers: {etag: '"third"'}})
		http.delete.mockResolvedValue({})
		await Promise.all([
			writeTaskTraceDraft(...args, {text: 'one'}),
			writeTaskTraceDraft(...args, {text: 'two'}),
			deleteTaskTraceDraft(...args),
		])
		expect(http.put.mock.calls[0][2].headers).toEqual({'If-Match': '"first"'})
		expect(http.put.mock.calls[1][2].headers).toEqual({'If-Match': '"second"'})
		expect(http.delete.mock.calls[0][1].headers).toEqual({'If-Match': '"third"'})
		expect(localStorage.getItem(key)).toBeNull()
		await writeTaskTraceDraft(...args, {text: 'after save'})
		expect(http.put.mock.calls[2][2].headers).toEqual({'If-None-Match': '*'})
	})

	it('does not adopt a conflicting server revision when rereading a newer local edit', async () => {
		const args = ['outstanding', 44, 'item'] as const
		http.get.mockResolvedValueOnce({headers: {etag: '"base"'}, data: {exists: true, content: '{"text":"base"}'}})
		await readTaskTraceDraft(...args)
		const conflict = {response: {status: 412}}
		http.put.mockRejectedValue(conflict)
		http.delete.mockRejectedValue(conflict)
		await expect(writeTaskTraceDraft(...args, {text: 'unsaved'})).rejects.toBe(conflict)
		http.get.mockResolvedValue({headers: {etag: '"other"'}, data: {exists: true, content: '{"text":"other"}', updated: '2020-01-01'}})
		await expect(readTaskTraceDraft(...args)).resolves.toEqual({text: 'unsaved'})
		await expect(writeTaskTraceDraft(...args, {text: 'unsaved again'})).rejects.toBe(conflict)
		await expect(deleteTaskTraceDraft(...args)).rejects.toBe(conflict)
		expect(http.put.mock.calls[1][2].headers).toEqual({'If-Match': '"base"'})
		expect(http.delete.mock.calls[0][1].headers).toEqual({'If-Match': '"base"'})
	})

	it('does not resurrect a locally cached edit after another tab removed its base', async () => {
		const args = ['progress', 45, 'removed'] as const
		http.get.mockResolvedValueOnce({headers: {etag: '"old"'}, data: {exists: true, content: '{"text":"old"}'}})
		await readTaskTraceDraft(...args)
		rememberTaskTraceDraft(...args, {text: 'pending'})
		http.get.mockResolvedValue({data: {exists: false}})
		await expect(readTaskTraceDraft(...args)).resolves.toEqual({text: 'pending'})
		http.put.mockRejectedValue({response: {status: 412}})
		await expect(writeTaskTraceDraft(...args, {text: 'unsaved'})).rejects.toBeDefined()
		expect(http.put.mock.calls[0][2].headers).toEqual({'If-Match': '"old"'})
	})

	it('does not recreate an emergency copy another tab explicitly cleared before the first PUT', async () => {
		const args = ['outstanding', 46, 'new'] as const
		rememberTaskTraceDraft(...args, {text: 'unsaved'})
		vi.resetModules()
		const other = await import('./tasktraceDraftCache')
		http.get.mockResolvedValue({data: {exists: false}})
		await other.readTaskTraceDraft(...args)
		http.delete.mockResolvedValue({})
		await other.deleteTaskTraceDraft(...args)
		await expect(writeTaskTraceDraft(...args, {text: 'old'})).rejects.toThrow('其他窗口')
		expect(http.put).not.toHaveBeenCalled()
		await expect(readTaskTraceDraft(...args)).resolves.toBeNull()
	})

	it.each([401, 403, 404, 410])('does not return an emergency copy on HTTP %i', async status => {
		rememberTaskTraceDraft('progress', status, 'denied', {text: 'private'})
		const denial = {response: {status}}
		http.get.mockRejectedValue(denial)
		await expect(readTaskTraceDraft('progress', status, 'denied')).rejects.toBe(denial)
	})
})
