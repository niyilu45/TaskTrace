import {defineStore} from 'pinia'
import {computed, ref} from 'vue'
import equal from 'fast-deep-equal'

import {
	tasksTeamShare,
	tasktraceTeamConfigure,
	tasktraceTeamImport,
	tasktraceTeamMembersAccessCreate,
	tasktraceTeamMembersAccessDelete,
	tasktraceTeamMembersImport,
	tasktraceTeamMembersSearch,
	tasktraceTeamNotificationsRead,
	tasktraceTeamNotificationsDelete,
	tasktraceTeamPermissionsConfigure,
	tasktraceTeamResolve,
	tasktraceTeamStatus,
	tasktraceTeamSync,
	type TaskTraceTeamBindingStatus,
	type TaskTraceTeamConflict,
	type TaskTraceTeamMemberCandidate,
	type TaskTraceTeamMemberImportResult,
	type TaskTraceTeamPermissionUpdate,
	type TaskTraceTeamResolution,
	type TaskTraceTeamStatus,
} from '@/client/generated'
import {clearAttachmentBlobCache} from '@/helpers/attachments'
import {overrideTeamLinkRepository} from '@/helpers/tasktraceTeam'
import {publishTasktraceTaskChanges} from '@/helpers/tasktraceTaskEvents'
import {useWebSocket} from '@/composables/useWebSocket'
import {isTeamAccessCancelled, needsTeamAccessConsent, teamAccessHeaders, withTeamAccessConsent} from '@/helpers/tasktraceTeamAccess'
import {
	mergeTeamMemberCandidates,
	teamMemberDisplayName,
	teamMemberKey,
	teamMemberVerification,
} from '@/helpers/tasktraceTeamMembers'

const TEAM_READ_TIMEOUT = 30_000
const TEAM_WRITE_TIMEOUT = 90_000
const TEAM_ELEVATED_ACCESS_TIMEOUT = 150_000

async function withRequestTimeout<T>(
	request: (signal: AbortSignal) => Promise<T>,
	timeoutMs: number,
): Promise<T> {
	const controller = new AbortController()
	let timeout: ReturnType<typeof setTimeout> | undefined
	const expired = new Promise<never>((_resolve, reject) => {
		timeout = setTimeout(() => {
			reject(new Error('协作操作等待超时，请检查团队共享目录或网络连接后重试。'))
			controller.abort()
		}, timeoutMs)
	})
	try {
		return await Promise.race([request(controller.signal), expired])
	} finally {
		if (timeout) clearTimeout(timeout)
	}
}

function removedVisibility(before: TaskTraceTeamStatus, after: TaskTraceTeamStatus) {
	const ids = new Set<number>()
	const remaining = new Map(after.bindings?.map(binding => [binding.share_id, binding]))
	for (const binding of before.bindings ?? []) {
		const next = remaining.get(binding.share_id)
		const tasks = new Set(next?.task_ids)
		for (const id of binding.task_ids ?? []) if (!tasks.has(id)) ids.add(id)
		if (!next && binding.root_task_id) ids.add(binding.root_task_id)
		const items = new Set(next?.permission_targets?.map(target => [target.task_id, target.outstanding_id].join(':')))
		for (const target of binding.permission_targets ?? []) {
			if (target.task_id && target.outstanding_id && !items.has([target.task_id, target.outstanding_id].join(':'))) ids.add(target.task_id)
		}
	}
	return ids
}

function publishSyncedTasks(before: TaskTraceTeamStatus, after: TaskTraceTeamStatus, explicit: boolean, ids: Set<number>) {
	if (explicit) {
		// A manual sync may return unchanged metadata after the desktop process
		// already imported the edits. Include removed children to refresh old views.
		for (const binding of [...(before.bindings ?? []), ...(after.bindings ?? [])]) {
			if (binding.root_task_id) ids.add(binding.root_task_id)
			for (const id of binding.task_ids ?? []) if (id > 0) ids.add(id)
		}
	} else {
		// Without live events, the existing status poll can still identify new or
		// newly resolved notices. A read receipt or last_sync tick is not an edit.
		const known = new Map((before.notifications ?? []).map(notice => [notice.id, notice]))
		for (const notice of after.notifications ?? []) {
			const previous = known.get(notice.id)
			if (notice.task_id && (previous?.task_id !== notice.task_id || previous?.comment_id !== notice.comment_id)) ids.add(notice.task_id)
		}
	}
	if (ids.size) publishTasktraceTaskChanges([...ids].map(id => ({task_id: id, project_id: 0})))
}

export const useTasktraceTeamStore = defineStore('tasktraceTeam', () => {
	const {authenticated} = useWebSocket()
	const status = ref<TaskTraceTeamStatus>({enabled: false, bindings: [], conflicts: [], notifications: []})
	const loading = ref(false)
	const loaded = ref(false)
	const directoryProfiles = ref<Record<string, TaskTraceTeamMemberCandidate>>({})
	let activeRead: Promise<TaskTraceTeamStatus> | null = null
	let activeSync: Promise<TaskTraceTeamStatus> | null = null
	const mutations = new Set<Promise<unknown>>()
	let writeTail: Promise<unknown> = Promise.resolve()
	let lastReadAt = -Infinity
	const profileRetryAfter = new Map<string, number>()
	let pending = 0
	let requestSequence = 0
	let appliedSequence = 0
	const hydratingProfiles = new Set<string>()
	const pendingImports = new Map<string, Set<number>>()

	function collectResolvedTasks(before: TaskTraceTeamStatus, after: TaskTraceTeamStatus, ids: Set<number>, submitted?: TaskTraceTeamResolution[]) {
		if (!before.conflicts?.length && !pendingImports.size) return
		const previous = new Map(before.bindings?.map(binding => [binding.share_id, binding.last_sync]))
		const latest = new Map(after.bindings?.map(binding => [binding.share_id, binding.last_sync]))
		for (const [share, tasks] of pendingImports) {
			if (latest.has(share) && latest.get(share) === previous.get(share)) continue
			if (latest.has(share)) for (const id of tasks) ids.add(id)
			pendingImports.delete(share)
		}
		// A new set of options changes the ID without resolving the conflict.
		const target = (item: TaskTraceTeamConflict) => JSON.stringify([item.share_id, item.node_id, item.task_id, item.field])
		const open = new Set(after.conflicts?.map(target))
		const committed = new Set(submitted?.map(choice => choice.conflict_id))
		for (const item of before.conflicts ?? []) {
			const share = item.share_id, task = item.task_id
			if (!share || !task || open.has(target(item))) continue
			// Resolving one row may retire a peer's decision before the desktop has imported it.
			if (!committed.has(item.id) && latest.get(share) && latest.get(share) === previous.get(share)) {
				const tasks = pendingImports.get(share) ?? new Set<number>()
				tasks.add(task)
				pendingImports.set(share, tasks)
				if (submitted) continue
			}
			ids.add(task)
		}
	}

	function apply(next?: TaskTraceTeamStatus, sequence = ++requestSequence, synced = false, submitted?: TaskTraceTeamResolution[]) {
		if (sequence < appliedSequence) return status.value
		appliedSequence = sequence
		if (next) {
			const before = status.value
			if (!equal(before, next)) status.value = next
			const missedEvents = loaded.value && !authenticated.value && before !== status.value
			const changedTasks = before !== status.value ? removedVisibility(before, next) : new Set<number>()
			if (changedTasks.size) clearAttachmentBlobCache(new Set(changedTasks))
			if (authenticated.value || !next.enabled) pendingImports.clear()
			else if (missedEvents) collectResolvedTasks(before, next, changedTasks, submitted)
			if (next.enabled && (synced || missedEvents || changedTasks.size)) {
				publishSyncedTasks(before, next, synced, changedTasks)
			}
			lastReadAt = Date.now()
			rememberMemberProfiles((next.profiles ?? []).map(profile => ({
				username: profile.username || '',
				account_name: profile.account_name || profile.username || '',
				display_name: profile.display_name,
				email: profile.email,
			})))
		}
		loaded.value = true
		void hydrateMemberProfiles()
		return status.value
	}

	async function run(
		request: (signal: AbortSignal) => Promise<{data: TaskTraceTeamStatus}>,
		kind: 'read' | 'sync' | 'write' = 'write',
		timeoutMs = kind === 'read' ? TEAM_READ_TIMEOUT : TEAM_WRITE_TIMEOUT,
		submitted?: TaskTraceTeamResolution[],
	): Promise<TaskTraceTeamStatus> {
		// A status read started during a write must see the completed mutation.
		if (kind === 'read' && mutations.size) {
			await Promise.allSettled([...mutations])
			return run(request, kind)
		}
		if (kind === 'read' && activeRead) return activeRead
		if (kind === 'sync' && activeSync) return activeSync
		if (kind !== 'read') { lastReadAt = -Infinity; activeRead = null }
		const sequence = ++requestSequence
		pending++
		loading.value = true
		const start = kind === 'read' ? Promise.resolve() : writeTail.catch(() => undefined)
		const operation = start
			.then(() => withRequestTimeout(request, timeoutMs))
			.then(result => apply(result.data, sequence, kind === 'sync', submitted))
			.finally(() => {
				mutations.delete(operation)
				pending--
				loading.value = pending > 0
				if (activeRead === operation) activeRead = null
				if (activeSync === operation) activeSync = null
			})
		if (kind !== 'read') mutations.add(operation)
		if (kind !== 'read') writeTail = operation.then(() => undefined, () => undefined)
		if (kind === 'read') activeRead = operation
		if (kind === 'sync') activeSync = operation
		return operation
	}

	async function refresh(force = false, scanAccess = false) {
		if (!force && !scanAccess && loaded.value && Date.now() - lastReadAt < 2000 && pending === 0) return status.value
		if (scanAccess) activeRead = null
		return run(signal => tasktraceTeamStatus({signal, headers: scanAccess ? {'X-TaskTrace-Refresh-Access': true} : undefined}), 'read')
	}

	async function sync() {
		return run(signal => tasktraceTeamSync({signal}), 'sync')
	}

	async function accessAction<T>(action: Parameters<typeof withTeamAccessConsent<T>>[0], label: string) {
		try {
			return await withTeamAccessConsent(action, label)
		} catch (cause) {
			if (isTeamAccessCancelled(cause)) return false as const
			throw cause
		}
	}

	async function share(taskId: number, members: string[]) {
		return accessAction(consent => run(signal => tasksTeamShare({path: {task: taskId}, body: {members}, headers: teamAccessHeaders(consent), signal}), 'write', consent.elevate ? TEAM_ELEVATED_ACCESS_TIMEOUT * Math.max(1, members.length) : TEAM_WRITE_TIMEOUT), '更新协作成员')
	}

	async function importLink(link: string, projectId: number, repository = '') {
		return run(signal => tasktraceTeamImport({body: {link: overrideTeamLinkRepository(link, repository), project_id: projectId}, signal}))
	}

	async function configure(shareId: string, notify: boolean) {
		return run(signal => tasktraceTeamConfigure({body: {share_id: shareId, notify}, signal}))
	}

	async function configurePermissions(shareId: string, taskId: number, outstandingId: string, permissions: TaskTraceTeamPermissionUpdate[]) {
		return accessAction(consent => run(signal => tasktraceTeamPermissionsConfigure({body: {
			share_id: shareId,
			task_id: taskId,
			outstanding_id: outstandingId,
			permissions,
		}, headers: teamAccessHeaders(consent), signal}), 'write', consent.elevate ? TEAM_ELEVATED_ACCESS_TIMEOUT : TEAM_WRITE_TIMEOUT), '更新协作权限')
	}

	async function resolve(shareId: string, resolutions: TaskTraceTeamResolution[]) {
		return run(signal => tasktraceTeamResolve({body: {share_id: shareId, resolutions}, signal}), 'write', TEAM_WRITE_TIMEOUT, resolutions)
	}

	async function dismissNotifications(ids: string[] = []) {
		return run(signal => tasktraceTeamNotificationsDelete({body: {ids}, signal}))
	}

	async function markNotificationsRead(ids: string[]) {
		// An empty list is a wildcard to the server. Snapshot before entering the write queue.
		const selected = ids.filter(id => id.trim())
		if (!selected.length) return status.value
		return run(signal => tasktraceTeamNotificationsRead({body: {ids: selected}, signal}))
	}

	async function searchMembers(query: string, signal?: AbortSignal, quick = false): Promise<TaskTraceTeamMemberCandidate[]> {
		const result = await tasktraceTeamMembersSearch({
			query: {q: query},
			signal,
			headers: quick ? {'X-TaskTrace-Quick': true} : undefined,
		})
		const candidates = result.data.candidates ?? []
		rememberMemberProfiles(candidates)
		return candidates
	}

	function rememberMemberProfiles(candidates: TaskTraceTeamMemberCandidate[]) {
		const next = {...directoryProfiles.value}
		let changed = false
		for (const candidate of candidates) {
			const key = teamMemberKey(candidate.account_name || candidate.username || candidate.email)
			if (!key) continue
			const merged = mergeTeamMemberCandidates([next[key]].filter(Boolean) as TaskTraceTeamMemberCandidate[], [candidate])[0]
			if (!equal(next[key], merged)) { next[key] = merged; changed = true }
		}
		if (changed) directoryProfiles.value = next
	}

	function memberProfile(username: string): TaskTraceTeamMemberCandidate {
		const key = teamMemberKey(username)
		return directoryProfiles.value[key] || {
			username: key || username,
			account_name: username,
		}
	}

	function displayNameFor(username: string) {
		return teamMemberDisplayName(memberProfile(username))
	}

	function identityTitleFor(username: string) {
		return teamMemberVerification(memberProfile(username))
	}

	function avatarFor(username: string) {
		const key = teamMemberKey(username)
		return status.value.profiles?.find(profile => teamMemberKey(profile.username) === key)?.avatar || ''
	}

	function uniqueMembers(values: Array<string | null | undefined>) {
		const members = new Map<string, string>()
		for (const value of values) {
			const member = value?.trim()
			const key = teamMemberKey(member)
			if (member && key && !members.has(key)) members.set(key, member)
		}
		return [...members.values()]
	}

	type TeamAccessLevel = 'read' | 'write'
	type RepositoryAccessMember = {account_name?: string, access?: TeamAccessLevel}

	function repositoryAccessMembers(): RepositoryAccessMember[] {
		return ((status.value.repository as (typeof status.value.repository & {members?: RepositoryAccessMember[]}) | undefined)?.members ?? [])
	}

	function maximumAccessFor(member: string): TeamAccessLevel | undefined {
		if (teamMemberKey(member) === teamMemberKey(status.value.username)) return 'write'
		return repositoryAccessMembers().find(item => teamMemberKey(item.account_name) === teamMemberKey(member))?.access
	}

	function memberAccessOptions(member: TaskTraceTeamMemberCandidate | string, elevate = false, access: TeamAccessLevel = 'write', createShare = false) {
		const candidate = typeof member === 'string' ? memberProfile(member) : member
		const accountName = candidate.account_name || candidate.username
		if (!accountName) throw new Error('缺少 Windows 账户名，无法设置 teamData 权限。')
		return {
			body: {
				account_name: accountName,
				username: candidate.username,
				display_name: candidate.display_name,
				email: candidate.email,
				access,
			},
			headers: teamAccessHeaders({elevate, createShare}),
		}
	}

	async function hydrateMemberProfiles() {
		// Leave browser connections available for project navigation and task saves.
		for (const member of memberRoster.value) {
			if (hydratingProfiles.size >= 2) break
			const key = teamMemberKey(member)
			const profile = directoryProfiles.value[key]
			const hasDirectoryIdentity = Boolean(profile?.email || (profile?.display_name && teamMemberKey(profile.display_name) !== key))
			if (!key || hydratingProfiles.has(key) || hasDirectoryIdentity || Date.now() < (profileRetryAfter.get(key) ?? 0)) continue
			// Failed/background directory lookups must not restart on every status poll.
			// Explicit user searches still run immediately.
			profileRetryAfter.set(key, Date.now() + 300_000)
			hydratingProfiles.add(key)
			// Resolving a display name must never grant or rewrite Windows permissions.
			void withRequestTimeout(signal => searchMembers(key, signal), TEAM_READ_TIMEOUT)
				.catch(() => undefined)
				.finally(() => {
					hydratingProfiles.delete(key)
					void hydrateMemberProfiles()
				})
		}
	}

	async function grantMember(member: TaskTraceTeamMemberCandidate | string, elevate = false, access: TeamAccessLevel = 'write', createShare = false) {
		return run(
			signal => tasktraceTeamMembersAccessCreate({...memberAccessOptions(member, elevate, access, createShare), signal}),
			'write',
			elevate ? TEAM_ELEVATED_ACCESS_TIMEOUT : TEAM_WRITE_TIMEOUT,
		)
	}

	async function grantMemberWithConsent(member: TaskTraceTeamMemberCandidate | string, access: TeamAccessLevel = 'write') {
		const result = await accessAction(
			consent => grantMember(member, consent.elevate, access, consent.createShare),
			`为 ${typeof member === 'string' ? displayNameFor(member) : teamMemberDisplayName(member)} 设置 teamData ${access === 'write' ? '读写' : '仅读'}权限`,
		)
		if (result && typeof member !== 'string') rememberMemberProfiles([member])
		return result
	}

	async function setMemberAccessWithConsent(member: TaskTraceTeamMemberCandidate | string, access: TeamAccessLevel) {
		return grantMemberWithConsent(member, access)
	}

	async function removeMemberWithConsent(member: string) {
		return accessAction(consent => removeMember(member, consent.elevate), `删除 ${displayNameFor(member)} 的 teamData 权限`)
	}

	async function ensureMemberAccess(members: string[], access: TeamAccessLevel = 'write') {
		for (const member of uniqueMembers(members)) {
			if (teamMemberKey(member) === teamMemberKey(status.value.username)) continue
			const current = maximumAccessFor(member)
			// Binding membership alone is not evidence of Windows share permission.
			if (status.value.repository?.shared !== false && (current === 'write' || current === access)) continue
			if (!await grantMemberWithConsent(member, access)) return false
		}
		return true
	}

	let reconcilingAccess: Promise<string[]> | null = null
	async function reconcileMemberAccess(): Promise<string[]> {
		if (reconcilingAccess) return reconcilingAccess
		reconcilingAccess = (async () => {
			// The backend compares current NTFS/SMB rights with effective task rights.
			// A task member can be known while still lacking local repository access.
			const pendingMembers = [...(status.value.repository?.pending_members ?? [])]
			const added: string[] = []
			for (const member of pendingMembers) {
				if (!member.account_name || teamMemberKey(member.account_name) === teamMemberKey(status.value.username)) continue
				if (!await grantMemberWithConsent(member.account_name, member.access === 'write' ? 'write' : 'read')) break
				added.push(member.account_name)
			}
			return added
		})().finally(() => { reconcilingAccess = null })
		return reconcilingAccess
	}

	async function setMemberAccess(member: TaskTraceTeamMemberCandidate | string, access: TeamAccessLevel, elevate = false) {
		return grantMember(member, elevate, access)
	}

	async function removeMember(accountName: string, elevate = false) {
		return run(signal => tasktraceTeamMembersAccessDelete({
			path: {member: accountName},
			headers: elevate ? {'X-TaskTrace-Elevate': true} : undefined,
			signal,
		}), 'write', elevate ? TEAM_ELEVATED_ACCESS_TIMEOUT : TEAM_WRITE_TIMEOUT)
	}

	async function importMembers(link: string): Promise<TaskTraceTeamMemberImportResult> {
		const sequence = ++requestSequence
		lastReadAt = -Infinity
		activeRead = null
		pending++
		loading.value = true
		const start = writeTail.catch(() => undefined)
		const operation = start.then(() => withRequestTimeout(
			signal => tasktraceTeamMembersImport({body: {link}, signal}),
			TEAM_WRITE_TIMEOUT,
		))
		mutations.add(operation)
		writeTail = operation.then(() => undefined, () => undefined)
		try {
			const result = await operation
			if (result.data.status) apply(result.data.status, sequence)
			// Member-link imports preserve partial successes. Retry only permission
			// failures through the same explicit sharing/UAC flow as a searched member.
			const added = [...(result.data.added ?? [])]
			const failed = [] as NonNullable<TaskTraceTeamMemberImportResult['failed']>
			for (const failure of result.data.failed ?? []) {
				if (!failure.username || !needsTeamAccessConsent({message: failure.reason})) {
					failed.push(failure)
					continue
				}
				try {
					if (await grantMemberWithConsent(failure.username)) added.push(failure.username)
					else failed.push(failure)
				} catch (cause) {
					failed.push({...failure, reason: cause instanceof Error ? cause.message : failure.reason})
				}
			}
			return {...result.data, status: status.value, added: uniqueMembers(added), failed}
		} finally {
			mutations.delete(operation)
			pending--
			loading.value = pending > 0
		}
	}

	function bindingForTask(taskId: number): TaskTraceTeamBindingStatus | undefined {
		return status.value.bindings?.find(binding => binding.root_task_id === taskId || binding.task_ids?.includes(taskId))
	}

	function permissionForTask(taskId: number) {
		const binding = bindingForTask(taskId)
		const target = binding?.permission_targets?.find(item => item.kind === 'task' && item.task_id === taskId)
		const username = teamMemberKey(status.value.username)
		return target?.permissions?.find(permission => teamMemberKey(permission.username) === username)
	}

	function canWriteTask(taskId: number) {
		const binding = bindingForTask(taskId)
		if (!binding) return true
		const permission = permissionForTask(taskId)
		if (permission) return permission.write === true
		return teamMemberKey(binding.owner) === teamMemberKey(status.value.username)
	}

	async function refreshWritePermission(taskId: number) {
		if (!loaded.value) await refresh(true)
		if (!bindingForTask(taskId)) return true
		await refresh(true)
		return canWriteTask(taskId)
	}

	async function configureAssignees(shareId: string, taskId: number, assignees: string[]) {
		return accessAction(consent => run(signal => tasktraceTeamPermissionsConfigure({body: {
			share_id: shareId,
			task_id: taskId,
			assignees,
		}, headers: teamAccessHeaders(consent), signal}), 'write', consent.elevate ? TEAM_ELEVATED_ACCESS_TIMEOUT : TEAM_WRITE_TIMEOUT), '更新受理人权限')
	}

	const conflictCount = computed(() => status.value.conflicts?.length ?? 0)
	const notificationCount = computed(() => status.value.notifications?.length ?? 0)
	const unreadNotificationCount = computed(() => status.value.notifications?.filter(notice => !notice.read).length ?? 0)
	const activityCount = computed(() => conflictCount.value + unreadNotificationCount.value)
	const memberRoster = computed(() => {
		const members = new Map<string, string>()
		const add = (value?: string | null) => {
			const username = value?.trim()
			if (!username) return
			const key = teamMemberKey(username)
			if (!members.has(key)) members.set(key, username)
		}
		add(status.value.username)
		for (const binding of status.value.bindings ?? []) {
			add(binding.owner)
			for (const member of binding.members ?? []) add(member)
			for (const target of binding.permission_targets ?? []) {
				for (const permission of target.permissions ?? []) add(permission.username)
			}
		}
		for (const member of status.value.repository?.candidates ?? []) add(member)
		for (const member of repositoryAccessMembers()) add(member.account_name)
		for (const member of status.value.unassigned_members ?? []) add(member)
		return [...members.values()].sort((left, right) => left.localeCompare(right, 'zh-CN'))
	})

	return {status, loading, loaded, conflictCount, notificationCount, unreadNotificationCount, activityCount, memberRoster, reconcileMemberAccess, ensureMemberAccess, grantMemberWithConsent, setMemberAccessWithConsent, removeMemberWithConsent, refresh, sync, share, importLink, configure, configurePermissions, configureAssignees, resolve, dismissNotifications, markNotificationsRead, searchMembers, grantMember, setMemberAccess, maximumAccessFor, removeMember, importMembers, bindingForTask, permissionForTask, canWriteTask, refreshWritePermission, memberProfile, displayNameFor, identityTitleFor, avatarFor, uniqueMembers, memberKey: teamMemberKey}
})
