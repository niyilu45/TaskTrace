import {describe, it, expect, vi} from 'vitest'
import {finalProgressNotes, parseProgressNote, sortProgressNotes, mergedDay, limitProgressNotes, progressBacklinks} from './progressNotes'
import {serializeProgressReferences, type ProgressReference} from './progressReferences'
import {isOutstandingActivity, isOutstandingComment} from './tasktraceCommentTypes'
import {serializeTeamCommentMarker} from './tasktraceTeam'
const daily = (date: string, progress: string, outstanding = '') => `<h3>每日进展 · ${date}</h3><p>${progress}</p>${outstanding ? `<p><strong>遗留问题 / 下一步</strong></p><p>${outstanding}</p>` : ''}`
describe('daily progress display', () => {
	it('never exposes an outstanding note as daily progress when its heading was rewritten', () => {
		const outstanding = {id: 7, comment: '<h3 data-tasktrace-comment-type="outstanding">已改写标题</h3><ul><li data-id="one"><aside data-tasktrace-outstanding-note="true" hidden><p>遗留备注</p></aside></li></ul>'}
		expect(sortProgressNotes([outstanding])).toEqual([])
	})

	it('sorts by entered dates even when older progress was entered later', () => {
		const notes = sortProgressNotes([{id: 1, created: '2026-09-20T10:00:00Z', comment: daily('2026-09-19', 'new')}, {id: 2, created: '2026-09-21T10:00:00Z', comment: daily('2026-09-16', 'old')}])
		expect(notes.map(note => note.id)).toEqual([1, 2])
	})
	it('splits outstanding items without dropping progress images', () => {
		const note = parseProgressNote({comment: daily('2026-09-19', '完成测试', '等待确认') + '<p><img src="/api/v1/tasks/1/attachments/2"></p>'})
		expect(note.outstanding).toBe('等待确认')
		expect(note.progress).toContain('完成测试')
		expect(note.progress).toContain('<img')
		expect(note.progress).not.toContain('等待确认')
		expect(note.progress).not.toContain('每日进展')
	})
	it('keeps normal comments and uses their creation date', () => {
		const note = parseProgressNote({comment: '<p>普通记录</p>', created: '2026-09-10T12:00:00'})
		expect(note.date).toBe('2026-09-10')
		expect(note.progress).toContain('普通记录')
		expect(note.daily).toBe(false)
	})
	it('clears earlier outstanding items when latest daily record has none', () => {
		const notes = sortProgressNotes([{comment: daily('2026-09-18', '全部完成')}, {comment: daily('2026-09-17', '处理中', '待确认')}])
		expect(notes[0].outstanding).toBe('')
	})
})

it('keeps comment revisions but only shows each member final same-day version in the overview', () => {
	const aliceFirst = {id: 1, created: '2026-09-20T08:00:00Z', comment: daily('2026-09-20', 'alice first') + serializeTeamCommentMarker({id: 'alice-1', author: 'alice'})}
	const bob = {id: 2, created: '2026-09-20T09:00:00Z', comment: daily('2026-09-20', 'bob final') + serializeTeamCommentMarker({id: 'bob-1', author: 'bob'})}
	const aliceFinal = {id: 3, created: '2026-09-20T10:00:00Z', comment: daily('2026-09-20', 'alice final') + serializeTeamCommentMarker({id: 'alice-2', author: 'alice'})}
	const history = [aliceFirst, bob, aliceFinal]

	expect(sortProgressNotes(history).map(note => note.id)).toEqual([3, 2, 1])
	expect(finalProgressNotes(history).map(note => note.id)).toEqual([3, 2])
	const aliceEditor = mergedDay(history, '2026-09-20', 'alice')
	expect(aliceEditor.text).toBe('alice final')
	expect(aliceEditor.mergedIds).toEqual([1])
})

it('loads progress into the same member editor across domain and email account forms', () => {
	const history = [
		{id: 1, created: '2026-09-20T08:00:00Z', comment: daily('2026-09-20', 'first') + serializeTeamCommentMarker({id: 'one', author: 'CHINA\\12345'})},
		{id: 2, created: '2026-09-20T09:00:00Z', comment: daily('2026-09-20', 'final') + serializeTeamCommentMarker({id: 'two', author: '12345@china.example'})},
	]
	expect(finalProgressNotes(history).map(note => note.id)).toEqual([2])
	expect(mergedDay(history, '2026-09-20', '12345').text).toBe('final')
	expect(mergedDay(history, '2026-09-20', 'CHINA\\12345').mergedIds).toEqual([1])
})

it('hides revisions absorbed by stable team ids even when local database ids differ', () => {
	const first = {id: 41, created: '2026-09-20T08:00:00Z', comment: daily('2026-09-20', 'first') + serializeTeamCommentMarker({id: 'shared-first', author: 'alice'})}
	const final = {id: 99, created: '2026-09-20T09:00:00Z', comment: '<h3 data-tasktrace-team-merged="shared-first">每日进展 · 2026-09-20</h3><p>final</p>' + serializeTeamCommentMarker({id: 'shared-final', author: 'alice'})}

	expect(sortProgressNotes([first, final]).map(note => note.id)).toEqual([99])
	expect(mergedDay([first, final], '2026-09-20', 'alice').mergedTeamIds).toEqual(['shared-first'])
})

it('does not hide another member when imported numeric merged ids collide', () => {
	const alice = {id: 41, created: '2026-09-20T08:00:00Z', comment: daily('2026-09-20', 'alice remains') + serializeTeamCommentMarker({id: 'alice-final', author: 'alice'})}
	const bob = {id: 99, created: '2026-09-20T09:00:00Z', comment: '<h3 data-tasktrace-merged="41">每日进展 · 2026-09-20</h3><p>bob final</p>' + serializeTeamCommentMarker({id: 'bob-final', author: 'bob'})}

	expect(finalProgressNotes([alice, bob]).map(note => [note.author, note.id])).toEqual([['bob', 99], ['alice', 41]])
})

it('does not hide another date when imported numeric merged ids collide', () => {
	const earlier = {id: 41, created: '2026-09-19T08:00:00Z', comment: daily('2026-09-19', 'earlier remains') + serializeTeamCommentMarker({id: 'alice-earlier', author: 'alice'})}
	const later = {id: 99, created: '2026-09-20T09:00:00Z', comment: '<h3 data-tasktrace-merged="41">每日进展 · 2026-09-20</h3><p>later final</p>' + serializeTeamCommentMarker({id: 'alice-later', author: 'alice'})}

	expect(sortProgressNotes([earlier, later]).map(note => note.id)).toEqual([99, 41])
})

it('merges same-day content and images while hiding absorbed source records', () => {
	const original = [{id: 1, comment: daily('2026-09-20', 'first')}, {id: 2, comment: daily('2026-09-20', 'second') + '<img src="/api/v1/tasks/1/attachments/9">'}]
	const merged = mergedDay(original, '2026-09-20')
	expect(merged.text).toContain('first')
	expect(merged.text).toContain('second')
	expect(merged.images).toContain('/attachments/9')
	expect(merged.mergedIds).toEqual([1])
	const saved = {...original[1], comment: '<h3 data-tasktrace-merged="1">每日进展 · 2026-09-20</h3><p>edited</p>'}
	expect(sortProgressNotes([original[0], saved]).map(note => note.id)).toEqual([2])
	expect(mergedDay([original[0], saved], '2026-09-20').mergedIds).toEqual([1])
})

describe('progress date range', () => {
	const notesWithDates = (dates: string[]) => dates.map((date, index) => ({...parseProgressNote({id: index + 1, comment: daily('2026-01-01', `progress ${index}`)}), date}))

	it.each([0, -1, 1.5, NaN, Infinity, -Infinity, Number.MAX_SAFE_INTEGER + 1])('keeps all notes for invalid or unlimited days %s', days => {
		const notes = notesWithDates(['2026-09-20', '2020-01-01'])
		expect(limitProgressNotes(notes, days)).toBe(notes)
	})

	it('anchors to the latest parsed date instead of today, creation time or the number of records', () => {
		const notes = sortProgressNotes([
			{id: 1, created: '2020-06-11T00:00:00Z', comment: daily('2020-06-10', 'latest')},
			{id: 2, created: '2099-01-01T00:00:00Z', comment: daily('2020-06-08', 'boundary')},
			{id: 3, created: '2099-02-01T00:00:00Z', comment: daily('2020-06-07', 'outside')},
		])
		expect(limitProgressNotes(notes, 3).map(note => note.id)).toEqual([1, 2])
	})

	it('retains every record on the latest day even when only one day is selected', () => {
		const notes = notesWithDates(['2026-09-20', '2026-09-20', '2026-09-19'])
		expect(limitProgressNotes(notes, 1).map(note => note.id)).toEqual([1, 2])
	})

	it.each([
		[['2026-03-01', '2026-02-28', '2026-02-27'], 2, 2],
		[['2027-01-01', '2026-12-31', '2026-12-30'], 2, 2],
		[['2024-03-01', '2024-02-29', '2024-02-28', '2024-02-27'], 3, 3],
		[['2025-03-01', '2025-02-28', '2025-02-27'], 2, 2],
		[['2026-03-09', '2026-03-08', '2026-03-07'], 2, 2],
		[['2026-11-02', '2026-11-01', '2026-10-31'], 2, 2],
	] as [string[], number, number][])('uses inclusive natural days across calendar boundaries: %j', (dates, days, count) => {
		const notes = notesWithDates(dates)
		expect(limitProgressNotes(notes, days).map(note => note.date)).toEqual(dates.slice(0, count))
	})

	it('retains unknown and invalid dates without using them as anchors', () => {
		const dates = ['日期未知', '2026-02-30', '2026-13-01', '', '2026-09-09', '2026-09-07']
		const notes = notesWithDates(dates)
		expect(limitProgressNotes(notes, 1).map(note => note.date)).toEqual(dates.slice(0, 5))
	})

	it('preserves original ordering and objects without mutating unsorted input', () => {
		const notes = notesWithDates(['2026-09-18', '2026-09-16', '日期未知', '2026-09-19'])
		notes.forEach(Object.freeze)
		Object.freeze(notes)
		const filtered = limitProgressNotes(notes, 2)
		expect(filtered).toEqual([notes[0], notes[2], notes[3]])
		expect(filtered[0]).toBe(notes[0])
		expect(notes.map(note => note.date)).toEqual(['2026-09-18', '2026-09-16', '日期未知', '2026-09-19'])
	})

	it('keeps empty or entirely undated history unchanged', () => {
		const empty = notesWithDates([])
		const unknown = notesWithDates(['日期未知', '2026-02-30'])
		expect(limitProgressNotes(empty, 7)).toBe(empty)
		expect(limitProgressNotes(unknown, 7)).toBe(unknown)
	})
})

it('shows one image when collaboration produced duplicate image tags', () => {
	const image = '<p><img src="/api/v1/tasks/4/attachments/7" alt="协作图片"></p>'
	const merged = mergedDay([
		{id: 1, comment: daily('2026-09-20', 'first') + image},
		{id: 2, comment: daily('2026-09-20', 'second') + image.replace('/v1/', '/v2/')},
	], '2026-09-20')
	expect((merged.images.match(/<img/g) || []).length).toBe(1)
})
describe('progress reference isolation', () => {
	const ref: ProgressReference = {id: 'r0123456789abcdef0123456789abcdef', taskId: 123, date: '2026-09-17', commentIds: [55], html: '<p>引用旧内容</p><p><img src="/api/v1/tasks/123/attachments/4"></p>'}
	it('keeps full display HTML but excludes quotes from editable text and own images', () => {
		const history = [{id: 90, comment: daily('2026-09-18', '今日更正', '仍然待办') + '<p><img src="/api/v1/tasks/123/attachments/6"></p>' + serializeProgressReferences([ref])}]
		const note = parseProgressNote(history[0])
		expect(note.progress).toContain('引用旧内容')
		expect(note.ownProgress).not.toContain('引用旧内容')
		expect(note.outstanding).toBe('仍然待办')
		const merged = mergedDay(history, '2026-09-18')
		expect(merged.text).toBe('今日更正')
		expect(merged.html).not.toContain('data-tasktrace-reference')
		expect(merged.images).toContain('/attachments/6')
		expect(merged.images).not.toContain('/attachments/4')
		expect(merged.references).toEqual([ref])
	})
	it('deduplicates identical reference IDs during day merge without hiding source records', () => {
		const second = {...ref, id: 'rfedcba9876543210fedcba9876543210', html: '<p>不同快照</p>'}
		const history = [
			{id: 55, comment: daily('2026-09-17', '历史原记录')},
			{id: 90, comment: daily('2026-09-18', '更正一') + serializeProgressReferences([ref])},
			{id: 91, comment: daily('2026-09-18', '更正二') + serializeProgressReferences([ref, second])},
		]
		const merged = mergedDay(history, '2026-09-18')
		expect(merged.id).toBe(91)
		expect(merged.mergedIds).toEqual([90])
		expect(merged.references.map(value => value.id)).toEqual([ref.id, second.id])
		expect(sortProgressNotes(history).map(note => note.id)).toEqual([91, 90, 55])
		const saved = {...history[2], comment: '<h3 data-tasktrace-merged="90">每日进展 · 2026-09-18</h3>' + merged.html + serializeProgressReferences(merged.references)}
		expect(sortProgressNotes([history[0], history[1], saved]).map(note => note.id)).toEqual([91, 55])
		expect(mergedDay([history[0], history[1], saved], '2026-09-18').references).toEqual(merged.references)
	})
	it('links source records back to the progress entries that cite them', () => {
		const history = [
			{id: 55, comment: daily('2026-09-17', '历史原记录')},
			{id: 90, comment: daily('2026-09-18', '更正内容') + serializeProgressReferences([ref])},
		]
		expect(progressBacklinks(history)[55]).toEqual([{id: 90, date: '2026-09-18', html: '<p>更正内容</p>'}])
		expect(progressBacklinks(history)[90]).toBeUndefined()
	})
})


describe('progress parsing reuse', () => {
	it('parses unchanged records once and invalidates edits and author changes', () => {
		const note = {id: 42, created: '2026-10-10T08:00:00Z', comment: daily('2026-10-10', 'Before'), author: {username: 'me'}}
		const parse = vi.spyOn(DOMParser.prototype, 'parseFromString')
		try {
			expect(finalProgressNotes([note])[0].progress).toContain('Before')
			const count = parse.mock.calls.length
			progressBacklinks([note]); sortProgressNotes([note]); parseProgressNote(note)
			expect(parse).toHaveBeenCalledTimes(count)
			note.comment = daily('2026-10-10', 'Edited')
			expect(parseProgressNote(note).progress).toContain('Edited')
			note.author.username = 'another'
			expect(parseProgressNote(note).author).toBe('another')
			note.id = 43
			expect(parseProgressNote(note).id).toBe(43)
			note.comment = '<p>Ordinary comment</p>'
			note.created = '2026-10-09T08:00:00Z'
			expect(parseProgressNote(note).date).toBe('2026-10-09')
		} finally { parse.mockRestore() }
	})
	it('does not expose its cached objects to caller mutations', () => {
		const note = {id: 1, comment: daily('2026-10-10', 'Original')}
		const parsed = parseProgressNote(note)
		parsed.progress = 'Changed by caller'
		parsed.references.push({id: 'caller', commentIds: [1], date: '2026-10-09', taskId: 1, html: 'changed'})
		expect(parseProgressNote(note).progress).toContain('Original')
		expect(parseProgressNote(note).references).toEqual([])
	})
})

it('keeps outstanding operation records out of daily progress and the canonical list', () => {
	const activity = {id: 9, comment: '<p data-tasktrace-comment-type="item-activity" data-item-id="one"><strong>新增遗留事项</strong>：等待确认</p>'}
	expect(isOutstandingActivity(activity.comment)).toBe(true)
	expect(isOutstandingComment(activity.comment)).toBe(false)
	expect(sortProgressNotes([activity])).toEqual([])
	expect(finalProgressNotes([activity])).toEqual([])
	expect(mergedDay([activity], '2026-10-10').text).toBe('')
	expect(progressBacklinks([activity])).toEqual({})
})

describe('progress shared across independent databases', () => {
	it('keeps the newest revision when an old imported numeric id points to it', () => {
		const history = [
			{id: 40, created: '2026-10-13T08:00:00Z', comment: daily('2026-10-13', 'first') + serializeTeamCommentMarker({id: 'first', author: 'member'})},
			{id: 41, created: '2026-10-13T09:00:00Z', comment: '<h3 data-tasktrace-merged="42" data-tasktrace-team-merged="first">每日进展 · 2026-10-13</h3><p>second</p>' + serializeTeamCommentMarker({id: 'second', author: 'member'})},
			{id: 42, created: '2026-10-13T10:00:00Z', comment: '<h3 data-tasktrace-merged="42,43" data-tasktrace-team-merged="first,second">每日进展 · 2026-10-13</h3><p>final</p>' + serializeTeamCommentMarker({id: 'final', author: 'member'})},
		]
		expect(sortProgressNotes(history).map(note => note.id)).toEqual([42])
		expect(finalProgressNotes(history).map(note => note.author)).toEqual(['member'])
		expect(mergedDay(history, '2026-10-13', 'member').text).toBe('final')
		expect(history).toHaveLength(3)
	})

	it('never suppresses a newer legacy revision with an older numeric reference', () => {
		const history = [
			{id: 9, created: '2026-10-13T10:00:00Z', comment: daily('2026-10-13', 'new')},
			{id: 8, created: '2026-10-13T09:00:00Z', comment: '<h3 data-tasktrace-merged="9">每日进展 · 2026-10-13</h3><p>old</p>'},
		]
		expect(mergedDay(history, '2026-10-13', 'unknown').html).toBe('')
		expect(sortProgressNotes(history)[0].id).toBe(9)
	})
})

describe('offline revisions of the same shared progress', () => {
	const day = '2026-12-16'
	function revision(id: number, teamId: string, body: string, parents = 'base', time = '01.000', author = 'alice') {
		return {
			id,
			created: day + 'T09:00:' + time + 'Z',
			comment: '<h3 data-tasktrace-team-merged="' + parents + '">每日进展 · ' + day + '</h3>' + body + serializeTeamCommentMarker({id: teamId, author, editor: 'editor-' + id}),
		}
	}

	it.each([false, true])('scopes reused markers and their ancestors by day and author regardless of order, reversed = %s', reverse => {
		const original = revision(1, 'base', '<p>old start</p><p>old end</p>', '', '04.000')
		const first = revision(2, 'first', '<p>new start</p><p>old end</p>')
		const second = revision(3, 'second', '<p>old start</p><p>new end</p>')
		const other = revision(4, 'base', '<p>Bob</p>', '', '02.000', 'bob')
		const tomorrow = {...original, id: 5, comment: original.comment.replace(day, '2026-12-17')}
		const rows = [original, first, second, other, tomorrow]
		if (reverse) rows.reverse()
		expect(sortProgressNotes(rows).map(note => note.id).sort()).toEqual([2, 3, 4, 5])
		expect(mergedDay(rows, day, 'alice').html).toBe('<p>new start</p><p>new end</p>')
		expect(mergedDay(rows, day, 'bob').html).toBe('<p>Bob</p>')
		expect(mergedDay(rows, '2026-12-17', 'alice').id).toBe(5)
	})

	it.each([false, true])('combines visible branches in the same order on both devices, reversed ids = %s', reverse => {
		const history = [
			revision(1, 'base', '<p>old</p>', '', '00.000'),
			revision(reverse ? 91 : 5, 'Z', '<p>start</p><p>first</p><p>end</p>', 'base', '01.000', 'CHINA\\alice'),
			revision(reverse ? 5 : 91, 'a', '<p>start</p><p>second</p><p>end</p>'),
		]
		if (reverse) history.reverse()
		const expected = '<p>start</p><p>first</p><p>second</p><p>end</p>'
		const shown = finalProgressNotes(history)
		expect(shown).toHaveLength(1)
		expect(shown[0].teamId).toBe('a')
		expect(shown[0].progress).toBe(expected)
		expect(mergedDay(history, day).html).toBe(expected)
		const selected = mergedDay(history, day, 'alice@example.com')
		expect(selected.html).toBe(expected)
		expect(selected.teamId).toBe('a')
		expect(selected.mergedTeamIds).toEqual(['Z', 'base'])
		const next = revision(105, 'next', '<p>reviewed</p>', [...selected.mergedTeamIds, selected.teamId].join(','), '02.000')
		expect(finalProgressNotes([...history, next]).map(note => note.progress)).toEqual(['<p>reviewed</p>'])
	})

	it('excludes archived records on flag-only refresh without losing the original comment', () => {
		const quote = serializeProgressReferences([{id: 'r0123456789abcdef0123456789abcdef', taskId: 7, date: '2026-12-15', commentIds: [55], html: '<p>quoted</p>'}])
		const row = {...revision(2, 'previous', '<p>previous</p>' + quote, ''), progress_archived: false}
		const history = [row]
		expect(mergedDay(history, day, 'alice').text).toBe('previous')
		expect(progressBacklinks(history)[55]).toHaveLength(1)
		row.progress_archived = true
		expect(sortProgressNotes(history)).toEqual([])
		expect(finalProgressNotes(history)).toEqual([])
		expect(mergedDay(history, day, 'alice')).toMatchObject({id: undefined, teamId: '', html: '', mergedIds: [], mergedTeamIds: [], references: []})
		expect(progressBacklinks(history)).toEqual({})
		expect(parseProgressNote(row).ownProgress).toBe('<p>previous</p>')
		row.progress_archived = false
		expect(finalProgressNotes(history)[0].ownProgress).toBe('<p>previous</p>')
	})

	it('never lets an archived version suppress active edits or other authors', () => {
		const hidden = revision(2, 'hidden', '<p>deleted history</p>', 'fresh', '05.000')
		const history = [
			{...hidden, comment: hidden.comment.replace('<h3 ', '<h3 data-tasktrace-merged="4" '), progress_archived: true},
			revision(3, 'fresh', '<p>fresh</p>', ''),
			{id: 4, created: day + 'T08:00:00Z', comment: daily(day, 'ordinary'), author: {username: 'alice'}},
			revision(5, 'bob', '<p>bob</p>', '', '03.000', 'bob'),
		]
		expect(sortProgressNotes(history).map(note => note.id)).toEqual([5, 3, 4])
		expect(mergedDay(history, day, 'alice').text).toBe('fresh')
		expect(mergedDay(history, day, 'bob').text).toBe('bob')
	})

	it('can align independent surviving changes against a shared archived ancestor', () => {
		const history = [
			{...revision(1, 'base', '<p>A</p><p>B</p><p>C</p>', ''), progress_archived: true},
			revision(2, 'left', '<p>X</p><p>B</p><p>C</p>'),
			revision(3, 'right', '<p>A</p><p>B</p><p>Z</p>'),
		]
		expect(mergedDay(history, day, 'alice').html).toBe('<p>X</p><p>B</p><p>Z</p>')
		expect(finalProgressNotes(history)).toHaveLength(1)
	})

	it('combines concurrent first saves while keeping other authors and unguarded history separate', () => {
		const origin = 'tasktrace-empty-day-v1'
		const history = [
			revision(1, 'Z', '<p>second</p>', origin),
			revision(2, 'A', '<p>first</p>', origin),
			revision(3, 'other', '<p>other</p>', origin, '01.000', 'bob'),
		]
		const selected = mergedDay(history, day, 'alice')
		expect(selected.html).toBe('<p>first</p><p>second</p>')
		expect(selected.teamId).toBe('Z')
		expect(selected.mergedTeamIds).toEqual(['A', origin])
		expect(finalProgressNotes(history).map(note => note.progress).sort()).toEqual([selected.html, '<p>other</p>'])
		const legacy = [revision(4, 'old', '<p>old</p>', '', '00.000'), revision(5, 'final', '<p>final</p>', '')]
		expect(mergedDay(legacy, day, 'alice').html).toBe('<p>final</p>')
	})

	it('follows indirect common ancestors and preserves millisecond order despite missing base comments', () => {
		const notes = [
			revision(45, 'early', '<p>previous</p>', 'base', '03.000'),
			revision(46, 'Z', '<p>later</p>', 'early', '03.002'),
			revision(47, 'a', '<p>earlier</p>', 'base', '03.001'),
		]
		expect(mergedDay(notes, day, 'alice').html).toBe('<p>earlier</p><p>later</p>')
		expect(finalProgressNotes(notes)[0].teamId).toBe('Z')
	})

	it('deduplicates identical versions, common images and references without dropping repeated paragraphs', () => {
		const image = '<p><img src="/api/v2/tasks/7/attachments/6"></p>'
		const quote = serializeProgressReferences([{id: 'r0123456789abcdef0123456789abcdef', taskId: 7, date: '2026-12-15', commentIds: [55], html: '<p>quote</p>'}])
		const text = '<p>repeat</p><p>repeat</p>'
		const notes = [revision(2, 'a', image + text + quote), revision(3, 'b', image + text + quote), revision(4, 'c', image + '<p>other</p>' + quote)]
		const edit = mergedDay(notes, day, 'alice')
		expect(edit.html).toBe(image + text + '<p>other</p>')
		expect(edit.references).toHaveLength(1)
		expect(edit.mergedTeamIds).toEqual(expect.arrayContaining(['base', 'a', 'b']))
		expect(finalProgressNotes(notes)[0].progress).toBe(edit.html + quote)
	})

	const paragraphs = (...lines: string[]) => lines.map(line => `<p>${line}</p>`).join('')

	it.each([2, 3])('reconstructs a shared three-person baseline in round %s', rounds => {
		const quote = serializeProgressReferences([{id: 'r0123456789abcdef0123456789abcdef', taskId: 7, date: '2026-12-15', commentIds: [55], html: '<p>old quote</p>'}])
		const notes = [revision(1, 'base', paragraphs('A0', 'B0', 'C0'), '')]
		const parents = ['base']
		for (let round = 1; round <= rounds; round++) {
			const keys = ['A', 'B', 'C'].map(letter => letter + round)
			for (const [i, key] of keys.entries()) {
				const lines = ['A', 'B', 'C'].map((letter, j) => letter + (i === j ? round : round - 1))
				const body = paragraphs(...lines) + (round === 1 ? quote : '')
				notes.push(revision(notes.length + 1, key, body, parents.join(',')))
			}
			parents.push(...keys)
		}
		const expected = paragraphs('A' + rounds, 'B' + rounds, 'C' + rounds)
		const edit = mergedDay(notes.reverse(), day, 'alice')
		expect(edit.html).toBe(expected)
		expect(edit.teamId).toBe('C' + rounds)
		expect(edit.siblings).toEqual(['A' + rounds, 'B' + rounds])
		expect(edit.references).toEqual([])
		expect(finalProgressNotes(notes).map(note => note.progress)).toEqual([expected])
	})

	it('rebuilds concurrent first saves in creation order before merging later edits', () => {
		const origin = 'tasktrace-empty-day-v1'
		const notes = [
			revision(1, 'Z', paragraphs('A', 'B'), origin, '00.100'),
			revision(2, 'A', paragraphs('C'), origin, '00.200'),
			revision(3, 'left', paragraphs('X', 'B', 'C'), 'A,Z,' + origin),
			revision(4, 'right', paragraphs('A', 'B', 'Y'), 'Z,A,' + origin),
		]
		const expected = paragraphs('X', 'B', 'Y')
		expect(mergedDay(notes, day, 'alice').html).toBe(expected)
		expect(finalProgressNotes(notes)[0].progress).toBe(expected)
	})

	it.each([true, false])('preserves nested offline edits after unequal saves, competing = %s', competing => {
		const notes = [
			revision(1, 'base', paragraphs('A0', 'B0', 'C0', 'D0'), ''),
			revision(2, 's', paragraphs('A1', 'B0', 'C0', 'D0')),
			revision(3, 't', paragraphs('A2', 'B0', 'C0', 'D0'), 's'),
			revision(4, 'a', paragraphs('A3', 'B0', 'C0', 'D0'), 't'),
			revision(5, 'x', paragraphs('A4', 'B0', 'C0', 'D0'), 'base,t,s,a', '03.100'),
			revision(6, 'y', paragraphs(competing ? 'Other' : 'A2', 'B0', 'C0', 'D1'), 't', '03.200'),
			revision(7, 'l', paragraphs('A1', 'B1', 'C0', 'D0'), 'base,s', '03.300'),
			revision(8, 'offline', paragraphs('A0', 'B0', 'C1', 'D0'), 'base', '03.400'),
		]
		const expected = competing ? paragraphs('A4', 'Other', 'B1', 'C1', 'D1') : paragraphs('A4', 'B1', 'C1', 'D1')
		const edit = mergedDay(notes.reverse(), day, 'alice')
		expect(edit).toMatchObject({html: expected, teamId: 'offline', siblings: ['x', 'y', 'l']})
		expect(finalProgressNotes(notes)[0].progress).toBe(expected)
	})

	it.each([
		[['A2', 'B1']],
		[['B1']],
		[['A0', 'B1']],
		[['A2', 'B2']],
		[['A1', 'B2']],
	])('keeps the reviewed paragraphs %j when just one editor also saw another branch', (reviewed) => {
		const notes = [
			revision(1, 'base', paragraphs('A0', 'B0', 'C0', 'D0'), ''),
			revision(2, 'L', paragraphs('A1', 'B0', 'C0', 'D0')),
			revision(3, 'R', paragraphs('A0', 'B1', 'C0', 'D0')),
			revision(4, 'review', paragraphs(...reviewed, 'C0', 'D0'), 'L,R,base', '02.100'),
			revision(5, 'local', paragraphs('A1', 'B0', 'C1', 'D0'), 'L,base', '02.200'),
			revision(6, 'offline', paragraphs('A0', 'B0', 'C0', 'D1'), 'base', '02.300'),
		]
		const body = paragraphs(...reviewed, 'C1', 'D1')
		expect(mergedDay(notes, day, 'alice')).toMatchObject({html: body, teamId: 'offline', siblings: ['review', 'local']})
		expect(finalProgressNotes(notes.reverse()).map(note => note.progress)).toEqual([body])
		const parents = 'review,local,offline,L,R,base'
		notes.push(revision(7, 'next1', paragraphs(...reviewed, 'C2', 'D1'), parents, '03.100'),
			revision(8, 'next2', paragraphs(...reviewed, 'C1', 'D2'), parents, '03.200'))
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs(...reviewed, 'C2', 'D2'))
	})

	it.each([
		{review: 'A2 B1', other: 'A1 B2 C0 D0 E0', parents: 'L,R,base', want: 'A2 B2 C1 D1 E0'},
		{review: 'A0 B1', other: 'A1 B0 C0 D0 E0', parents: 'L,R,base', want: 'A0 B0 C1 D1 E0'},
		{review: 'B1', other: 'A1 B2 C0 D0 E0', parents: 'L,R,base', want: 'B2 C1 D1 E0'},
		{review: 'A2 B1', other: 'A1 B0 C0 D0 E1', parents: 'L,base', want: 'A2 B1 C1 D1 E1'},
		{review: 'A2 B1', other: 'A3 B1 C0 D0 E0', parents: 'L,R,base', want: 'A2 A3 B1 C1 D1 E0'},
	])('merges groups editing the same review or a side branch into $want', ({review, other, parents, want}) => {
		const body = (words: string) => paragraphs(...words.split(' '))
		const notes = [
			revision(1, 'base', body('A0 B0 C0 D0 E0'), ''),
			revision(2, 'L', body('A1 B0 C0 D0 E0')),
			revision(3, 'R', body('A0 B1 C0 D0 E0')),
			revision(4, 'review', body(review + ' C0 D0 E0'), 'L,R,base', '03.000'),
			revision(5, 'sideL', body('A1 B0 C1 D0 E0'), 'L,base', '04.000'),
			revision(6, 'sideR', body('A0 B1 C0 D1 E0'), 'R,base', '05.000'),
			revision(7, 'extra', body(other), parents, '06.000'),
		]
		const edit = mergedDay(notes, day, 'alice')
		expect(edit.html).toBe(body(want))
		expect(edit.siblings.sort()).toEqual(['review', 'sideL', 'sideR'])
		expect(finalProgressNotes(notes.reverse()).map(note => note.progress)).toEqual([body(want)])
		const seen = 'review,sideL,sideR,extra,L,R,base'
		notes.push(revision(8, 'later', body(want.replace('C1', 'C2')), seen, '07.000'),
			revision(9, 'last', body(want.replace('D1', 'D2')), seen, '07.100'))
		expect(mergedDay(notes, day, 'alice').html).toBe(body(want.replace('C1 D1', 'C2 D2')))
	})

	it.each([
		{review: ['A2', 'B2'], time: '02.000'},
		{review: ['A0', 'B0'], time: '05.000'},
		{review: ['B2'], time: '03.500'},
	])('keeps corrections from the editor who saw both branches at $time', ({review, time}) => {
		const notes = [
			revision(1, 'base', paragraphs('A0', 'B0', 'C0', 'D0', 'E0'), ''),
			revision(2, 'L', paragraphs('A1', 'B0', 'C0', 'D0', 'E0')),
			revision(3, 'R', paragraphs('A0', 'B1', 'C0', 'D0', 'E0')),
			revision(4, 'review', paragraphs(...review, 'C0', 'D0', 'E0'), 'L,R,base', time),
			revision(5, 'sideL', paragraphs('A1', 'B0', 'C1', 'D0', 'E0'), 'L,base', '03.000'),
			revision(6, 'sideR', paragraphs('A0', 'B1', 'C0', 'D1', 'E0'), 'R,base', '04.000'),
		]
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs(...review, 'C1', 'D1', 'E0'))
		notes.push(revision(7, 'offline', paragraphs('A0', 'B0', 'C0', 'D0', 'E1'), 'base', '06.000'))
		const expected = paragraphs(...review, 'C1', 'D1', 'E1')
		const edit = mergedDay(notes, day, 'alice')
		expect(edit.html).toBe(expected)
		expect(edit.siblings.sort()).toEqual(['review', 'sideL', 'sideR'])
		expect(finalProgressNotes(notes.reverse()).map(note => note.progress)).toEqual([expected])
		const parents = 'review,sideL,sideR,offline,L,R,base'
		notes.push(revision(8, 'next1', paragraphs(...review, 'C2', 'D1', 'E1'), parents, '07.000'),
			revision(9, 'next2', paragraphs(...review, 'C1', 'D2', 'E1'), parents, '07.100'))
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs(...review, 'C2', 'D2', 'E1'))
	})

	it('merges a newer group before applying the edit of an older offline device', () => {
		const quote = serializeProgressReferences([{id: 'r0123456789abcdef0123456789abcdef', taskId: 7, date: '2026-12-15', commentIds: [55], html: '<p>live quote</p>'}])
		const notes = [
			revision(1, 'base', paragraphs('A0', 'B0', 'C0'), ''),
			revision(2, 'L', paragraphs('A1', 'B0', 'C0')),
			revision(3, 'R', paragraphs('A0', 'B1', 'C0')),
			revision(4, 'U', paragraphs('A2', 'B1', 'C0'), 'base,L,R', '02.100'),
			revision(5, 'W', paragraphs('A0', 'B0', 'C1'), 'base', '02.200'),
			revision(6, 'V', paragraphs('A1', 'B2', 'C0') + quote, 'R,L', '02.300'),
		]
		const expected = paragraphs('A2', 'B2', 'C1')
		const edit = mergedDay(notes, day, 'alice')
		expect(edit.html).toBe(expected)
		expect(edit.teamId).toBe('V')
		expect(edit.siblings).toEqual(['U', 'W'])
		expect(edit.references).toHaveLength(1)
		expect(finalProgressNotes(notes)[0].progress).toBe(expected + quote)

		const parents = 'base,L,R,U,W,V'
		notes.push(revision(7, 'X', paragraphs('A3', 'B2', 'C1'), parents, '03.000'),
			revision(8, 'Y', paragraphs('A2', 'B3', 'C1'), parents, '04.000'))
		const next = paragraphs('A3', 'B3', 'C1')
		expect(mergedDay(notes, day, 'alice')).toMatchObject({html: next, siblings: ['X'], references: []})
		expect(finalProgressNotes(notes.reverse()).map(note => note.progress)).toEqual([next])
	})

	it.each(['removed1', 'removed2', 'tasktrace-empty-day-v1'])('reconstructs the visible pair despite a missing earlier origin %s', other => {
		const notes = [
			revision(1, 'A', paragraphs('A1'), 'removed1'),
			revision(2, 'B', paragraphs('B1'), other),
		]
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs('A1', 'B1'))
		const parents = [...new Set(['A', 'B', 'removed1', other])].join(',')
		notes.push(revision(3, 'X', paragraphs('A2', 'B1'), parents),
			revision(4, 'Y', paragraphs('A1', 'B2'), parents))
		const expected = paragraphs('A2', 'B2')
		expect(mergedDay(notes.reverse(), day, 'alice').html).toBe(expected)
		expect(finalProgressNotes(notes).map(note => note.progress)).toEqual([expected])
	})

	it('reconstructs a connected pair when only some of its older parents survived', () => {
		const notes = [
			revision(1, 'base', paragraphs('stale'), ''),
			revision(2, 'A', paragraphs('A1'), 'base,removed'),
			revision(3, 'B', paragraphs('B1'), 'base,removed'),
			revision(4, 'X', paragraphs('A2', 'B1'), 'A,B,base,removed'),
			revision(5, 'Y', paragraphs('A1', 'B2'), 'A,B,base,removed'),
		]
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs('A2', 'B2'))
	})

	it('bounds repeated offline grouping across shared layers and keeps both live versions on exhaustion', () => {
		const original = paragraphs('A', 'B', 'C')
		const notes = [revision(1, 'base', original, '')]
		let parents = 'base', subset = 'base'
		// Each round shares two parents and a subgroup also saw the third.
		for (let i = 0; i < 12; i++) {
			notes.push(revision(3 * i + 2, 'a' + i, original, parents),
				revision(3 * i + 3, 'b' + i, original, parents),
				revision(3 * i + 4, 'c' + i, original, subset))
			subset = 'a' + i + ',b' + i
			parents = subset + ',c' + i
		}
		const left = paragraphs('X', 'B', 'C'), right = paragraphs('A', 'B', 'Y')
		notes.push(revision(90, 'left', left, parents), revision(91, 'right', right, parents))
		expect(mergedDay(notes, day, 'alice').html).toBe(left + right)
	})

	it('keeps current references when independent older groups have no remaining body text', () => {
		const quote = serializeProgressReferences([{id: 'r0123456789abcdef0123456789abcdef', taskId: 7, date: '2026-12-15', commentIds: [55], html: '<p>live quote</p>'}])
		const notes = [
			revision(1, 'base', paragraphs('initial'), ''),
			revision(2, 'newer', paragraphs('updated')),
			revision(3, 'a', quote), revision(4, 'b', quote),
			revision(5, 'c', quote, 'newer'), revision(6, 'd', quote, 'newer'),
		]
		const edit = mergedDay(notes, day, 'alice')
		expect(edit.html).toBe('')
		expect(edit.siblings).toEqual(['a', 'b', 'c'])
		expect(edit.references).toHaveLength(1)
		expect(finalProgressNotes(notes)[0].progress).toBe(quote)
	})

	it('keeps heads connected through a third writer, even when the bridge is visited last', () => {
		const notes = [
			revision(1, 'one', paragraphs('first'), ''),
			revision(2, 'two', paragraphs('second'), ''),
			revision(3, 'bridge', paragraphs('both'), 'one,two', '01.000'),
			revision(4, 'left', paragraphs('left'), 'one', '02.000'),
			revision(5, 'right', paragraphs('right'), 'two', '03.000'),
			revision(6, 'legacy', paragraphs('old'), '', '00.000'),
		]
		const edit = mergedDay(notes, day, 'alice')
		expect(edit.html).toBe(paragraphs('both', 'left', 'right'))
		expect(edit.siblings).toEqual(['bridge', 'left'])
		expect(finalProgressNotes(notes)[0].progress).toBe(edit.html)
	})

	it('keeps independent edits of different deleted parents without borrowing an archived comparison body', () => {
		const notes = [
			{...revision(1, 'old', paragraphs('A', 'B'), ''), progress_archived: true},
			revision(2, 'a', paragraphs('X', 'B'), 'removed-1'),
			revision(3, 'b', paragraphs('A', 'Y'), 'removed-2'),
			revision(4, 'c', paragraphs('archived edit'), 'old'),
			revision(5, 'd', paragraphs('fresh'), 'tasktrace-empty-day-v1'),
		]
		const expected = paragraphs('X', 'B', 'A', 'Y', 'archived edit', 'fresh')
		const edit = mergedDay(notes, day, 'alice')
		expect(edit.html).toBe(expected)
		expect(edit.siblings).toEqual(['a', 'b', 'c'])
		expect(finalProgressNotes(notes)[0].progress).toBe(expected)
		expect(mergedDay(notes.slice(0, 3), day, 'alice').html).toBe(paragraphs('X', 'B', 'A', 'Y'))
		expect(mergedDay([notes[0], notes[3], notes[4]], day, 'alice').html).toBe(paragraphs('archived edit', 'fresh'))
	})

	it.each(['cycle', 'too many layers', 'missing ancestor'])('falls back to whole versions for %s', scenario => {
		const original = paragraphs('A', 'B', 'C')
		const notes = [revision(1, 'base', original, scenario === 'cycle' ? 'loop' : '')]
		let parents = 'base'
		if (scenario === 'cycle') notes.push(revision(2, 'loop', original, 'loop2'), revision(3, 'loop2', original, 'loop'))
		if (scenario === 'missing ancestor') parents = 'base,missing'
		if (scenario === 'too many layers') {
			for (let i = 0; i < 33; i++) {
				notes.push(revision(2 * i + 2, 'a' + i, original, parents), revision(2 * i + 3, 'b' + i, original, parents))
				parents = 'a' + i + ',b' + i
			}
		}
		const left = paragraphs('X', 'B', 'C'), right = paragraphs('A', 'B', 'Y')
		notes.push(revision(90, 'left', left, parents), revision(91, 'right', right, parents))
		expect(mergedDay(notes, day, 'alice').html).toBe(left + right)
		expect(finalProgressNotes(notes)[0].progress).toBe(left + right)
	})

	it.each([true, false])('retains an offline edit of a deleted parent alongside a fresh save, fresh latest = %s', freshLatest => {
		const notes = [
			revision(1, 'fresh', '<p>FIRST</p>', 'tasktrace-empty-day-v1', freshLatest ? '02.000' : '01.000'),
			revision(2, 'offline', '<p>NEXT</p>', 'OLD01', freshLatest ? '01.000' : '02.000'),
		]
		const expected = freshLatest ? '<p>NEXT</p><p>FIRST</p>' : '<p>FIRST</p><p>NEXT</p>'
		const edit = mergedDay(notes, day, 'alice')
		expect(edit.html).toBe(expected)
		expect(edit.siblings).toEqual([freshLatest ? 'offline' : 'fresh'])
		expect(edit.mergedTeamIds).toEqual(expect.arrayContaining(['OLD01', 'tasktrace-empty-day-v1', ...edit.siblings]))
		expect(finalProgressNotes(notes).map(note => note.ownProgress)).toEqual([expected])
	})

	it('does not treat legacy saves or known foreign parents as deleted versions of this author and day', () => {
		const fresh = revision(4, 'fresh', '<p>FIRST</p>', 'tasktrace-empty-day-v1', '03.000')
		const old = revision(1, 'OLD01', '<p>unrelated</p>', '', '00.000')
		for (const history of [
			[revision(2, 'legacy', '<p>legacy</p>', '')],
			[revision(1, 'OLD01', '<p>bob</p>', '', '00.000', 'bob'), revision(2, 'offline', '<p>other</p>', 'OLD01')],
			[{...old, comment: old.comment.replace(day, '2026-12-15')}, revision(2, 'offline', '<p>other</p>', 'OLD01')],
		]) {
			const edit = mergedDay([...history, fresh], day, 'alice')
			expect(edit.html).toBe('<p>FIRST</p>')
			expect(edit.siblings).toEqual([])
		}
	})

	it('ignores ASCII whitespace between paragraphs while keeping authored spaces and empty blocks', () => {
		const body = (left: string, right: string) =>
			`<p>${left}</p>\n\t<p>  Keep   this </p>\r\n  <p></p><pre>line 1\n  line 2</pre><p>${right}</p>`
		const notes = [
			revision(1, 'base', body('A', 'B'), ''),
			revision(2, 'a', body('left', 'B')),
			revision(3, 'b', body('A', 'right')),
		]
		const expected = '<p>left</p><p>  Keep   this </p><p></p><pre>line 1\n  line 2</pre><p>right</p>'
		expect(mergedDay(notes, day, 'alice').html).toBe(expected)
		expect(finalProgressNotes(notes)[0].ownProgress).toBe(expected)
	})

	it('preserves non-formatting text between complete paragraphs', () => {
		for (const gap of ['bare text', '&nbsp;']) {
			const body = (label: string) => '<p>Start</p>' + gap + '<p>' + label + '</p>'
			const notes = [
				revision(1, 'base', body('old'), ''),
				revision(2, 'a', body('left')),
				revision(3, 'b', body('right')),
			]
			expect(mergedDay(notes, day, 'alice').html).toBe(body('left') + body('right'))
		}
	})

	const picture = (id: number) => `<img src="/api/v2/tasks/7/attachments/${id}">`

	it('combines ordered image runs and one text edit at the ends of a shared paragraph', () => {
		const block = (content: string) => '<p class="summary">' + content + '</p>'
		const original = 'old &amp; text'
		const updated = 'new &lt;text&gt;'
		const notes = [
			revision(1, 'base', block(original), ''),
			revision(2, 'a', block(picture(1) + picture(2) + original + picture(3))),
			revision(3, 'b', block(updated)),
			revision(4, 'c', block(picture(2) + picture(4) + updated + picture(5) + picture(6))),
		].reverse()
		const expected = block(picture(1) + picture(2) + picture(4) + updated + picture(3) + picture(5) + picture(6))
		expect(mergedDay(notes, day, 'alice').html).toBe(expected)
		expect(finalProgressNotes(notes)[0].ownProgress).toBe(expected)
	})

	it('keeps separate versions when image placement or the intended text is ambiguous', () => {
		const image = picture(7)
		for (const [base, left, right] of [
			['<p>old</p>', '<p>one' + image + '</p>', '<p>two</p>'],
			['<p>old</p>', '<p>o' + image + 'ld</p>', '<p>new</p>'],
			['<p>old</p>', '<p>' + image + '</p>', '<p>new</p>'],
			['<p>old</p>', '<p class="new">' + image + 'old</p>', '<p>new</p>'],
			['<p>old</p>', '<p>' + image + '<strong>old</strong></p>', '<p>new</p>'],
			['<p><em>old</em></p>', '<p>' + image + 'old</p>', '<p>new</p>'],
		]) {
			const notes = [revision(1, 'base', base, ''), revision(2, 'a', left), revision(3, 'b', right)]
			expect(mergedDay(notes, day, 'alice').html).toBe(left + right)
		}
	})

	it('merges three independent edits without restoring stale paragraphs or duplicating the common middle', () => {
		const original = paragraphs('Old-A', 'Same', 'Old-B', 'Old-C')
		const notes = [
			revision(1, 'base', original, ''),
			revision(2, 'a', paragraphs('New-A', 'Same', 'Old-B', 'Old-C')),
			revision(3, 'b', paragraphs('Old-A', 'Same', 'New-B', 'Old-C')),
			revision(4, 'c', paragraphs('Old-A', 'Same', 'Old-B', 'New-C')),
			revision(5, 'd', original),
			revision(6, 'other', paragraphs('Bob'), 'base', '02.000', 'bob'),
		].reverse()
		const expected = paragraphs('New-A', 'Same', 'New-B', 'New-C')
		expect(finalProgressNotes(notes).map(note => note.ownProgress)).toEqual([paragraphs('Bob'), expected])
		const edit = mergedDay(notes, day, 'alice')
		expect(edit.html).toBe(expected)
		expect(edit.siblings).toEqual(['a', 'b', 'c'])
		expect(edit.teamId).toBe('d')
		expect(mergedDay(notes, day, 'bob').html).toBe(paragraphs('Bob'))
	})

	it.each([
		{scenario: 'one shared change and adjacent independent edits', branches: [['X', 'Y', 'C'], ['W', 'B', 'Z']], expected: ['X', 'W', 'Y', 'Z']},
		{scenario: 'two equal spans remain in branch order', branches: [['X', 'Y', 'C'], ['W', 'V', 'C']], expected: ['X', 'Y', 'W', 'V', 'C']},
		{scenario: 'an edit inside a deleted range', branches: [['C'], ['A', 'X', 'C']], expected: ['X', 'C']},
		{scenario: 'an insertion inside a replaced range', branches: [['X', 'Y', 'C'], ['A', 'W', 'B', 'C']], expected: ['X', 'W', 'Y', 'C']},
		{scenario: 'competing edits and an independent edit', branches: [['X', 'B', 'C'], ['Y', 'B', 'C'], ['A', 'B', 'Z']], expected: ['X', 'Y', 'B', 'Z']},
		{scenario: 'deletion and an independent edit', branches: [['B', 'C'], ['A', 'B', 'Z']], expected: ['B', 'Z']},
		{scenario: 'insertions on either side of a replacement', branches: [['A', 'before', 'B', 'C'], ['A', 'X', 'C'], ['A', 'B', 'after', 'C']], expected: ['A', 'before', 'X', 'after', 'C']},
		{scenario: 'changes to the first and last block', branches: [['X', 'B', 'C'], ['A', 'B', 'Z']], expected: ['X', 'B', 'Z']},
	])('applies $scenario at the original block boundaries', ({branches, expected}) => {
		const notes = [
			revision(1, 'base', paragraphs('A', 'B', 'C'), ''),
			...branches.map((body, index) => revision(index + 2, 'branch-' + index, paragraphs(...body))),
		]
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs(...expected))
		expect(finalProgressNotes(notes)[0].progress).toBe(paragraphs(...expected))
	})

	it.each([
		{
			scenario: 'a member edits both ends and another edits the middle',
			base: ['Old-A', 'Same', 'Old-B', 'Old-C'],
			branches: [['New-A', 'Same', 'Old-B', 'New-C'], ['Old-A', 'Same', 'New-B', 'Old-C']],
			expected: ['New-A', 'Same', 'New-B', 'New-C'],
		},
		{
			scenario: 'a deletion and insertion shift the unchanged middle blocks',
			base: ['A', 'B', 'C', 'D', 'E'],
			branches: [['X', 'A', 'B', 'C', 'E'], ['A', 'B', 'Y', 'D', 'E']],
			expected: ['X', 'A', 'B', 'Y', 'E'],
		},
		{
			scenario: 'two branches make the same insertion next to another replacement',
			base: ['A', 'B', 'C', 'D'],
			branches: [['X', 'A', 'B', 'C', 'Y'], ['X', 'A', 'Z', 'C', 'D'], ['W', 'B', 'C', 'D']],
			expected: ['X', 'W', 'Z', 'C', 'Y'],
		},
		{
			scenario: 'a competing replacement spans both edits by one member',
			base: ['A', 'B', 'C', 'D', 'E'],
			branches: [['A', 'X', 'C', 'Z', 'E'], ['A', 'whole', 'E']],
			expected: ['A', 'X', 'C', 'Z', 'whole', 'E'],
		},
		{
			scenario: 'identical repeated paragraphs surround a unique unchanged block',
			base: ['A', 'R', 'R', 'B', 'R', 'R', 'C'],
			branches: [['X', 'R', 'R', 'B', 'R', 'R', 'Y'], ['A', 'R', 'R', 'Z', 'R', 'R', 'C']],
			expected: ['X', 'R', 'R', 'Z', 'R', 'R', 'Y'],
		},
		{
			scenario: 'crossing blocks are a single disputed move, not stable boundaries',
			base: ['A', 'B', 'C', 'D', 'E', 'F', 'G'],
			branches: [['X', 'C', 'B', 'D', 'E', 'Y', 'G'], ['A', 'Q', 'C', 'D', 'Z', 'F', 'G']],
			expected: ['X', 'C', 'B', 'A', 'Q', 'C', 'D', 'Z', 'Y', 'G'],
		},
	])('merges independent ranges when $scenario', ({base, branches, expected}) => {
		const notes = [
			revision(1, 'base', paragraphs(...base), ''),
			...branches.map((body, index) => revision(index + 2, 'branch-' + index, paragraphs(...body))),
		].reverse()
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs(...expected))
		expect(finalProgressNotes(notes)[0].progress).toBe(paragraphs(...expected))
	})

	it.each([
		['AB', 'ABC', 'AXC', 'AXC'],
		['AB', 'ABCD', 'AXC', 'AXCD'],
		['AB', 'ABC', 'AXCD', 'AXCD'],
		['AB', 'DCAB', 'CYB', 'DCYB'],
		['AB', 'CAB', 'DCYB', 'DCYB'],
		['AB', 'ABDC', 'AXC', 'AXDC'],
		['AB', 'CDAB', 'CYB', 'CDYB'],
		['AB', 'CAB', 'CYB', 'CYB'],
		['AB', 'AXB', 'YXB', 'YXB'],
		['AB', 'ABC', 'AXCC', 'AXCC'],
		['AB', 'CAB', 'AXC', 'CAXC'],
		['A', 'CAD', 'CXD', 'CXD'],
	])('keeps a shared insertion once in %s from %s and %s', (base, left, right, expected) => {
		for (const [a, b] of [[left, right], [right, left]]) {
			const notes = [
				revision(1, 'base', paragraphs(...base), ''),
				revision(2, 'a', paragraphs(...a)),
				revision(3, 'b', paragraphs(...b)),
			]
			expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs(...expected))
			expect(finalProgressNotes(notes)[0].progress).toBe(paragraphs(...expected))
		}
	})

	const photoA = '<img src="/api/v2/tasks/4/attachments/18">'
	const photoB = '<img src="/api/v2/tasks/4/attachments/19">'
	it.each([
		['A<br>B', 'X<br>B', 'A<br>Y', 'X<br>Y'],
		['A<br><br>B', ' X &amp; Y <br><br>B', 'A<br><br>Z', ' X &amp; Y <br><br>Z'],
		['A' + photoA, 'X' + photoA, 'A', 'X'],
		['A' + photoA + 'B', 'X' + photoA + 'B', 'A' + photoA + 'Y', 'X' + photoA + 'Y'],
		['A' + photoA, 'X' + photoA, 'A' + photoA + photoB, 'X' + photoA + photoB],
		['A<br>B', 'X<br>B', 'Y<br>B', ''],
		['A<br>B', 'B<br>A', 'X<br>B', ''],
		['A<br>B', 'X<br>B', 'A<br>B<br>C', 'X<br>B<br>C'],
		['A<br>B', 'A<br>X<br>B', 'A<br>Y', 'A<br>X<br>Y'],
		['A', 'A<br>B', 'X', 'X<br>B'],
		['A<br>B<br>C', 'A<br>C', 'X<br>B<br>C', 'X<br>C'],
		['A<br>B', 'A<br>' + photoA + '<br>B', 'X<br>B', 'X<br>' + photoA + '<br>B'],
		['A<br>B', 'A<br><br>B', 'A<br>Y', 'A<br><br>Y'],
		['A<br>B', 'X<br>B', 'A<br>Z<br>Y', ''],
		['A<br>B', 'A', 'A<br>Y', ''],
		['A<br>B', 'A<br>X<br>B', 'A<br>Y<br>B', ''],
		['A<br>A', 'A<br>A<br>B', 'Y<br>A', ''],
		['A<br>B', '<em>X</em><br>B', 'A<br>Y', ''],
		['A<br>B', '<br>B', 'A<br>', ''],
		['A' + photoA, 'A' + photoB, 'A', ''],
	])('aligns only independent inline changes in %s from %s and %s', (base, left, right, merged) => {
		const notes = [
			revision(1, 'base', paragraphs(base), ''),
			revision(2, 'a', paragraphs(left)),
			revision(3, 'b', paragraphs(right)),
		].reverse()
		const expected = merged ? paragraphs(merged) : paragraphs(left, right)
		expect(mergedDay(notes, day, 'alice').html).toBe(expected)
		expect(finalProgressNotes(notes)[0].progress).toBe(expected)
	})

	it.each(['012', '021', '102', '120', '201', '210'])('retains the order of independent additions from %s', order => {
		const changes = [...order].map(digit => 'Top' + digit + '<br>A<br>B<br>End' + digit)
		const notes = [
			revision(1, 'base', paragraphs('A<br>B'), ''),
			...changes.map((value, i) => revision(i + 2, 'edit-' + i, paragraphs(value))),
		].reverse()
		const lines = (prefix: string) => [...order].map(digit => prefix + digit).join('<br>')
		const expected = paragraphs(lines('Top') + '<br>A<br>B<br>' + lines('End'))
		expect(mergedDay(notes, day, 'alice').html).toBe(expected)
		expect(finalProgressNotes(notes)[0].progress).toBe(expected)
	})

	it('keeps both alternatives but shows the same moved image just once', () => {
		const notes = [
			revision(1, 'base', paragraphs('A' + photoA + '<br>B'), ''),
			revision(2, 'a', paragraphs('X' + photoA + '<br>B')),
			revision(3, 'b', paragraphs('A<br>B<br>' + photoA)),
		]
		const expected = paragraphs('X' + photoA + '<br>B', 'A<br>B<br>')
		expect(mergedDay(notes, day, 'alice').html).toBe(expected)
		expect(finalProgressNotes(notes)[0].progress).toBe(expected)
	})

	it.each(['012', '021', '102', '120', '201', '210'])('keeps three independent line edits in order %s', order => {
		const changes = ['X<br>B<br>C', 'A<br>C', 'A<br>B<br>C<br>D']
		const notes = [
			revision(1, 'base', paragraphs('A<br>B<br>C'), ''),
			...[...order].map((digit, i) => revision(i + 2, 'edit-' + i, paragraphs(changes[Number(digit)]))),
		]
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs('X<br>C<br>D'))
		expect(finalProgressNotes(notes)[0].progress).toBe(paragraphs('X<br>C<br>D'))
	})

	it('uses branch order inside an overlapping range and applies edits outside the range once', () => {
		const notes = [
			revision(1, 'base', paragraphs('A', 'B', 'C', 'D', 'E', 'F'), ''),
			revision(2, 'a', paragraphs('A', 'B', 'CD', 'E', 'F')),
			revision(3, 'b', paragraphs('A', 'BC', 'D', 'E', 'F')),
			revision(4, 'c', paragraphs('A', 'B', 'C', 'D', 'E', 'Z')),
		]
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs('A', 'B', 'CD', 'BC', 'D', 'E', 'Z'))
	})

	it('uses the nearest common ancestor despite transitive parents, redundant parent ids and clock skew', () => {
		const notes = [
			revision(1, 'first', paragraphs('initial'), '', '55.000'),
			revision(2, 'older', paragraphs('outdated'), 'first', '45.000'),
			revision(3, 'base', paragraphs('A', 'B', 'C'), 'older,first', '30.000'),
			revision(4, 'intermediate', paragraphs('earlier', 'B', 'C'), 'base,older'),
			revision(5, 'a', paragraphs('X', 'B', 'C'), 'intermediate,first', '02.000'),
			revision(6, 'b', paragraphs('A', 'B', 'Z'), 'base,older,first', '03.000'),
		]
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs('X', 'B', 'Z'))
	})

	it('preserves references and one common image between the changed paragraphs', () => {
		const image = '<p><img src="/api/v2/tasks/7/attachments/6"></p>'
		const quote = serializeProgressReferences([{id: 'r0123456789abcdef0123456789abcdef', taskId: 7, date: '2026-12-15', commentIds: [55], html: '<p>quote</p>'}])
		const notes = [
			revision(1, 'base', paragraphs('A') + image + paragraphs('B') + quote, ''),
			revision(2, 'a', paragraphs('X') + image + paragraphs('B') + quote),
			revision(3, 'b', paragraphs('A') + image + paragraphs('Y') + quote),
		]
		const merged = mergedDay(notes, day, 'alice')
		expect(merged.html).toBe(paragraphs('X') + image + paragraphs('Y'))
		expect(merged.references).toHaveLength(1)
		expect(finalProgressNotes(notes)[0].progress).toBe(merged.html + quote)
	})

	it('keeps the conservative merge when the origin is ambiguous, missing or mixed with bare text', () => {
		const before = paragraphs('A', 'B', 'C')
		const left = paragraphs('X', 'B', 'C')
		const right = paragraphs('A', 'B', 'Z')
		for (const [parents, html] of [['one,two', before], ['missing', before], ['one', 'plain' + before]]) {
			const notes = [
				revision(1, 'one', html, ''),
				revision(2, 'two', before, ''),
				revision(3, 'a', left, parents),
				revision(4, 'b', right, parents),
			].filter(note => parents.includes('two') || note.id !== 2).filter(note => parents.includes('one') || note.id !== 1)
			expect(mergedDay(notes, day, 'alice').html).toBe(left + right)
		}
	})

	it('never discards every nonempty branch when independent deletions cover the entire base', () => {
		const notes = [
			revision(1, 'base', paragraphs('A', 'B'), ''),
			revision(2, 'a', paragraphs('A')),
			revision(3, 'b', paragraphs('B')),
		]
		expect(mergedDay(notes, day, 'alice').html).toBe(paragraphs('A', 'B'))
	})

	it('does not combine versions by foreign authors, dates or numeric references', () => {
		for (const foreign of [
			revision(1, 'base', '<p>bob</p>', '', '00.000', 'bob'),
			{...revision(1, 'base', '<p>yesterday</p>', ''), comment: revision(1, 'base', '<p>yesterday</p>', '').comment.replace(day, '2026-12-15')},
		]) {
			const notes = [foreign, revision(2, 'a', '<p>unrelated</p>'), revision(3, 'b', '<p>final</p>')]
			expect(mergedDay(notes, day, 'alice').html).toBe('<p>final</p>')
		}
		const numeric = ['a', 'b'].map((key, i) => {
			const row = revision(i + 2, key, '<p>' + key + '</p>', '')
			return {...row, comment: row.comment.replace('<h3 ', '<h3 data-tasktrace-merged="1" ')}
		})
		expect(mergedDay(numeric, day, 'alice').html).toBe('<p>b</p>')
	})
})
