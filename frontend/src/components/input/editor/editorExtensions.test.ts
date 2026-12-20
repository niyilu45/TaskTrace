import {describe, it, expect, afterEach, beforeEach, vi} from 'vitest'
import {createPinia, setActivePinia} from 'pinia'
import {nextTick, ref} from 'vue'
import {Editor} from '@tiptap/core'
import {createEditorExtensions, type EditorExtensionDeps} from './editorExtensions'
import {clearAttachmentBlobCache} from '@/helpers/attachments'
import {stripEditorUploadPlaceholders} from '@/helpers/editorUploadPlaceholder'

const {getBlobUrl} = vi.hoisted(() => ({getBlobUrl: vi.fn(async () => 'blob:real-attachment')}))

vi.mock('@/services/attachment', async importOriginal => ({
	...await importOriginal<typeof import('@/services/attachment')>(),
	default: class {
		getBlobUrl = getBlobUrl
	},
}))

const API_URL = 'http://localhost:3456/api/v1'
window.API_URL = API_URL

const ATTACHMENT_URL = `${API_URL}/tasks/5/attachments/9`

function createEditor(content: string, allowBase64Images = false) {
	const holder = document.createElement('div')
	document.body.appendChild(holder)

	const deps: EditorExtensionDeps = {
		t: key => key,
		isEditing: ref(true),
		isEditEnabled: () => true,
		placeholder: '',
		contentHasChanged: ref(false),
		bubbleSave: () => {},
		getEditor: () => editor,
		uploadCallback: undefined,
		uploadAndInsertFiles: () => {},
		allowBase64Images,
	}

	const editor = new Editor({
		element: holder,
		extensions: createEditorExtensions(deps),
		content,
	})

	return {editor, holder}
}

async function settle() {
	await nextTick()
	await new Promise(resolve => setTimeout(resolve, 0))
	await nextTick()
}

beforeEach(() => {
	setActivePinia(createPinia())
	clearAttachmentBlobCache()
	getBlobUrl.mockClear()
})

afterEach(() => {
	document.body.innerHTML = ''
})

describe('CustomImage attachment id', () => {
	it('preserves a retry key only in staged image drafts', () => {
		const key = '1a60da98-bb74-40c6-ae4e-9cc37c450604'
		const attr = `data-tasktrace-upload="${key}"`
		const {editor} = createEditor(`<img src="data:image/png;base64,AQID" ${attr}><p>text</p>`, true)
		editor.commands.insertContentAt(editor.state.doc.content.size - 1, 'more text')
		expect(editor.getHTML()).toContain(attr)
		editor.commands.setContent(`<img src="${ATTACHMENT_URL}" ${attr}>`)
		expect(editor.getHTML()).not.toContain('data-tasktrace-upload')
	})

	it('round trips staged progress images only when base64 images are enabled', () => {
		const staged = 'data:image/png;base64,AQID'
		const progress = createEditor(`<p>已有文字</p><img src="${staged}"><p>后续文字</p>`, true)
		expect(progress.editor.getHTML()).toContain(`<img src="${staged}">`)
		expect(progress.editor.view.dom.querySelectorAll('img')).toHaveLength(1)

		const regular = createEditor(`<p>普通描述</p><img src="${staged}">`)
		expect(regular.editor.view.dom.querySelectorAll('img')).toHaveLength(0)
	})

	it.each([
		['an empty progress editor', '<p></p>'],
		['progress text already present', '<p>已有文字</p>'],
	])('keeps a pasted image with %s and removes the upload placeholder', (_label, content) => {
		const staged = 'data:image/png;base64,AQID'
		const {editor} = createEditor(content, true)
		if (editor.isEmpty) editor.chain().insertContent('<p>UPLOAD_PLACEHOLDER</p>').run()
		editor.chain().setImage({src: staged}).run()

		const html = stripEditorUploadPlaceholders(editor.getHTML())
		editor.commands.setContent(html)

		expect(editor.getHTML()).not.toContain('UPLOAD_PLACEHOLDER')
		expect(editor.getHTML()).toContain(`<img src="${staged}">`)
		expect(editor.view.dom.querySelectorAll('img')).toHaveLength(1)
		if (content.includes('已有文字')) expect(editor.getHTML()).toContain('已有文字')
	})

	it('resolves the blob url for a freshly inserted image', async () => {
		const {editor} = createEditor('<p>hi</p>')

		editor.chain().setImage({src: ATTACHMENT_URL}).run()
		await settle()

		const img = editor.view.dom.querySelector('img')!
		expect(img.getAttribute('data-src')).toBe(ATTACHMENT_URL)
		expect(img.id).toBe('tiptap-image-5-9')
		expect(img.src).toBe('blob:real-attachment')
	})

	it('resolves the blob url for a reloaded stored description', async () => {
		const stored = `<p><img src="#" data-src="${ATTACHMENT_URL}" id="tiptap-image-5-9"></p>`
		const {editor} = createEditor(stored)
		await settle()

		const img = editor.view.dom.querySelector('img')!
		expect(img.id).toBe('tiptap-image-5-9')
		expect(img.src).toBe('blob:real-attachment')
	})

	it('resolves the blob url for a legacy stored description without data-src', async () => {
		const {editor} = createEditor(`<p><img src="${ATTACHMENT_URL}"></p>`)
		await settle()

		const img = editor.view.dom.querySelector('img')!
		expect(img.id).toBe('tiptap-image-5-9')
		expect(img.src).toBe('blob:real-attachment')
	})

	it('does not let a planted id hijack another image\'s blob url', async () => {
		const stored = '<p><img src="https://attacker.example/x.png" id="tiptap-image-5-9">' +
			`<img src="#" data-src="${ATTACHMENT_URL}" id="tiptap-image-5-9"></p>`
		const {editor} = createEditor(stored)
		await settle()

		const [planted, real] = Array.from(editor.view.dom.querySelectorAll('img'))
		expect(planted.id).toBe('')
		expect(planted.src).toBe('https://attacker.example/x.png')
		expect(real.src).toBe('blob:real-attachment')
	})

	it('fetches the attachment once for two editors showing the same image', async () => {
		const stored = `<p><img src="#" data-src="${ATTACHMENT_URL}" id="tiptap-image-5-9"></p>`
		const first = createEditor(stored)
		const second = createEditor(stored)
		await settle()

		expect(first.editor.view.dom.querySelector('img')!.src).toBe('blob:real-attachment')
		expect(second.editor.view.dom.querySelector('img')!.src).toBe('blob:real-attachment')
		expect(getBlobUrl).toHaveBeenCalledTimes(1)
	})

	it('round trips the rendered html', async () => {
		const {editor} = createEditor(`<p><img src="${ATTACHMENT_URL}"></p>`)
		await settle()

		const html = editor.getHTML()
		expect(html).toContain(`data-src="${ATTACHMENT_URL}"`)
		expect(html).toContain('id="tiptap-image-5-9"')

		const reloaded = createEditor(html)
		await settle()
		expect(reloaded.editor.view.dom.querySelector('img')!.src).toBe('blob:real-attachment')
	})
})
