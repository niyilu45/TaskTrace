import {apiV2Url, AuthenticatedHTTPFactory} from '@/helpers/fetcher'
import {taskSaveStatus, withTaskSaveDeadline} from './taskSave'

// Each tab must keep its own baseline. Never advance it on a rejected write.
const serverTags = new Map<string, string>()
const emergencyVersions = new Map<string, string>()

function writeHeaders(id: string): Record<string, string> {
	const tag = serverTags.get(id)
	return tag ? {'If-Match': tag} : {'If-None-Match': '*'}
}

const draftWrites = new Map<string, Promise<void>>()
// Keep generations only while requests are pending, so a save that clears the
// cache can invalidate an older GET without tracking every previously opened day.
const draftReads = new Map<string, {count: number}>()
function queueDraftWrite(key: string, operation: () => Promise<void>) {
	const previous = draftWrites.get(key) || Promise.resolve()
	const current = previous.catch(() => {}).then(operation)
	draftWrites.set(key, current)
	void current.finally(() => { if (draftWrites.get(key) === current) draftWrites.delete(key) }).catch(() => {})
	return current
}

export type TaskTraceDraftKind = 'progress' | 'outstanding'

type EmergencyDraft<T> = {revision?: string, base?: string, updated: number, value: T}

function localVersion(draft: EmergencyDraft<unknown>) {
	return draft.revision ?? String(draft.updated)
}

function emergencyKey(kind: TaskTraceDraftKind, taskId: number, key: string) {
	return `tasktrace-emergency-draft:${kind}:${taskId}:${key}`
}

function readEmergencyDraft<T>(id: string): EmergencyDraft<T> | null {
	try {
		const value = JSON.parse(localStorage.getItem(id) || 'null')
		return Number.isFinite(value?.updated) && value && 'value' in value ? value as EmergencyDraft<T> : null
	} catch {
		return null
	}
}

function canReplaceEmergency(id: string) {
	const seen = emergencyVersions.get(id)
	try {
		const raw = localStorage.getItem(id)
		if (!raw) return !seen
		// Images make these values large. Only legacy entries need parsing on each edit.
		if (raw.startsWith('{"revision":')) return !!seen && raw.startsWith(`{"revision":"${seen}",`)
	} catch { return true }
	const current = readEmergencyDraft(id)
	return !current || localVersion(current) === seen
}

export function rememberTaskTraceDraft(kind: TaskTraceDraftKind, taskId: number, key: string, value: unknown) {
	const id = emergencyKey(kind, taskId, key)
	if (!canReplaceEmergency(id)) return false
	try {
		const revision = crypto.getRandomValues(new Uint32Array(3)).join('-')
		localStorage.setItem(id, JSON.stringify({revision, base: serverTags.get(id) ?? '', updated: Date.now(), value}))
		emergencyVersions.set(id, revision)
	} catch { /* The regular .cache writer remains available when browser storage is full. */ }
	return true
}

export function forgetRememberedTaskTraceDraft(kind: TaskTraceDraftKind, taskId: number, key: string) {
	const id = emergencyKey(kind, taskId, key)
	draftReads.delete(id)
	if (!canReplaceEmergency(id)) return false
	try {
		localStorage.removeItem(id)
		emergencyVersions.delete(id)
	} catch { /* Ignore unavailable browser storage. */ }
	return true
}

function observeEmergency<T>(id: string, draft: EmergencyDraft<T> | null) {
	if (draft) emergencyVersions.set(id, localVersion(draft))
	else emergencyVersions.delete(id)
}

function path(kind: TaskTraceDraftKind, taskId: number, key: string) {
	return apiV2Url(`tasktrace/drafts/${kind}/${taskId}/${encodeURIComponent(key)}`)
}

export async function readTaskTraceDraft<T>(kind: TaskTraceDraftKind, taskId: number, key: string): Promise<T | null> {
	const id = emergencyKey(kind, taskId, key)
	const generation = draftReads.get(id) ?? {count: 0}
	generation.count++
	draftReads.set(id, generation)
	const hadLocalCopy = !!readEmergencyDraft<T>(id)
	try {
		await draftWrites.get(id)?.catch(() => {})
		const {data, headers} = await withTaskSaveDeadline(signal => AuthenticatedHTTPFactory().get(path(kind, taskId, key), {signal}), 10_000)
		const emergency = readEmergencyDraft<T>(id)
		if (draftReads.get(id) !== generation || (!emergency && hadLocalCopy)) return emergency?.value ?? null
		observeEmergency(id, emergency)
		if (!data?.exists || typeof data.content !== 'string') {
			// A pending edit based on a deleted draft is not a new draft.
			if (emergency?.base) serverTags.set(id, emergency.base)
			else if (!emergency) serverTags.delete(id)
			return emergency?.value ?? null
		}
		if (headers?.etag) serverTags.set(id, headers.etag)
		else serverTags.delete(id)
		const remoteUpdated = Date.parse(data.updated || '')
		if (emergency && (!Number.isFinite(remoteUpdated) || emergency.updated >= remoteUpdated)) {
			// A rejected edit must never silently acquire the other tab's ETag.
			if (headers?.etag && emergency.base !== undefined && emergency.base !== headers.etag && JSON.stringify(emergency.value) !== data.content) {
				if (emergency.base) serverTags.set(id, emergency.base)
				else serverTags.delete(id)
			}
			return emergency.value
		}
		return JSON.parse(data.content) as T
	} catch (error) {
		const status = taskSaveStatus(error)
		if (status === 401 || status === 403 || status === 404 || status === 410) throw error
		const emergency = readEmergencyDraft<T>(id)
		if (draftReads.get(id) === generation) {
			observeEmergency(id, emergency)
			if (emergency?.base && !serverTags.has(id)) serverTags.set(id, emergency.base)
		}
		if (emergency) return emergency.value
		if (hadLocalCopy || draftReads.get(id) !== generation) return null
		throw error
	} finally {
		if (--generation.count === 0 && draftReads.get(id) === generation) draftReads.delete(id)
	}
}

export async function writeTaskTraceDraft(kind: TaskTraceDraftKind, taskId: number, key: string, value: unknown) {
	const id = emergencyKey(kind, taskId, key)
	if (!rememberTaskTraceDraft(kind, taskId, key, value)) throw new Error('其他窗口已更新草稿，请核对后重试。')
	draftReads.delete(id)
	const content = JSON.stringify(value)
	await queueDraftWrite(id, async () => {
		const response = await withTaskSaveDeadline(signal => AuthenticatedHTTPFactory().put(path(kind, taskId, key), {content}, {signal, headers: writeHeaders(id)}), 10_000)
		if (response?.headers?.etag) serverTags.set(id, response.headers.etag)
	})
}

export async function deleteTaskTraceDraft(kind: TaskTraceDraftKind, taskId: number, key: string) {
	const id = emergencyKey(kind, taskId, key)
	if (!forgetRememberedTaskTraceDraft(kind, taskId, key)) return
	await queueDraftWrite(id, async () => {
		await withTaskSaveDeadline(signal => AuthenticatedHTTPFactory().delete(path(kind, taskId, key), {signal, headers: writeHeaders(id)}), 10_000)
		serverTags.delete(id)
	})
}

export function fileAsDataUrl(file: File): Promise<string> {
	return new Promise((resolve, reject) => {
		const reader = new FileReader()
		reader.onload = () => resolve(String(reader.result || ''))
		reader.onerror = () => reject(reader.error || new Error('File read failed'))
		reader.readAsDataURL(file)
	})
}

export async function dataUrlAsFile(value: string, name = 'cached-image.png', type = 'image/png') {
	const blob = await (await fetch(value)).blob()
	return new File([blob], name, {type: blob.type || type})
}
