import AttachmentModel from '@/models/attachment'
import type {IAttachment} from '@/modelTypes/IAttachment'

import AttachmentService, {type PREVIEW_SIZE} from '@/services/attachment'

const blobService = new AttachmentService()
const blobUrlCache = new Map<string, string>()
const pendingBlobRequests = new Map<string, Promise<string>>()

/**
 * Blob urls are shared between every consumer, so callers must not revoke them.
 * Use clearAttachmentBlobCache() instead.
 */
export function fetchAttachmentBlobUrl(attachment: Pick<IAttachment, 'id' | 'taskId'>, size?: PREVIEW_SIZE): Promise<string> {
	const key = `${attachment.taskId}-${attachment.id}-${size ?? ''}`

	const cached = blobUrlCache.get(key)
	if (cached !== undefined) {
		return Promise.resolve(cached)
	}

	const pending = pendingBlobRequests.get(key)
	if (pending !== undefined) {
		return pending
	}

	const request: Promise<string> = blobService.getBlobUrl(attachment, size)
		.then(url => {
			if (pendingBlobRequests.get(key) !== request) {
				window.URL.revokeObjectURL(url)
				throw new DOMException('Attachment preview invalidated', 'AbortError')
			}
			blobUrlCache.set(key, url)
			return url
		})
		.finally(() => {
			// An earlier response cannot release a new request for the same image.
			if (pendingBlobRequests.get(key) === request) pendingBlobRequests.delete(key)
		})

	pendingBlobRequests.set(key, request)
	return request
}

export function clearAttachmentBlobCache(taskIds?: ReadonlySet<number>) {
	const included = (key: string) => !taskIds || taskIds.has(Number(key.slice(0, key.indexOf('-'))))
	for (const [key, url] of blobUrlCache) {
		if (!included(key)) continue
		window.URL.revokeObjectURL(url)
		blobUrlCache.delete(key)
	}
	for (const key of pendingBlobRequests.keys()) {
		if (included(key)) pendingBlobRequests.delete(key)
	}
}

export async function uploadFile(taskId: number, file: File, onSuccess?: (url: string) => void): Promise<IAttachment[]> {
	const attachmentService = new AttachmentService()
	const files = [file]

	return await uploadFiles(attachmentService, taskId, files, onSuccess)
}

export async function uploadFiles(
	attachmentService: AttachmentService,
	taskId: number,
	files: File[] | FileList,
	onSuccess?: (attachmentUrl: string) => void,
): Promise<IAttachment[]> {
	const attachmentModel = new AttachmentModel({taskId})
	const response = await attachmentService.create(attachmentModel, files)
	console.debug(`Uploaded attachments for task ${taskId}, response was`, response)

	const uploaded: IAttachment[] = []
	response.success?.map((attachment: IAttachment) => {
		uploaded.push(attachment)
		onSuccess?.(generateAttachmentUrl(taskId, attachment.id))
	})

	if (response.errors !== null) {
		const messages = response.errors.map((e: {message: string}) => e.message)
		throw new Error(messages.join('\n'))
	}

	return uploaded
}

/**
 * Uploads report each finished file through a callback rather than their return
 * value, so the urls have to be collected there. The rejection still has to be
 * forwarded, else a failed upload leaves a dangling rejected promise behind.
 */
export function uploadFilesForEditor(
	upload: (file: File, onSuccess: (attachmentUrl: string) => void) => Promise<unknown>,
	files: File[] | FileList,
): Promise<string[]> {
	return Promise.all(Array.from(files).map(file => new Promise<string>((resolve, reject) => {
		upload(file, resolve).catch(reject)
	})))
}

export function generateAttachmentUrl(taskId: number, attachmentId: number) {
	return `${window.API_URL}/tasks/${taskId}/attachments/${attachmentId}`
}
