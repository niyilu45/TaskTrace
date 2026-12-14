import {apiV2Url, AuthenticatedHTTPFactory} from '@/helpers/fetcher'
import {withTaskSaveDeadline} from './taskSave'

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

type EmergencyDraft<T> = {updated: number, value: T}

function emergencyKey(kind: TaskTraceDraftKind, taskId: number, key: string) {
	return `tasktrace-emergency-draft:${kind}:${taskId}:${key}`
}

function readEmergencyDraft<T>(kind: TaskTraceDraftKind, taskId: number, key: string): EmergencyDraft<T> | null {
	try {
		const value = JSON.parse(localStorage.getItem(emergencyKey(kind, taskId, key)) || 'null')
		return Number.isFinite(value?.updated) && value && 'value' in value ? value as EmergencyDraft<T> : null
	} catch {
		return null
	}
}

export function rememberTaskTraceDraft(kind: TaskTraceDraftKind, taskId: number, key: string, value: unknown) {
	try {
		localStorage.setItem(emergencyKey(kind, taskId, key), JSON.stringify({updated: Date.now(), value}))
	} catch { /* The regular .cache writer remains available when browser storage is full. */ }
}

export function forgetRememberedTaskTraceDraft(kind: TaskTraceDraftKind, taskId: number, key: string) {
	const id = emergencyKey(kind, taskId, key)
	draftReads.delete(id)
	try { localStorage.removeItem(id) } catch { /* Ignore unavailable browser storage. */ }
}

function path(kind: TaskTraceDraftKind, taskId: number, key: string) {
	return apiV2Url(`tasktrace/drafts/${kind}/${taskId}/${encodeURIComponent(key)}`)
}

export async function readTaskTraceDraft<T>(kind: TaskTraceDraftKind, taskId: number, key: string): Promise<T | null> {
	const id = emergencyKey(kind, taskId, key)
	const generation = draftReads.get(id) ?? {count: 0}
	generation.count++
	draftReads.set(id, generation)
	const hadLocalCopy = !!readEmergencyDraft<T>(kind, taskId, key)
	try {
		await draftWrites.get(id)?.catch(() => {})
		const {data} = await withTaskSaveDeadline(signal => AuthenticatedHTTPFactory().get(path(kind, taskId, key), {signal}), 10_000)
		const emergency = readEmergencyDraft<T>(kind, taskId, key)
		if (draftReads.get(id) !== generation || (!emergency && hadLocalCopy) || !data?.exists || typeof data.content !== 'string') return emergency?.value ?? null
		const remoteUpdated = Date.parse(data.updated || '')
		if (emergency && (!Number.isFinite(remoteUpdated) || emergency.updated >= remoteUpdated)) return emergency.value
		return JSON.parse(data.content) as T
	} catch (error) {
		const emergency = readEmergencyDraft<T>(kind, taskId, key)
		if (emergency) return emergency.value
		if (hadLocalCopy || draftReads.get(id) !== generation) return null
		throw error
	} finally {
		if (--generation.count === 0 && draftReads.get(id) === generation) draftReads.delete(id)
	}
}

export async function writeTaskTraceDraft(kind: TaskTraceDraftKind, taskId: number, key: string, value: unknown) {
	rememberTaskTraceDraft(kind, taskId, key, value)
	const content = JSON.stringify(value)
	await queueDraftWrite(emergencyKey(kind, taskId, key), async () => {
		await withTaskSaveDeadline(signal => AuthenticatedHTTPFactory().put(path(kind, taskId, key), {content}, {signal}), 10_000)
	})
}

export async function deleteTaskTraceDraft(kind: TaskTraceDraftKind, taskId: number, key: string) {
	forgetRememberedTaskTraceDraft(kind, taskId, key)
	await queueDraftWrite(emergencyKey(kind, taskId, key), async () => {
		await withTaskSaveDeadline(signal => AuthenticatedHTTPFactory().delete(path(kind, taskId, key), {signal}), 10_000)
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
