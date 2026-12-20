import {describe, expect, it} from 'vitest'
import {changedText, conflictChoices, conflictDetails, conflictReview, conflictVersions} from './teamConflictDiff'

describe('team conflict differences', () => {
	it('separates an outstanding note, completion and reminder from the title', () => {
		const details = conflictDetails('outstanding:item', '<span data-tasktrace-outstanding-state="true" data-done="true" data-reminder="2026-10-12T09:00:00Z" hidden></span><p>处理问题</p><aside data-tasktrace-outstanding-note hidden><p>原因</p><p>下一步</p><img src="/api/v1/tasks/1/attachments/2"></aside>')
		expect(details.find(item => item.key === 'content')?.text).toBe('处理问题')
		expect(details.find(item => item.key === 'note')?.text).toBe('原因\n下一步')
		expect(details.find(item => item.key === 'note')?.images).toContain('/attachments/2')
		expect(details.find(item => item.key === 'done')?.text).toBe('已完成')
		expect(details.find(item => item.key === 'reminder')?.text).not.toBe('未设置')
	})
	it('shows when each completion happened, down to the original fraction of a second', () => {
		function status(time: string, done = true) {
			const value = `<span data-tasktrace-outstanding-state="true" data-done="${done}" data-completed-at="${time}" hidden></span>核对`
			return conflictDetails('outstanding:item', value).find(item => item.key === 'done')?.text
		}
		const first = status('2026-12-18T07:00:00.1234567Z')
		expect(first).toContain('已完成（')
		expect(first).toContain('.1234567')
		expect(status('2026-12-18T15:00:00.123456700+08:00')).toBe(first)
		expect(status('2026-12-18T07:00:00.1234568Z')).not.toBe(first)
		expect(status('invalid')).toBe('已完成')
		expect(status('2026-12-18T07:00:00Z', false)).toBe('未完成')
	})
	it('distinguishes deletion from an empty description', () => {
		expect(conflictDetails('outstanding:one', '')[0].text).toContain('不保留')
		expect(conflictDetails('description', '')[0].text).toBe('无')
	})
	it('marks changed text without damaging line breaks or emoji', () => {
		const diff = changedText('第一行\n等待😀确认', '第一行\n已经😀确认')
		expect(diff).toContainEqual({text: '已经', changed: true})
		expect(diff.map(part => part.text).join('')).toBe('第一行\n已经😀确认')
	})
	it('identifies different images even if their counts are equal', () => {
		const before = conflictDetails('description', '<img src="/api/v1/tasks/1/attachments/2">')[0]
		const after = conflictDetails('description', '<img src="/api/v1/tasks/1/attachments/3">')[0]
		expect(before.comparison).not.toBe(after.comparison)
	})
	it('shows the weekly rule when the next occurrence is unchanged', () => {
		function details(day: number) {
			const rule = JSON.stringify({weekdays: [1, day], startDate: '2026-10-12', endDate: '2026-10-31', time: '09:00', times: {[day]: '15:30'}})
			return conflictDetails('outstanding:one', `<span data-tasktrace-outstanding-state="true" hidden data-reminder="2026-10-12T09:00:00Z" data-reminder-repeat='${rule}'></span>开会`)
		}
		const before = details(3), after = details(5)
		expect(before.find(detail => detail.key === 'reminder')).toEqual(after.find(detail => detail.key === 'reminder'))
		expect(before.find(detail => detail.key === 'repeat')?.text).toBe('每周 周一 09:00、周三 15:30（2026-10-12 至 2026-10-31）')
		expect(after.find(detail => detail.key === 'repeat')?.text).toContain('周五 15:30')
		expect(before.find(detail => detail.key === 'repeat')?.comparison).not.toBe(after.find(detail => detail.key === 'repeat')?.comparison)
	})
	it('distinguishes the same picture moved across text and keeps its inline position', () => {
		const picture = '<img src="/api/v1/tasks/1/attachments/2">'
		const before = conflictDetails('description', `<p>甲${picture}乙</p>`)[0]
		const after = conflictDetails('description', `<p>甲乙${picture}</p>`)[0]
		expect(before.text).toBe(after.text)
		expect(before.comparison).not.toBe(after.comparison)
		expect(before.images).toContain(`甲${picture}乙`)
		expect(after.images).toContain(`甲乙${picture}`)
	})
	it('renders pending attachments in place and prefers a mapped source over a placeholder', () => {
		const versions = conflictVersions({
			field: 'outstanding:one',
			base: '<aside data-tasktrace-outstanding-note>前<img data-src="tasktrace-team-attachment:file-one" src="#">后</aside>',
			options: [{value: 'raw', preview: '<aside data-tasktrace-outstanding-note>前<img data-tasktrace-src="/api/v1/tasks/1/attachments/1" src="#">后</aside>'}],
		})
		expect(versions[0].details.find(detail => detail.key === 'note')?.images).toContain('图片尚未同步到本机')
		expect(versions[1].details.find(detail => detail.key === 'note')?.images).toContain('前<img src="/api/v1/tasks/1/attachments/1">后')
		expect(versions[1].value).toBe('raw')
	})
	it('groups exact removal choices without losing names or collapsing different raw attachment values', () => {
		const original = '<img src="tasktrace-team-attachment:old">'
		const edited = '<img src="tasktrace-team-attachment:new">'
		const preview = '<img src="/api/v1/tasks/1/attachments/1">'
		const {versions, groups} = conflictChoices({
			field: 'outstanding:item', base: original, base_preview: preview,
			options: [
				{author: '甲', value: ''},
				{author: '甲、乙', value: ''},
				{author: '丙', value: edited, preview},
				{author: '丁', value: edited},
			],
		})
		expect(versions.map(version => version.value)).toEqual([original, '', '', edited, edited])
		expect(groups[0].versions.map(({index, author}) => [index, author])).toEqual([[0, ''], [1, '甲、乙'], [3, '丙、丁']])
		expect(groups[0].versions[0].label).toContain('上次同步版本')
	})

	it('groups identical field values while retaining original indices and multiple member names', () => {
		const {groups, retained} = conflictChoices({
			field: 'outstanding:item', item_fields: ['content', 'note'],
			base: '原值', options: [
				{author: '甲', value: '内容 A<aside data-tasktrace-outstanding-note>备注 A</aside>'},
				{author: '乙', value: '内容 A<aside data-tasktrace-outstanding-note>备注 B</aside>'},
				{author: '丙', value: '内容 C<aside data-tasktrace-outstanding-note>备注 A</aside>'},
			],
		})
		expect(groups.map(group => group.field)).toEqual(['content', 'note'])
		expect(groups[0].versions.map(version => version.index)).toEqual([0, 1, 3])
		expect(groups[0].versions[1].author).toBe('甲、乙')
		expect(groups[1].versions.map(version => version.index)).toEqual([0, 1, 2])
		expect(groups[1].versions[1].author).toBe('甲、丙')
		expect(retained.map(detail => detail.key)).toEqual(['done', 'completion', 'reminder', 'repeat'])
	})

	it('keeps notes with different link destinations selectable even when the visible labels match', () => {
		const item = (title: string, link: string) => `<span data-tasktrace-outstanding-state="true" hidden></span><p>${title}</p><aside data-tasktrace-outstanding-note="true" hidden><a href="https://example.com/${link}">文档</a></aside>`
		const {groups} = conflictChoices({
			field: 'outstanding:item', item_fields: ['content', 'note'], base: item('原名', 'old'),
			options: [{author: '甲', value: item('甲标题', 'one')}, {author: '乙', value: item('乙标题', 'two')}],
		})
		expect(groups[1].versions.map(version => version.index)).toEqual([0, 1, 2])
		expect(groups[1].versions[2].details[0].text).toContain('https://example.com/two')
	})

	it('does not discard a choice that differs only in the markup of a rich note', () => {
		const item = (name: string, note: string) => `<span data-tasktrace-outstanding-state="true" hidden></span><p>${name}</p><aside data-tasktrace-outstanding-note="true" hidden>${note}</aside>`
		const {groups} = conflictChoices({
			field: 'outstanding:item', item_fields: ['content', 'note'], base: item('原文', '确认'),
			options: [{author: '甲', value: item('甲', '<strong>确认</strong>')}, {author: '乙', value: item('乙', '<s>确认</s>')}],
		})
		expect(groups[1].versions.map(version => version.index)).toEqual([0, 1, 2])
	})

	it('groups reminder time and recurrence together and never creates a repeat choice', () => {
		const item = (day: number, progress: number) => {
			const rule = JSON.stringify({weekdays: [1, day], startDate: '2026-10-12', endDate: '2026-10-31', time: '09:00'})
			return `<span data-tasktrace-outstanding-state="true" data-progress="${progress}" data-reminder="2026-10-12T09:00:00Z" data-reminder-repeat='${rule}'></span>开会`
		}
		const {groups, retained} = conflictChoices({
			field: 'outstanding:item', item_fields: ['reminder', 'completion'], base: item(2, 10),
			options: [{value: item(3, 40)}, {value: item(3, 70)}, {value: item(5, 40)}],
		})
		expect(groups[0].versions.map(version => version.index)).toEqual([0, 1, 3])
		expect(groups[0].versions[1].details.map(detail => detail.key)).toEqual(['reminder', 'repeat'])
		expect(groups[0].versions[1].details[1].text).toContain('周三')
		expect(groups[1].versions.map(version => version.details[0].text)).toEqual(['10%', '40%', '70%'])
		expect(retained.map(detail => detail.key)).toEqual(['content', 'done', 'note'])
	})

	it('requires original field order, authors, indices and exact HTML even when text looks the same', () => {
		const state = '<span data-tasktrace-outstanding-state="true" hidden data-progress="40"></span>'
		const option = (author: string) => ({author, value: state + '<b>标题</b><aside data-tasktrace-outstanding-note="true" hidden>' + author + '</aside>'})
		const item = {id: 'item', share_id: 'share', task_id: 5, node_id: 'node', field: 'outstanding:i', item_fields: ['content', 'note'],
			base: state + '旧标题', options: [option('甲'), option('乙')]}
		const review = conflictReview(item)
		expect(conflictReview({...item, id: 'new'})).toEqual(review)
		expect(conflictReview({...item, item_fields: ['note', 'content']})).not.toEqual(review)
		expect(conflictReview({...item, options: [...item.options].reverse()})).not.toEqual(review)
		expect(conflictReview({...item, options: [{...option('甲'), author: '丙'}, option('乙')]})).not.toEqual(review)
		expect(conflictReview({...item, options: [{...option('甲'), value: option('甲').value.replace(/<\/?b>/g, '')}, option('乙')]})).not.toEqual(review)
		expect(conflictReview(item, [item, {...item, id: 'another'}])).not.toEqual(review)
	})

	it('compares complete reminder rules and raw progress, while ignoring an undisputed title', () => {
		const value = (progress: number, day: number) => `<span data-tasktrace-outstanding-state="true" data-progress="${progress}" data-reminder="2026-10-12T09:00:00Z" data-reminder-repeat='{"weekdays":[${day}]}' hidden></span>原文`
		const item = {id: 'item', share_id: 'share', task_id: 5, node_id: 'node', field: 'outstanding:i', item_fields: ['reminder', 'completion'],
			base: value(10, 1), options: [{author: '甲', value: value(40, 2)}]}
		expect(conflictReview({...item, id: 'new', base: value(10, 1).replace('原文', '新内容'),
			options: [{author: '甲', value: value(40, 2).replace('原文', '新内容')}]})).toEqual(conflictReview(item))
		expect(conflictReview({...item, base: value(10, 3)})).not.toEqual(conflictReview(item))
		expect(conflictReview({...item, base: value(50, 1)})).not.toEqual(conflictReview(item))
	})

	it('keeps every exact raw resolution value, including deletion', () => {
		const versions = conflictVersions({field: 'title', base: 'Before', options: [{author: 'A', value: ''}]})
		expect(versions.map(item => item.value)).toEqual(['Before', ''])
	})
})

describe('independent text lines', () => {
	const original = '<p>旧开头<br/><br/>旧结尾</p><p>原图<img src="tasktrace-team-attachment:picture"/></p>'
	const item = {
		field: 'description', line_fields: [1, 3], base: original,
		base_preview: original.replace('tasktrace-team-attachment:picture', '/api/v1/tasks/1/attachments/7'),
		options: [
			{author: '甲', value: original.replace('旧开头', '新开头')},
			{author: '乙', value: original.replace('旧结尾', '新结尾')},
			{author: '丙', value: original.replace('旧结尾', '新结尾')},
		],
	}

	it('counts blank lines and uses the original indices even when equal versions are grouped', () => {
		const {groups, retained} = conflictChoices(item)
		expect(groups.map(group => group.field)).toEqual(['description:1', 'description:3'])
		expect(groups[0].versions.map(option => option.index)).toEqual([0, 1])
		expect(groups[1].versions.map(option => [option.index, option.author])).toEqual([[0, ''], [2, '乙、丙']])
		expect(groups[1].versions[1].details[0].text).toBe('新结尾')
		expect(retained[0].images).toContain('/api/v1/tasks/1/attachments/7')
		expect(retained[0].images).not.toContain('旧开头')
	})

	it.each([
		original.replace('旧开头', '<strong>新开头</strong>'),
		original.replace('旧开头', '新开头<br/>新行'),
		original.replace('<br/>', '</p><p>'),
		original.replace('原图', '换图'),
		'',
	])('keeps whole versions if a row cannot be independently verified (%s)', value => {
		const {groups} = conflictChoices({...item, options: [...item.options, {value}]})
		expect(groups.map(group => group.field)).toEqual(['whole'])
	})

	it('ignores invalid or absent line numbers', () => {
		for (const line_fields of [[0, 3], [1, 5], [3, 1], [1, 1], [1], []]) {
			expect(conflictChoices({...item, line_fields}).groups[0].field).toBe('whole')
		}
	})
})
