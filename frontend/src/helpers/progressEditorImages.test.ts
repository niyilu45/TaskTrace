import {beforeEach, describe, expect, it, vi} from 'vitest'
import {taskAttachmentsUpload} from '@/client/generated'
import {countProgressImages, isProgressImageAttachment, persistProgressImages, PROGRESS_IMAGE_PREFIX} from './progressEditorImages'

vi.mock('@/client/generated', () => ({taskAttachmentsUpload: vi.fn()}))
vi.mock('@/helpers/tasktraceDraftCache', () => ({
	fileAsDataUrl: vi.fn(),
	dataUrlAsFile: vi.fn(async () => new File([new Uint8Array([1, 2, 3])], 'clipboard.png', {type: 'image/png'})),
}))

beforeEach(() => vi.clearAllMocks())

describe('progress editor images', () => {
	it('counts inline images and keeps existing progress images in their text position', async () => {
		const html = '<p>before</p><img data-src="/api/v1/tasks/8/attachments/4" src="#"><p>after</p>'
		expect(countProgressImages(html)).toBe(1)
		expect(await persistProgressImages(html, 8)).toBe('<p>before</p><img src="/api/v1/tasks/8/attachments/4"><p>after</p>')
		expect(taskAttachmentsUpload).not.toHaveBeenCalled()
	})

	it('normalizes a same-server absolute attachment url instead of dropping it', async () => {
		const previousApiUrl = window.API_URL
		window.API_URL = `${window.location.origin}/api/v1`
		try {
			expect(await persistProgressImages(`<img src="${window.location.origin}/api/v2/tasks/8/attachments/4">`, 8)).toBe('<img src="/api/v1/tasks/8/attachments/4">')
		} finally {
			window.API_URL = previousApiUrl
		}
	})

	it('uploads staged data images with the progress-only filename prefix', async () => {
		vi.mocked(taskAttachmentsUpload).mockResolvedValue({data: {success: [{id: 44}], errors: []}} as never)
		const html = await persistProgressImages('<p>text</p><img src="data:image/png;base64,AQID"><p>end</p>', 8)
		expect(html).toBe('<p>text</p><img src="/api/v1/tasks/8/attachments/44"><p>end</p>')
		const file = vi.mocked(taskAttachmentsUpload).mock.calls[0][0].body.files[0] as File
		expect(file.name.startsWith(PROGRESS_IMAGE_PREFIX)).toBe(true)
		expect(isProgressImageAttachment({file: {name: file.name}} as never)).toBe(true)
		expect(isProgressImageAttachment({file: {name: 'report.png'}} as never)).toBe(false)
	})

	it('retries an explicitly rejected attachment once during the same progress save', async () => {
		vi.mocked(taskAttachmentsUpload).mockRejectedValueOnce({status: 503, detail: 'The database is busy.'})
			.mockResolvedValueOnce({data: {success: [{id: 46}]}} as never)
		const html = await persistProgressImages('<img src="data:image/png;base64,AQID">', 8)
		expect(html).toBe('<img src="/api/v1/tasks/8/attachments/46">')
		expect(taskAttachmentsUpload).toHaveBeenCalledTimes(2)
		const requests = vi.mocked(taskAttachmentsUpload).mock.calls
		expect(requests[0][0].body.files[0]).toBe(requests[1][0].body.files[0])
	})

	it('classifies only generated legacy outstanding image names as inline media', () => {
		for (const name of [
			'outstanding-0123456789abcdef0123456789abcdef.png',
			'OUTSTANDING-0123456789ABCDEF0123456789ABCDEF.PNG',
		]) expect(isProgressImageAttachment({file: {name}} as never)).toBe(true)
		for (const name of [
			'outstanding-report.png',
			'outstanding-0123456789abcdef0123456789abcde.png',
			'outstanding-0123456789abcdef0123456789abcdefg.png',
			'outstanding-0123456789abcdef0123456789abcdef.jpg',
			'outstanding-0123456789abcdef0123456789abcdef.png.backup',
		]) expect(isProgressImageAttachment({file: {name}} as never)).toBe(false)
	})

	it('persists pasted files as attachment links while keeping images inline', async () => {
		vi.mocked(taskAttachmentsUpload).mockResolvedValueOnce({data: {success: [{id: 45}], errors: []}} as never)
		const html = await persistProgressImages('<p>前<a download="报告.txt" href="data:application/octet-stream;base64,AQID">报告.txt</a>后</p>', 8)
		expect(html).toBe('<p>前<a download="报告.txt" href="/api/v1/tasks/8/attachments/45">报告.txt</a>后</p>')
		expect(countProgressImages(html)).toBe(0)
		expect(taskAttachmentsUpload).toHaveBeenCalledOnce()
	})

})

it('reuses completed uploads after a later image fails', async () => {
	const upload = vi.mocked(taskAttachmentsUpload)
	upload.mockReset().mockResolvedValueOnce({data: {success: [{id: 51}]}} as never).mockRejectedValueOnce(new Error('second upload failed'))
	let draft = '<p>start</p><img src="data:image/png;base64,AQID"><p>middle</p><img src="data:image/png;base64,BAUG"><p>end</p>'
	await expect(persistProgressImages(draft, 8, html => {draft = html})).rejects.toThrow('second upload failed')
	expect(draft).toContain('/api/v1/tasks/8/attachments/51')
	expect(draft).toContain('data:image/png;base64,BAUG')
	upload.mockResolvedValueOnce({data: {success: [{id: 52}]}} as never)
	const saved = await persistProgressImages(draft, 8)
	expect(upload).toHaveBeenCalledTimes(3)
	expect(saved).toContain('/api/v1/tasks/8/attachments/51')
	expect(saved).toContain('/api/v1/tasks/8/attachments/52')
	expect(saved).toContain('<p>middle</p>')
})
it('keeps the upload identity in the draft after a lost reply but never publishes it', async () => {
	const upload = vi.mocked(taskAttachmentsUpload)
	upload.mockReset().mockRejectedValueOnce(new TypeError('Failed to fetch')).mockResolvedValueOnce({data: {success: [{id: 55}]}} as never)
	let draft = '<p>before</p><img src="data:image/png;base64,AQID"><p>after</p>'
	await expect(persistProgressImages(draft, 8, html => {draft = html})).rejects.toThrow('Failed to fetch')
	const first = upload.mock.calls[0][0].body.files[0] as File
	expect(draft).toContain('data:image/png;base64,AQID')
	const result = await persistProgressImages(draft.replace('after', 'edited'), 8)
	const retry = upload.mock.calls[1][0].body.files[0] as File
	expect(retry.name).toBe(first.name)
	expect(result).toBe('<p>before</p><img src="/api/v1/tasks/8/attachments/55"><p>edited</p>')
})

it('uploads repeated staged image data only once', async () => {
	vi.mocked(taskAttachmentsUpload).mockReset().mockResolvedValue({data: {success: [{id: 53}]}} as never)
	await persistProgressImages('<img src="data:image/png;base64,AQID"><p>text</p><img src="data:image/png;base64,AQID">', 8)
	expect(taskAttachmentsUpload).toHaveBeenCalledOnce()
})
