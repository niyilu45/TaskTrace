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

	it.each([
		['A<br>B', 'X<br>B', 'A<br>B<br>C', 'X<br>B<br>C'],
		['A<br>B', 'A<br>X<br>B', 'A<br>Y', 'A<br>X<br>Y'],
		['A<br>B<br>C', 'A<br>C', 'X<br>B<br>C', 'X<br>C'],
		['A<br>B', 'A<br>' + image(8) + '<br>B', 'X<br>B', 'X<br>' + image(8) + '<br>B'],
		['A<br>B', 'A' + image(2) + '<br>B', 'Updated<br>B<br>More', 'Updated' + image(2) + '<br>B<br>More'],
		['A<br>B<br>C', image(2) + 'A<br>B<br>C', 'Updated<br>B', image(2) + 'Updated<br>B'],
		['A<br>B', image(2) + 'A<br>B', 'Updated', ''],
		['A<br>B', 'One' + image(2) + '<br>B', 'Two<br>B<br>More', ''],
		['A<br>B', image(2) + 'A<br>B', 'A' + image(2) + '<br>B<br>More', ''],
		['A<br>B', 'A<br>X', 'A<br>Y', ''],
		['A<br>B', 'A', 'A<br>Y', ''],
		['A<br>B', 'A<br>X<br>B', 'A<br>Y<br>B', ''],
	])('merges only independent lines in %s from %s and %s', (base, a, b, expected) => {
		for (const [mine, live] of [[a, b], [b, a]]) {
			const merged = mergeOutstandingNote(p(base), p(mine), p(live))
			expect(merged).toBe(expected ? p(expected) : undefined)
		}
	})

	it('keeps published lines before independent additions, even when the response is retried', () => {
		const base = p('A<br>B')
		const live = p('Top<br>A<br>B<br>Bottom' + image(3))
		const mine = p('Start<br>A<br>B<br>End' + image(4))
		const expected = p('Top<br>Start<br>A<br>B<br>Bottom' + image(3) + '<br>End' + image(4))
		expect(mergeOutstandingNote(base, mine, live)).toBe(expected)
		expect(mergeOutstandingNote(base, mine, expected)).toBe(expected)
		expect(mergeOutstandingNote(base, live, expected)).toBe(expected)
	})

	it.each([
		['A<br>X<br>Y', 'A<br>Y<br>Z'],
		['A<br>X' + image(2), 'A<br>Y' + image(2)],
		['A<br>X', 'A<br><br>Y'],
	])('does not silently combine ambiguous additions %s and %s', (left, right) => {
		expect(mergeOutstandingNote(p('A'), p(left), p(right))).toBeUndefined()
	})

	it('retries a line change with a stable neighboring anchor without duplicating it', () => {
		const original = p('A<br>B<br>C<br>D')
		for (const [mine, expected] of [
			[p('A<br>X<br>B<br>C<br>D'), p('A<br>X<br>B<br>C<br>Y')],
			[p('A<br>C<br>D'), p('A<br>C<br>Y')],
		]) {
			const merged = mergeOutstandingNote(original, mine, p('A<br>B<br>C<br>Y'))
			expect(merged).toBe(expected)
			expect(mergeOutstandingNote(original, mine, expected)).toBe(expected)
		}
		// A replacement next to a resized region with no surviving
		// separator cannot prove whether the other editor deleted B or C.
		expect(mergeOutstandingNote(p('A<br>B<br>C'), p('A<br>C'), p('X<br>C'))).toBeUndefined()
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
