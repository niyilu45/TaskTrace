import {describe, expect, it} from 'vitest'
import {changedText, conflictDetails, conflictVersions} from './teamConflictDiff'

describe('team conflict differences', () => {
	it('separates an outstanding note, completion and reminder from the title', () => {
		const details = conflictDetails('outstanding:item', '<span data-tasktrace-outstanding-state="true" data-done="true" data-reminder="2026-10-12T09:00:00Z" hidden></span><p>处理问题</p><aside data-tasktrace-outstanding-note hidden><p>原因</p><p>下一步</p><img src="/api/v1/tasks/1/attachments/2"></aside>')
		expect(details.find(item => item.key === 'content')?.text).toBe('处理问题')
		expect(details.find(item => item.key === 'note')?.text).toBe('原因\n下一步')
		expect(details.find(item => item.key === 'note')?.images).toContain('/attachments/2')
		expect(details.find(item => item.key === 'done')?.text).toBe('已完成')
		expect(details.find(item => item.key === 'reminder')?.text).not.toBe('未设置')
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
	it('keeps every exact raw resolution value, including deletion', () => {
		const versions = conflictVersions({field: 'title', base: 'Before', options: [{author: 'A', value: ''}]})
		expect(versions.map(item => item.value)).toEqual(['Before', ''])
	})
})
