import {beforeEach, describe, expect, it, vi} from 'vitest'
import {createPinia, setActivePinia} from 'pinia'
import {effectScope, nextTick, ref, watch} from 'vue'
import {useTasktraceTaskChanges, type TasktraceTaskChange} from '@/composables/useTasktraceTaskChanges'
import * as attachments from '@/helpers/attachments'
import * as websocket from '@/composables/useWebSocket'
import {tasktraceTeamStatus, tasktraceTeamSync, tasktraceTeamResolve, tasktraceTeamMembersSearch, tasksTeamShare, tasktraceTeamNotificationsRead, tasktraceTeamNotificationsDelete} from '@/client/generated'
import {useTasktraceTeamStore} from './tasktraceTeam'

vi.mock('@/client/generated', async (original) => ({
	...(await original<typeof import('@/client/generated')>()),
	tasktraceTeamNotificationsRead: vi.fn(), tasktraceTeamNotificationsDelete: vi.fn(), tasktraceTeamStatus: vi.fn(), tasktraceTeamSync: vi.fn(), tasktraceTeamResolve: vi.fn(), tasktraceTeamMembersSearch: vi.fn(), tasksTeamShare: vi.fn(),
}))
const snapshot = () => ({enabled: true, username: 'me', bindings: [], notifications: [], conflicts: [], profiles: [{username: 'me', display_name: '本人'}]})
beforeEach(() => {
	setActivePinia(createPinia())
	vi.resetAllMocks()
	vi.mocked(tasktraceTeamMembersSearch).mockResolvedValue({data: {candidates: []}} as never)
	vi.mocked(tasktraceTeamStatus).mockImplementation(async () => ({data: snapshot()}) as never)
	vi.mocked(tasktraceTeamSync).mockImplementation(async () => ({data: snapshot()}) as never)
})
describe('collaboration refresh work', () => {
	it.each(['poll', 'resolve'])('refreshes only resolved tasks offline, including a delayed remote import after %s', async source => {
		vi.useFakeTimers()
		const visible = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
		const state = websocket.useWebSocket()
		const socket = vi.spyOn(websocket, 'useWebSocket').mockReturnValue({...state, authenticated: ref(false)})
		const scope = effectScope()
		const refresh = vi.fn(async (changes: TasktraceTaskChange[] | null) => changes)
		try {
			const store = useTasktraceTeamStore()
			const binding = {share_id: 'main', task_ids: [41, 42, 43], last_sync: '2026-01-01T00:00:00Z'}
			const local = {id: 'mine', share_id: 'main', node_id: 'a', task_id: 41, field: 'title'}
			const remote = {id: 'other', share_id: 'main', node_id: 'b', task_id: 42, field: 'title'}
			const revised = {id: 'open', share_id: 'main', node_id: 'c', task_id: 43, field: 'title'}
			const before = {...snapshot(), bindings: [binding], conflicts: [local, remote, revised]}
			const next = {...before, conflicts: [{...revised, id: 'new-version'}]}
			const imported = {...next, bindings: [{...binding, last_sync: '2026-01-01T00:01:00Z'}]}
			vi.mocked(tasktraceTeamStatus).mockResolvedValueOnce({data: before} as never)
			await store.refresh(true)
			scope.run(() => useTasktraceTaskChanges(refresh, () => true))
			if (source === 'resolve') {
				vi.mocked(tasktraceTeamResolve).mockResolvedValueOnce({data: next} as never)
				await store.resolve('main', [{conflict_id: local.id, value: 'chosen'}])
				await vi.advanceTimersByTimeAsync(500)
				expect(refresh).toHaveBeenCalledExactlyOnceWith([{task_id: 41, project_id: 0}])
				vi.mocked(tasktraceTeamStatus).mockResolvedValueOnce({data: next} as never)
				await store.refresh(true)
				await vi.advanceTimersByTimeAsync(500)
				expect(refresh).toHaveBeenCalledOnce()
				refresh.mockClear()
			}
			vi.mocked(tasktraceTeamStatus).mockResolvedValueOnce({data: imported} as never)
			await store.refresh(true)
			await vi.advanceTimersByTimeAsync(500)
			expect(refresh).toHaveBeenCalledOnce()
			expect(refresh.mock.calls[0][0]!.map(change => change.task_id).sort()).toEqual(source === 'resolve' ? [42] : [41, 42])
			const later = {...imported, bindings: [{...binding, last_sync: '2026-01-01T00:02:00Z'}]}
			vi.mocked(tasktraceTeamStatus).mockResolvedValue({data: later} as never)
			await store.refresh(true)
			await store.refresh(true)
			await vi.advanceTimersByTimeAsync(3000)
			expect(refresh).toHaveBeenCalledOnce()
		} finally {
			scope.stop()
			socket.mockRestore()
			visible.mockRestore()
			vi.useRealTimers()
		}
	})

	it('invalidates previews for a hidden child and a hidden item, without clearing unrelated tasks', async () => {
		const clear = vi.spyOn(attachments, 'clearAttachmentBlobCache')
		try {
			const store = useTasktraceTeamStore()
			const before = {...snapshot(), bindings: [{share_id: 's', root_task_id: 4, task_ids: [4, 5, 6],
				permission_targets: [{task_id: 4, outstanding_id: 'private'}]}]}
			const after = {...snapshot(), bindings: [{share_id: 's', root_task_id: 4, task_ids: [4, 6], permission_targets: []}]}
			vi.mocked(tasktraceTeamStatus).mockResolvedValueOnce({data: before} as never).mockResolvedValue({data: after} as never)
			await store.refresh(true)
			expect(clear).not.toHaveBeenCalled()
			await store.refresh(true)
			expect(clear).toHaveBeenCalledWith(new Set([4, 5]))
			await store.refresh(true)
			expect(clear).toHaveBeenCalledOnce()
		} finally {
			clear.mockRestore()
		}
	})


	it('catches up after opening offline and merges repeated desktop notifications while an editor is busy', async () => {
		vi.useFakeTimers()
		const visible = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
		const authenticated = ref(false)
		const state = websocket.useWebSocket()
		const socket = vi.spyOn(websocket, 'useWebSocket').mockReturnValue({...state, authenticated})
		const scope = effectScope()
		const refresh = vi.fn(async (changes: TasktraceTaskChange[] | null) => changes)
		const blocked = ref(true)
		try {
			const store = useTasktraceTeamStore()
			await store.refresh(true)
			scope.run(() => useTasktraceTaskChanges(refresh, () => true, () => blocked.value))
			const notification = {id: 'member-progress', task_id: 43, comment_id: 12}
			const status = {...snapshot(), notifications: [notification]}
			vi.mocked(tasktraceTeamStatus).mockResolvedValue({data: status} as never)
			await store.refresh(true)
			await vi.advanceTimersByTimeAsync(1000)
			expect(refresh).not.toHaveBeenCalled()
			blocked.value = false
			await nextTick()
			await vi.advanceTimersByTimeAsync(350)
			expect(refresh).toHaveBeenLastCalledWith([{task_id: 43, project_id: 0}])
			vi.mocked(tasktraceTeamStatus).mockResolvedValue({data: {...status, notifications: [{...notification, read: true}]}} as never)
			await store.refresh(true)
			await vi.advanceTimersByTimeAsync(1000)
			expect(refresh).toHaveBeenCalledOnce()
			authenticated.value = true
			await nextTick()
			await vi.advanceTimersByTimeAsync(350)
			expect(refresh).toHaveBeenLastCalledWith(null)
			await vi.advanceTimersByTimeAsync(60_000)
			expect(refresh).toHaveBeenCalledTimes(2)
		} finally {
			scope.stop()
			socket.mockRestore()
			visible.mockRestore()
			vi.useRealTimers()
		}
	})

	it('reloads open cards for synced roots and children even when the socket missed the events', async () => {
		vi.useFakeTimers()
		const visible = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
		const scope = effectScope()
		const refresh = vi.fn(async (changes: TasktraceTaskChange[] | null) => changes)
		try {
			const store = useTasktraceTeamStore()
			const before = {...snapshot(), bindings: [{share_id: 'main', root_task_id: 42, task_ids: [42, 43, 44]}]}
			const after = {...snapshot(), bindings: [{share_id: 'main', root_task_id: 42, task_ids: [42, 43, 45]}, {share_id: 'part', root_task_id: 43}]}
			vi.mocked(tasktraceTeamStatus).mockResolvedValueOnce({data: before} as never)
			vi.mocked(tasktraceTeamSync).mockResolvedValue({data: after} as never)
			await store.refresh(true)
			scope.run(() => useTasktraceTaskChanges(refresh, () => true))
			await Promise.all([store.sync(), store.sync()])
			await vi.advanceTimersByTimeAsync(350)
			expect(refresh).toHaveBeenCalledOnce()
			const ids = refresh.mock.calls[0][0]!.map(change => change.task_id)
			expect(ids.sort()).toEqual([42, 43, 44, 45])
			// A desktop sync can have already consumed the change and left the status identical.
			await store.sync()
			await vi.advanceTimersByTimeAsync(350)
			expect(refresh).toHaveBeenCalledTimes(2)
			vi.mocked(tasktraceTeamStatus).mockResolvedValue({data: after} as never)
			await store.refresh(true)
			await vi.advanceTimersByTimeAsync(5000)
			expect(refresh).toHaveBeenCalledTimes(2)
		} finally {
			scope.stop()
			visible.mockRestore()
			vi.useRealTimers()
		}
	})

	it('waits for a member save before starting a newer status read', async () => {
		let finish!: (value: never) => void
		vi.mocked(tasksTeamShare).mockImplementationOnce(() => new Promise<never>(resolve => { finish = resolve }))
		const store = useTasktraceTeamStore()
		const save = store.share(1, ['other'])
		const read = store.refresh(true)
		await Promise.resolve()
		await Promise.resolve()
		expect(tasktraceTeamStatus).not.toHaveBeenCalled()
		const next = {...snapshot(), bindings: [{share_id: 'new', members: ['me', 'other']}]}
		vi.mocked(tasktraceTeamStatus).mockResolvedValue({data: next} as never)
		finish({data: next} as never)
		await Promise.all([save, read])
		expect(store.status.bindings?.[0].share_id).toBe('new')
		expect(tasktraceTeamStatus).toHaveBeenCalledTimes(1)
	})
	it('coalesces a burst of component mounts even when reads finish between mounts', async () => {
		const store = useTasktraceTeamStore()
		for (let i = 0; i < 20; i++) await store.refresh()
		expect(tasktraceTeamStatus).toHaveBeenCalledTimes(1)
	})
	it('retains reactive status when 20 fresh reads contain no changes', async () => {
		const store = useTasktraceTeamStore()
		await store.refresh()
		const changed = vi.fn()
		const stop = watch(() => store.status, changed, {flush: 'sync'})
		for (let i = 0; i < 20; i++) await store.refresh(true)
		stop()
		expect(changed).not.toHaveBeenCalled()
	})
	it('shares an in-flight sync between the automatic timer and explicit entry points', async () => {
		let finish!: (value: never) => void
		vi.mocked(tasktraceTeamSync).mockImplementationOnce(() => new Promise<never>(resolve => {finish = resolve}))
		const store = useTasktraceTeamStore()
		const automatic = store.sync()
		const manual = store.sync()
		await Promise.resolve()
		await Promise.resolve()
		expect(tasktraceTeamSync).toHaveBeenCalledTimes(1)
		finish({data: snapshot()} as never)
		const results = await Promise.all([automatic, manual])
		expect(results[0]).toEqual(results[1])
		expect(store.loading).toBe(false)
	})
	it('does not turn an explicit synchronization into an in-flight status read', async () => {
		let finish!: (value: never) => void
		vi.mocked(tasktraceTeamStatus).mockImplementationOnce(() => new Promise<never>(resolve => { finish = resolve }))
		const store = useTasktraceTeamStore()
		const read = store.refresh()
		const sync = store.sync()
		await Promise.resolve()
		finish({data: snapshot()} as never)
		await Promise.all([read, sync])
		expect(tasktraceTeamSync).toHaveBeenCalledTimes(1)
	})
	it('retries unresolved background identities after a cooldown instead of every refresh', async () => {
		let now = 10000
		const clock = vi.spyOn(Date, 'now').mockImplementation(() => now)
		try {
			vi.mocked(tasktraceTeamStatus).mockImplementation(async () => ({data: {...snapshot(), repository: {candidates: ['missing-user']}}}) as never)
			const store = useTasktraceTeamStore()
			for (let i = 0; i < 20; i++) { await store.refresh(true); await Promise.resolve() }
			expect(tasktraceTeamMembersSearch).toHaveBeenCalledTimes(1)
			now += 300001
			await store.refresh(true)
			expect(tasktraceTeamMembersSearch).toHaveBeenCalledTimes(2)
		} finally { clock.mockRestore() }
	})
	it('does not replace a saved membership with an older status response', async () => {
		let finish!: (value: never) => void
		vi.mocked(tasktraceTeamStatus).mockImplementationOnce(() => new Promise<never>(resolve => { finish = resolve }))
		const store = useTasktraceTeamStore()
		const read = store.refresh()
		vi.mocked(tasksTeamShare).mockResolvedValue({data: {...snapshot(), bindings: [{share_id: 'new', members: ['me', 'other']}]}} as never)
		await store.share(1, ['other'])
		finish({data: snapshot()} as never)
		await read
		expect(store.status.bindings?.[0].share_id).toBe('new')
	})
	it('abandons a stuck collaboration write and continues the write queue', async () => {
		vi.useFakeTimers()
		try {
			let firstSignal: AbortSignal | null | undefined
			vi.mocked(tasksTeamShare).mockImplementationOnce(options => {
				firstSignal = options.signal
				return new Promise<never>(() => undefined)
			})
			const store = useTasktraceTeamStore()
			const first = store.share(1, ['stuck-member'])
			const rejected = expect(first).rejects.toThrow('协作操作等待超时')
			await vi.advanceTimersByTimeAsync(90_000)
			await rejected
			expect(firstSignal?.aborted).toBe(true)
			expect(store.loading).toBe(false)

			vi.mocked(tasksTeamShare).mockResolvedValueOnce({data: snapshot()} as never)
			await store.share(2, ['next-member'])
			expect(tasksTeamShare).toHaveBeenCalledTimes(2)
			expect(store.loading).toBe(false)
		} finally {
			vi.useRealTimers()
		}
	})
})


describe('team notification read counts', () => {
	it('never sends an empty wildcard and snapshots IDs before queued writes', async () => {
		const store = useTasktraceTeamStore()
		await store.markNotificationsRead([])
		await store.markNotificationsRead([' '])
		expect(tasktraceTeamNotificationsRead).not.toHaveBeenCalled()
		vi.mocked(tasktraceTeamNotificationsRead).mockResolvedValue({data: snapshot()} as never)
		const ids = ['shown']
		const saving = store.markNotificationsRead(ids)
		ids.push('later')
		await saving
		expect(tasktraceTeamNotificationsRead).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({body: {ids: ['shown']}}))
	})

	it('keeps read history out of the unread count and uses a separate delete action', async () => {
		const store = useTasktraceTeamStore()
		const history = {...snapshot(), notifications: [{id: 'one', read: false}, {id: 'two', read: false}]}
		vi.mocked(tasktraceTeamStatus).mockResolvedValue({data: history} as never)
		await store.refresh()
		expect(store.notificationCount).toBe(2); expect(store.activityCount).toBe(2)
		const read = {...history, notifications: [{id: 'one', read: true}, {id: 'two', read: false}]}
		vi.mocked(tasktraceTeamNotificationsRead).mockResolvedValue({data: read} as never)
		await store.markNotificationsRead(['one'])
		expect(tasktraceTeamNotificationsRead).toHaveBeenCalledWith(expect.objectContaining({body: {ids: ['one']}}))
		expect(tasktraceTeamNotificationsDelete).not.toHaveBeenCalled()
		expect(store.notificationCount).toBe(2); expect(store.unreadNotificationCount).toBe(1); expect(store.activityCount).toBe(1)
		vi.mocked(tasktraceTeamStatus).mockResolvedValue({data: read} as never)
		await store.refresh(true)
		expect(store.unreadNotificationCount).toBe(1)
		vi.mocked(tasktraceTeamNotificationsDelete).mockResolvedValue({data: {...read, notifications: [read.notifications[1]]}} as never)
		await store.dismissNotifications(['one'])
		expect(tasktraceTeamNotificationsDelete).toHaveBeenCalledWith(expect.objectContaining({body: {ids: ['one']}}))
		expect(store.notificationCount).toBe(1)
	})
})
