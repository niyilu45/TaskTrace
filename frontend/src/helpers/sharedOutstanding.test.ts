import {describe, it, expect, vi} from 'vitest'
vi.mock('@/client/generated', () => ({}))
import {sharedOutstanding, outstandingHtml, numberOutstandingItems, hasOutstandingNote, outstandingDisplayHtml} from './sharedOutstanding'
import {isOutstandingActivity, isOutstandingComment} from './tasktraceCommentTypes'

describe('outstanding activity snapshots', () => {
	const activity = '<p data-tasktrace-comment-type="item-activity" data-item-id="one">修改遗留事项</p>'
	const snapshot = (content: string) => `<section data-tasktrace-review-change="1" hidden><div data-review-field="after">${content}</div></section>`
	const list = {id: 4, comment: '<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="one">原文</li></ul>'}

	it.each([
		'<aside data-tasktrace-outstanding-note="true" hidden>备注</aside>',
		'<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="copy">副本</li></ul>',
		'<h3 data-tasktrace-comment-type="outstanding">标题</h3>',
	])('ignores checklist markers in a newer review snapshot containing %s', content => {
		const comment = activity + snapshot(content)
		expect(sharedOutstanding([list, {id: 5, comment}])).toMatchObject({id: 4, items: [{id: 'one', html: '原文'}]})
		expect(isOutstandingActivity(comment)).toBe(true)
		expect(isOutstandingComment(snapshot(content))).toBe(false)
	})

	it('gives a body-level activity precedence even when snapshot markup is missing', () => {
		const wrapped = `<div>${activity}</div>${list.comment}`
		expect(isOutstandingActivity(wrapped)).toBe(true)
		expect(isOutstandingComment(wrapped)).toBe(false)
		expect(isOutstandingComment(activity + list.comment)).toBe(false)
		expect(isOutstandingActivity(snapshot(activity))).toBe(false)
	})

	it('recognizes real lists containing pasted activities, including older lists without a heading', () => {
		const note = `<aside data-tasktrace-outstanding-note="true" hidden>${activity}</aside>`
		for (const comment of [
			list.comment.replace('原文', activity),
			list.comment + activity,
			`<ul><li data-id="one">原文${note}</li></ul>`,
		]) {
			expect(isOutstandingActivity(comment)).toBe(false)
			expect(isOutstandingComment(comment)).toBe(true)
		}
	})
})

describe('shared outstanding', () => {
	it('marks meaningful notes including images, but excludes empty editor placeholders', () => {
		for (const note of [undefined, '', ' \n ', '<p><br></p>', '<p>&nbsp;\u200b</p>', '<!-- comment -->', '<style>p { color: red; }</style>']) {
			expect(hasOutstandingNote(note)).toBe(false)
			expect(outstandingDisplayHtml({id: 'item', html: '<p>正文</p>', note})).toBe('<p>正文</p>')
		}
		for (const note of ['<p>文字备注</p>', '<img src="/api/v1/tasks/1/attachments/2">', '<a href="/api/v1/tasks/1/attachments/3">附件</a>']) {
			const item = {id: 'item', html: '<p>事项正文</p>', note}
			const original = {...item}
			const display = new DOMParser().parseFromString(outstandingDisplayHtml(item), 'text/html')
			expect(display.body.textContent).toBe('(注) 事项正文')
			expect(display.querySelectorAll('.outstanding-note-indicator')).toHaveLength(1)
			expect(item).toEqual(original)
		}
		const textFirst = outstandingDisplayHtml({id: 'legacy', html: '旧正文<p>第二段</p>', note: '备注'})
		expect(new DOMParser().parseFromString(textFirst, 'text/html').body.textContent).toBe('(注) 旧正文第二段')
	})
	it('numbers unfinished items before completed items without rewriting saved order', () => {
		const items = [
			{id: 'done-first', html: 'Done', done: true},
			{id: 'pending-one', html: 'One'},
			{id: 'done-middle', html: 'Done too', done: true},
			{id: 'pending-two', html: 'Two', done: false},
		]
		const before = structuredClone(items)
		expect(numberOutstandingItems(items).map(({item, number}) => [item.id, number])).toEqual([
			['pending-one', 1], ['pending-two', 2], ['done-first', 3], ['done-middle', 4],
		])
		expect(items).toEqual(before)
		items[0].done = false
		expect(numberOutstandingItems(items).map(({item, number}) => [item.id, number])).toEqual([
			['done-first', 1], ['pending-one', 2], ['pending-two', 3], ['done-middle', 4],
		])
		expect(numberOutstandingItems([])).toEqual([])
		expect(numberOutstandingItems(items.filter(item => item.done)).map(entry => entry.number)).toEqual([1])
	})
	it('assigns the same unique IDs as sync before the first save of a legacy list', () => {
		const comment = '<h3>TaskTrace 遗留事项清单</h3><ul>' +
			'<li data-progress="40">Unnamed</li><li data-id="item-0">Named</li><li data-id="item-0-1">Reserved</li>' +
			'<li data-id="">Empty</li><li data-id="item-0">Duplicate<aside data-tasktrace-outstanding-note="true" hidden>' +
			'<ul><li data-id="item-4">Nested</li></ul></aside></li></ul>'
		const {items} = sharedOutstanding([{id: 4, comment}])
		expect(items.map(item => item.id)).toEqual(['item-0-2', 'item-0', 'item-0-1', 'item-3', 'item-4'])
		expect(items[0].completion).toBe(40)
		expect(items[4].note).toContain('Nested')
		expect(items.filter(item => item.id === 'item-0').map(item => item.html)).toEqual(['Named'])
	})

	it('recognizes the stable type marker when an editor rewrites the heading', () => {
		const marked = {id: 4, comment: '<h3 data-tasktrace-comment-type="outstanding">已改写标题</h3><ul><li data-id="a"><p>事项</p><aside data-tasktrace-outstanding-note="true" hidden><p>备注</p></aside></li></ul>'}
		expect(sharedOutstanding([marked]).items).toEqual([{id: 'a', html: '<p>事项</p>', note: '<p>备注</p>', done: false, priority: 7, completion: 0, completedAt: undefined, reminderAt: undefined}])
	})

	it('uses the shared list regardless of progress dates and retains empty lists', () => {
		const old = {id: 1, comment: '<h3>每日进展 · 2026-09-20</h3><p>x</p><p><strong>遗留问题 / 下一步</strong></p><p>legacy</p>'}
		const shared = {id: 2, comment: '<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="a">one</li><li data-id="b">two</li></ul>'}
		expect(sharedOutstanding([old, shared]).items.map(item => item.id)).toEqual(['a', 'b'])
		expect(outstandingHtml([old, shared])).not.toContain('legacy')
		expect(sharedOutstanding([old, {...shared, comment: '<h3>TaskTrace 遗留事项清单</h3><ul></ul>'}]).items).toEqual([])
	})

	it('parses completion metadata and numbers only unfinished items in display html', () => {
		const shared = {id: 2, comment: '<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="a" data-done="false" data-priority="4">one</li><li data-id="b" data-done="true" data-priority="2" data-completed-at="2026-09-18T08:00:00.000Z">two</li></ul>'}
		const result = sharedOutstanding([shared]).items
		expect(result).toEqual([
			{id: 'a', html: 'one', done: false, priority: 4, completion: 0, completedAt: undefined, reminderAt: undefined},
			{id: 'b', html: 'two', done: true, priority: 2, completion: 0, completedAt: '2026-09-18T08:00:00.000Z', reminderAt: undefined},
		])
		expect(outstandingHtml([shared])).toBe('<ol><li><span>[P4] · 0%</span> one</li></ol>')
	})

	it('restores legacy item state by field group and respects explicit resets on the row', () => {
		const completed = '2026-09-18T08:00:00Z'
		const reminder = '2026-09-19T09:00:00Z'
		const state = `<span data-tasktrace-outstanding-state="true" hidden data-done="true" data-completed-at="${completed}" data-progress="40" data-reminder="${reminder}" data-reminder-repeat="weekly"></span>`
		const read = (attrs: string, marker = state) => sharedOutstanding([{id: 2, comment: `<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="a" ${attrs}>${marker}<p>事项</p></li></ul>`}]).items[0]
		const restored = {id: 'a', html: '<p>事项</p>', priority: 7, done: true, completedAt: completed, completion: 40, reminderAt: reminder, repeatRule: 'weekly'}
		expect(read('data-priority="2"')).toEqual({...restored, priority: 2})
		expect(read('data-progress="0"')).toEqual({...restored, completion: 0})
		expect(read('data-done="false"')).toEqual({...restored, done: false, completedAt: undefined})
		expect(read('data-completed-at=""')).toEqual({...restored, completedAt: undefined})
		expect(read('data-done="true"')).toEqual({...restored, completedAt: undefined})
		expect(read(`data-completed-at="${reminder}"`)).toEqual({...restored, completedAt: reminder})
		expect(read(`data-completed-at="${reminder}"`, '')).toMatchObject({done: false, completedAt: undefined})
		expect(read(`data-reminder="${completed}"`)).toEqual({...restored, reminderAt: completed, repeatRule: undefined})
		for (const cleared of ['data-reminder=""', 'data-reminder-repeat=""']) {
			expect(read(cleared)).toEqual({...restored, reminderAt: undefined, repeatRule: undefined})
		}
	})

	it('uses the last direct state span without interpreting nested content or note markup', () => {
		const first = '<span data-tasktrace-outstanding-state="true" data-done="true"></span>'
		const last = '<span data-tasktrace-outstanding-state="true" data-progress="30"></span>'
		const body = `<p>正文${first}</p><span data-tasktrace-outstanding-state="false">普通文本</span>`
		const note = `<ul><li data-id="nested">${first}备注</li></ul>`
		const comment = `<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="a">${first}${body}${last}<aside data-tasktrace-outstanding-note="true" hidden>${note}</aside></li></ul>`
		expect(sharedOutstanding([{id: 2, comment}]).items).toMatchObject([{id: 'a', html: body, note, done: false, completion: 30}])
	})

	it('keeps a nested bullet’s note in its original row', () => {
		const body = '父项<ul><li>子项<aside data-tasktrace-outstanding-note="true">子备注</aside></li></ul>'
		const comment = `<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="a">${body}<aside data-tasktrace-outstanding-note="true">父备注</aside></li></ul>`
		expect(sharedOutstanding([{id: 3, comment}]).items).toMatchObject([{id: 'a', html: body, note: '父备注'}])
	})

	it('collects sibling notes in order without extracting a nested note twice', () => {
		const first = '<p>第一段</p><aside data-tasktrace-outstanding-note="true">嵌套</aside>'
		const second = '<p>第二段</p>'
		const body = `<div>正文<aside data-tasktrace-outstanding-note="true">${first}</aside></div><aside data-tasktrace-outstanding-note="true">${second}</aside>`
		const comment = `<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="a">${body}</li></ul>`
		expect(sharedOutstanding([{id: 3, comment}]).items).toMatchObject([{id: 'a', html: '<div>正文</div>', note: first + second}])
	})

	it('imports the latest legacy list as individual unfinished items', () => {
		expect(sharedOutstanding([{id: 1, comment: '<h3>每日进展 · 2026-09-20</h3><p>x</p><p><strong>遗留问题 / 下一步</strong></p><p>one<br>two</p>'}]).items.map(item => item.html)).toEqual(['one', 'two'])
	})

	it('keeps rich notes separate from list content', () => {
		const shared = {id: 3, comment: '<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="a"><p>事项正文</p><aside data-tasktrace-outstanding-note="true" hidden><p>内部备注</p><ul><li>备注列表</li></ul><p><img src="/api/v1/tasks/42/attachments/8"></p></aside></li></ul>'}
		const parsed = sharedOutstanding([shared]).items
		expect(parsed).toHaveLength(1)
		const item = parsed[0]
		expect(item.html).toBe('<p>事项正文</p>')
		expect(item.note).toContain('内部备注')
		expect(item.note).toContain('attachments/8')
		const display = new DOMParser().parseFromString(outstandingHtml([shared]), 'text/html')
		expect(display.querySelector('.outstanding-note-indicator')?.textContent).toBe('(注) ')
		expect(display.body.textContent).not.toContain('内部备注')
		expect(item.html).toBe('<p>事项正文</p>')
	})

	it('uses the configured product default when older collaborative markup has no priority', () => {
		const shared = {id: 7, comment: '<h3>TaskTrace 遗留事项清单</h3><ul><li data-id="a">事项</li></ul>'}
		expect(sharedOutstanding([shared]).items[0].priority).toBe(7)
	})
})
