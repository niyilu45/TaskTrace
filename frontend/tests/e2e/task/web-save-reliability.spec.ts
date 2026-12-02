import {test, expect} from '../../support/fixtures'
import {ProjectFactory} from '../../factories/project'
import {TaskFactory} from '../../factories/task'

test.beforeEach(async () => {
	await ProjectFactory.create(1)
	await TaskFactory.create(1, {id: 1, title: '网页保存可靠性验证'})
})

test('a committed progress write with a lost reply is acknowledged exactly once', async ({authenticatedPage: page, apiContext, userToken}) => {
	let writes = 0
	await page.route('**/api/v2/tasks/1/comments', async route => {
		if (route.request().method() !== 'POST') return route.continue()
		writes++
		if (writes === 1) {
			const saved = await route.fetch()
			expect(saved.status()).toBe(201)
			return route.abort('failed')
		}
		return route.continue()
	})
	await page.goto('/tasks/1')
	const progress = page.locator('.daily-progress')
	const editor = progress.locator('.daily-progress__editor .tiptap.ProseMirror')
	await expect(editor).toHaveAttribute('contenteditable', 'true')
	await editor.fill('写入成功但回复丢失，不能重复添加')
	await progress.getByRole('button', {name: '保存进展', exact: true}).click()
	await expect(progress.locator('.daily-progress-actions [role=status]')).toContainText('已正式保存')
	expect(writes).toBe(1)
	const api = (process.env.API_URL || '').replace(/\/api\/v1\/?$/, '/api/v2')
	const response = await apiContext.get(api + '/tasks/1/comments?per_page=100', {headers: {Authorization: 'Bearer ' + userToken}})
	expect(response.ok()).toBe(true)
	const saved = await response.json()
	expect(saved.items.filter((item: {comment: string}) => item.comment.includes('写入成功但回复丢失'))).toHaveLength(1)
	await page.reload()
	await expect(editor).toContainText('写入成功但回复丢失')
})

test('typing while saving stays dirty and comment-refresh errors do not invalidate the saved progress', async ({authenticatedPage: page}) => {
	let release!: () => void
	let committed = false, failComments = false
	const reply = new Promise<void>(resolve => {release = resolve})
	const errors: string[] = []
	page.on('pageerror', error => errors.push(error.message))
	await page.route('**/tasks/1/comments*', async route => {
		if (route.request().method() === 'POST' && route.request().url().includes('/api/v2/')) {
			const response = await route.fetch()
			committed = true
			await reply
			failComments = true
			return route.fulfill({response})
		}
		if (failComments && route.request().method() === 'GET') return route.fulfill({status: 503, json: {detail: 'fixture: history refresh unavailable'}})
		return route.continue()
	})
	await page.goto('/tasks/1')
	const progress = page.locator('.daily-progress')
	const editor = progress.locator('.daily-progress__editor .tiptap.ProseMirror')
	await expect(editor).toHaveAttribute('contenteditable', 'true')
	await editor.fill('第一次提交的内容')
	await progress.getByRole('button', {name: '保存进展', exact: true}).click()
	await expect.poll(() => committed).toBe(true)
	await editor.fill('保存等待期间继续输入的新草稿')
	release()
	await expect(progress.locator('.daily-progress-actions [role=status]')).toContainText('仍有新修改尚未保存')
	await expect(editor).toContainText('保存等待期间继续输入的新草稿')
	await expect(page.locator('.comments-container > .notification.is-warning')).toContainText('进展已保存，评论列表暂时未刷新')
	expect(errors).toEqual([])
	await page.screenshot({path: test.info().outputPath('saved-progress-draft-retained.png'), fullPage: true})
})
