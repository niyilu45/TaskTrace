import {describe, expect, it} from 'vitest'
import {mergeOutstandingNote, mergeOutstandingPictures} from './mergeOutstandingNote'

const p = (...lines: string[]) => lines.map(line => `<p>${line}</p>`).join('')
const image = (id: number) => `<img src="/api/v1/tasks/42/attachments/${id}">`

describe('independent outstanding note edits', () => {
	it('retains a remote insertion and an inline picture at their original position', () => {
		const base = p('A', 'B', 'C')
		const mine = p('Mine', 'B', 'C')
		const live = p('A', '插入' + image(1), 'B', '前' + image(2) + '后')
		const expected = p('Mine', '插入' + image(1), 'B', '前' + image(2) + '后')
		expect(mergeOutstandingNote(base, mine, live)).toBe(expected)
		expect(mergeOutstandingNote(base, live, mine)).toBe(expected)
	})

	it('incorporates leading and trailing images and only one distinct text edit', () => {
		const base = p('A &amp; B')
		const mine = p(image(7) + 'A &amp; B')
		const live = p('Revised &amp; corrected' + image(8))
		const expected = p(image(7) + 'Revised &amp; corrected' + image(8))
		expect(mergeOutstandingNote(base, mine, live)).toBe(expected)
		expect(mergeOutstandingNote(base, mine, expected)).toBe(expected)
	})

	it('keeps both additions to the same edge once, including on retry', () => {
		const mine = p('A' + image(8)), live = p('A' + image(9))
		const expected = p('A' + image(9) + image(8))
		expect(mergeOutstandingNote(p('A'), mine, live)).toBe(expected)
		expect(mergeOutstandingNote(p('A'), mine, expected)).toBe(expected)
	})

	it('combines complete added blocks without restoring deleted paragraphs', () => {
		const base = p('A', 'B', 'C')
		expect(mergeOutstandingNote(base, p('A', 'C'), base + image(5))).toBe(p('A', 'C') + image(5))
		expect(mergeOutstandingNote(base, base + p('D'), base + p('D', 'E'))).toBe(base + p('D', 'E'))
	})

	it.each([
		['two replacements', p('A'), p('B'), p('C')],
		['edit and deletion', p('A', 'B'), p('A'), p('A', 'C')],
		['ambiguous reorder', p('A', 'B', 'C'), p('B', 'A', 'C'), p('A', 'B', 'Y')],
		['repeated text', p('A', 'A'), p('X', 'A'), p('A', 'Y')],
		['same image at different anchors', p('A'), p('A' + image(1)), p(image(1) + 'A')],
		['picture within a word', p('ABC'), p('A' + image(1) + 'BC'), p('Changed')],
		['bare text', 'A', p('X'), p('Y')],
		['competing additions to a blank note', '', p('X'), p('Y')],
		['complementary deletions', p('A', 'B'), p('A'), p('B')],
		['partial overlap', p('A'), p('A', 'B', 'C'), p('A', 'C', 'D')],
	])('requires review for %s', (_label, base, mine, live) => {
		expect(mergeOutstandingNote(base, mine, live)).toBeUndefined()
	})

	it('accepts append-only gallery additions and never guesses about removals or reordering', () => {
		const key = (value: string) => value
		const base = ['a', 'b'], mine = [...base, 'x'], live = [...base, 'y']
		const merged = [...base, 'y', 'x']
		expect(mergeOutstandingPictures(base, mine, live, key)).toEqual(merged)
		expect(mergeOutstandingPictures(base, mine, merged, key)).toEqual(merged)
		expect(mergeOutstandingPictures(base, mine, ['a'], key)).toBeUndefined()
		expect(mergeOutstandingPictures(base, mine, ['b', 'a'], key)).toBeUndefined()
	})
})
