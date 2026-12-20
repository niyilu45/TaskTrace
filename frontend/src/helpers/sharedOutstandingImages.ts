import {taskAttachmentsDownload, taskAttachmentsList, taskAttachmentsUpload} from '@/client/generated'
import {PROGRESS_IMAGE_PREFIX} from './progressEditorImages'
import {taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from './taskSave'

export type OutstandingImageDraft = {
	file?: File
	preview: string
	attachmentId?: number
	source?: string
	uploadId?: string
	checkUpload?: boolean
}

// Check bytes only on recovery. A name and length alone cannot confirm an
// upload when another client has synchronized a different picture.
async function samePicture(stored: Blob, file: File) {
	if (stored.size !== file.size) return false
	const chunk = 64 * 1024
	for (let i = 0; i < file.size; i += chunk) {
		const [a, b] = await Promise.all([stored.slice(i, i + chunk).arrayBuffer(), file.slice(i, i + chunk).arrayBuffer()])
		const expected = new Uint8Array(b)
		if (!new Uint8Array(a).every((byte, index) => byte === expected[index])) return false
	}
	return true
}

function findUpload(taskId: number, file: File) {
	return withTaskSaveDeadline(async signal => {
		for (let page = 1; ; page++) {
			const {data} = await taskAttachmentsList({path: {task: taskId}, query: {page, per_page: 100}, signal})
			for (const item of data.items || []) {
				if (!item.id || (item.task_id !== undefined && item.task_id !== taskId) ||
					item.file?.name !== file.name || item.file.size !== file.size) continue
				const {data: stored} = await taskAttachmentsDownload({path: {task: taskId, attachment: item.id}, parseAs: 'blob', signal})
				if (!(stored instanceof Blob)) throw new Error('未能读取附件内容，图片已保留，请稍后重试。')
				if (await samePicture(stored, file)) return item.id
			}
			if (!data.items?.length || page >= (data.total_pages || 1)) return
		}
	}, 10_000)
}

async function upload(taskId: number, file: File, picture: OutstandingImageDraft) {
	// A timed-out POST can commit after the immediate receipt check.
	if (picture.checkUpload) {
		const existing = await findUpload(taskId, file)
		if (existing) return existing
	}
	let rejection: string
	try {
		const {data} = await withTaskSaveDeadline(signal => taskAttachmentsUpload({path: {task: taskId}, body: {files: [file]}, signal}))
		const id = data?.success?.[0]?.id
		if (id) return id
		if (!data?.errors?.length) throw new Error('图片上传回复缺少附件编号。')
		rejection = data.errors[0].message || '图片上传失败。'
	} catch (cause) {
		if (taskSaveStatus(cause) && !transientTaskSaveFailure(cause)) throw cause
		picture.checkUpload = true
		const existing = await findUpload(taskId, file).catch(() => undefined)
		if (existing) return existing
		throw cause
	}
	throw new Error(rejection)
}

export async function persistOutstandingImage(taskId: number, picture: OutstandingImageDraft) {
	if (picture.attachmentId || !picture.file) return
	// Pasted pictures often share the same filename and length. Only a
	// per-picture name, carried through the draft cache, identifies this POST.
	picture.uploadId ??= crypto.randomUUID()
	const subtype = picture.file.type.split('/')[1]?.replace(/[^a-z0-9]/gi, '') || 'png'
	const extension = picture.file.name.match(/\.[a-z0-9]{1,8}$/i)?.[0]?.toLowerCase() || `.${subtype}`
	const file = new File([picture.file], `${PROGRESS_IMAGE_PREFIX}${picture.uploadId}${extension}`, {type: picture.file.type})
	const id = await upload(taskId, file, picture)
	picture.attachmentId = id
	picture.source = `/api/v1/tasks/${taskId}/attachments/${id}`
}
