import type {TaskComment} from '@/client/generated'
import {splitProgressReferences, normalizeProgressReferences, serializeProgressReferences} from './progressReferences'
import {readTeamCommentMarker, stripTeamCommentMarkers} from './tasktraceTeam'
import {teamMemberKey} from './tasktraceTeamMembers'
import {deduplicateHtmlImages} from './tasktraceImages'
import {isOutstandingComment, isOutstandingActivity} from './tasktraceCommentTypes'

// A history is consumed by progress, backlinks, filters and summaries. Reuse
// parsing while the exact record fields are unchanged; WeakMap entries disappear
// with their history, and an in-place edit must never reuse an older result.
const parsedNotes = new WeakMap<TaskComment, {fields: unknown[], value: ReturnType<typeof parseRecord>}>()
function readProgressNote(note: TaskComment) {
	const fields = [note.comment, note.id, note.created, note.author?.username, note.author?.name]
	const cached = parsedNotes.get(note)
	if (cached && fields.every((value, index) => value === cached.fields[index])) return cached.value
	const value = parseRecord(note)
	parsedNotes.set(note, {fields, value})
	return value
}
function copyParsedNote(parsed: ReturnType<typeof parseRecord>['parsed']) {
	return {...parsed, references: parsed.references.map(reference => ({...reference, commentIds: [...reference.commentIds]}))}
}
export function parseProgressNote(note: TaskComment) {
	return copyParsedNote(readProgressNote(note).parsed)
}
function parseRecord(note: TaskComment) {
	// Parse in an inert document; all returned HTML is sanitized by ReadonlyRichText before rendering.
	const doc = new DOMParser().parseFromString(note.comment || '', 'text/html')
	const outstandingRecord = isOutstandingComment(note.comment || '', doc) || isOutstandingActivity(note.comment || '', doc)
	const heading = doc.body.querySelector('h3')
	const merged = (name: string) => (heading?.getAttribute(name) || '').split(',').map(value => value.trim()).filter(Boolean)
	const mergedIds = merged('data-tasktrace-merged')
	const mergedTeamIds = merged('data-tasktrace-team-merged')
	const match = heading?.textContent?.trim().match(/^每日进展\s*[·:：]\s*(\d{4}-\d{2}-\d{2})$/)
	const created = new Date(note.created || '')
	const fallback = Number.isNaN(+created) ? '日期未知' : `${created.getFullYear()}-${String(created.getMonth() + 1).padStart(2, '0')}-${String(created.getDate()).padStart(2, '0')}`
	const candidate = match?.[1]
	const parsedDate = candidate ? new Date(candidate + 'T00:00:00Z') : null
	const validDate = parsedDate && !Number.isNaN(+parsedDate) && parsedDate.toISOString().slice(0, 10) === candidate
	const date = validDate ? candidate! : fallback
	let outstanding = ''
	if (match) {
		heading?.remove()
		const label = Array.from(doc.body.querySelectorAll('p')).find(p => p.textContent?.trim() === '遗留问题 / 下一步' && p.querySelector('strong'))
		if (label) {
			const content = label.nextElementSibling
			if (content?.tagName === 'P') { outstanding = content.innerHTML; content.remove() }
			label.remove()
		}
	}
	const progress = stripTeamCommentMarkers(doc.body.innerHTML)
	const {html: ownProgress, references} = splitProgressReferences(progress)
	const fallbackAuthor = note.author?.username || note.author?.name || ''
	const teamMarker = readTeamCommentMarker(note.comment || '')
	return {outstandingRecord, mergedIds, mergedTeamIds, parsed: {id: note.id, date, daily: !!match, progress, ownProgress, references, outstanding, author: teamMarker?.author || fallbackAuthor, teamId: teamMarker?.id || '', created: Number.isNaN(+created) ? 0 : +created}}
}

function progressAuthorKey(author: string) {
	return teamMemberKey(author) || author.trim().toLocaleLowerCase()
}

type ProgressNote = ReturnType<typeof parseProgressNote>

function compareCreated(a: ProgressNote, b: ProgressNote) {
	if (a.created !== b.created) return a.created - b.created
	// Imported database ids reflect arrival order, not which revision is newer.
	if (a.teamId && b.teamId && a.teamId !== b.teamId) return a.teamId < b.teamId ? -1 : 1
	return (a.id || 0) - (b.id || 0)
}

function lineage(note: ProgressNote) {
	return note.date + '\u0000' + progressAuthorKey(note.author)
}

function revisionIndex(history: TaskComment[]) {
	const byTeam = new Map<string, ReturnType<typeof readProgressNote>>()
	for (const raw of history) {
		const record = readProgressNote(raw)
		if (record.parsed.teamId && (!raw.progress_archived || !byTeam.has(record.parsed.teamId))) byTeam.set(record.parsed.teamId, record)
	}
	return byTeam
}

// Two live heads descended from the same shared revision carry independent
// edits. Legacy versions with no such evidence keep their last-version rule.
// Known foreign dates/authors are never ancestors, even if a marker is stale.
function concurrentHeads(heads: ProgressNote[], index: ReturnType<typeof revisionIndex>) {
	const latest = heads[0]
	if (heads.length < 2 || !latest.teamId) return {heads: [latest]}
	const key = lineage(latest)
	const ancestors = (head: ProgressNote) => {
		const pending = new Set(index.get(head.teamId)?.mergedTeamIds)
		const seen = new Set<string>()
		for (const id of pending) {
			if (id === head.teamId) continue
			const row = index.get(id)
			if (row && (!row.parsed.daily || lineage(row.parsed) !== key)) continue
			seen.add(id)
			if (row) for (const parent of row.mergedTeamIds) pending.add(parent)
		}
		return seen
	}
	const shared = ancestors(latest)
	if (!shared.size) return {heads: [latest]}
	// A fresh first save after deletion and an offline edit of the removed
	// version have no shared id. Keep both only with evidence on both sides.
	const origin = 'tasktrace-empty-day-v1'
	const missingParent = (ids: Set<string>) => [...ids].some(id => id !== origin && !index.has(id))
	const latestMissing = missingParent(shared)
	const common = new Set(shared)
	const included = new Set([latest.teamId])
	const result = [latest]
	for (const candidate of heads.slice(1)) {
		if (!candidate.teamId || included.has(candidate.teamId)) continue
		const parents = ancestors(candidate)
		const afterDeletion = (shared.has(origin) && missingParent(parents)) || (latestMissing && parents.has(origin))
		if (!afterDeletion && ![...parents].some(id => shared.has(id))) continue
		for (const id of common) if (!parents.has(id)) common.delete(id)
		included.add(candidate.teamId)
		result.push(candidate)
	}
	// Edits carry both their source and older versions it superseded. A unique
	// remaining ancestor is the only safe baseline, regardless of its timestamp.
	const nearest = new Set(common)
	for (const id of common) {
		for (const parent of index.get(id)?.mergedTeamIds || []) nearest.delete(parent)
	}
	const source = nearest.size === 1 ? index.get([...nearest][0]) : undefined
	const base = source?.parsed.daily && !source.outstandingRecord && lineage(source.parsed) === key
		? source.parsed.ownProgress : undefined
	return {heads: result.reverse(), base}
}

function progressBlocks(html: string) {
	const {body} = new DOMParser().parseFromString(html, 'text/html')
	for (const node of body.childNodes) {
		if (node.nodeType === Node.ELEMENT_NODE) continue
		// Formatting inserted by HTML editors between paragraphs is not a user edit.
		if (node.nodeType === Node.TEXT_NODE && !/[^ \t\n\r\f]/.test(node.nodeValue || '') &&
			node.previousSibling?.nodeName === 'P' && node.nextSibling?.nodeName === 'P') continue
		return
	}
	return Array.from(body.children, element => element.outerHTML)
}

function commonEdges(blocks: string[][]) {
	const first = blocks[0]
	const length = Math.min(...blocks.map(group => group.length))
	let start = 0, tail = 0
	while (start < length && blocks.every(group => group[start] === first[start])) start++
	while (start + tail < length && blocks.every(group => group[group.length - 1 - tail] === first[first.length - 1 - tail])) tail++
	return {start, tail}
}

function mergeAlternatives(blocks: string[][]) {
	const {start, tail} = commonEdges(blocks)
	const first = blocks[0]
	return first.slice(0, start).join('') +
		blocks.map(group => group.slice(start, group.length - tail).join('')).join('') +
		first.slice(first.length - tail).join('')
}

type BlockChange = {order: number, start: number, end: number, replacement: string[]}

function uniquePositions(blocks: string[], start: number, end: number) {
	const positions = new Map<string, number>()
	for (let i = start; i < end; i++) positions.set(blocks[i], positions.has(blocks[i]) ? -1 : i)
	return positions
}

// Only split at blocks that occur once on each side and cross no other
// match. A moved or repeated paragraph is not a safe boundary for an edit.
function branchChanges(base: string[], branch: string[], order: number) {
	const {start, tail} = commonEdges([base, branch])
	const end = base.length - tail, branchEnd = branch.length - tail
	if (start === end || start === branchEnd) {
		return start === end && start === branchEnd ? [] : [{order, start, end, replacement: branch.slice(start, branchEnd)}]
	}
	const before = uniquePositions(base, start, end)
	const after = uniquePositions(branch, start, branchEnd)
	const matches: {from: number, to: number, stable: boolean}[] = []
	let maxLeft = -1
	for (const [block, from] of before) {
		const to = after.get(block)
		if (from < 0 || to === undefined || to < 0) continue
		matches.push({from, to, stable: to > maxLeft})
		maxLeft = Math.max(maxLeft, to)
	}
	let minRight = branchEnd
	for (let i = matches.length - 1; i >= 0; i--) {
		const match = matches[i]
		if (match.to >= minRight) match.stable = false
		minRight = Math.min(minRight, match.to)
	}

	const changes: BlockChange[] = []
	let a = start, b = start
	matches.push({from: end, to: branchEnd, stable: true})
	for (const {from, to, stable} of matches) {
		if (!stable) continue
		let x = from, y = to
		while (a < x && b < y && base[a] === branch[b]) { a++; b++ }
		while (a < x && b < y && base[x - 1] === branch[y - 1]) { x--; y-- }
		if (a < x || b < y) changes.push({order, start: a, end: x, replacement: branch.slice(b, y)})
		a = from + 1
		b = to + 1
	}
	return changes
}

// Cut a run only where another change starts or ends. Equal ranges stay
// together so two competing multi-paragraph rewrites keep their own order.
function splitParagraphRuns(base: string[], branches: string[][], changes: BlockChange[]) {
	const boundaries = new Set(changes.flatMap(change => [change.start, change.end]))
	const original = uniquePositions(base, 0, base.length)
	const positions = branches.map(branch => uniquePositions(branch, 0, branch.length))
	const paragraph = (block: string) => /^<p[ >]/.test(block) && block.endsWith('</p>')
	return changes.flatMap(change => {
		const {start, end, order, replacement} = change
		if (end - start < 2 || (replacement.length && replacement.length !== end - start)) return [change]
		const edited = positions[order]
		for (let i = start; i < end; i++) {
			const before = base[i], after = replacement[i - start]
			if (!paragraph(before) || original.get(before) !== i || edited.has(before)) return [change]
			if (after && (!paragraph(after) || edited.get(after) === -1 || original.has(after))) return [change]
		}
		const parts: BlockChange[] = []
		let from = start
		for (let i = start + 1; i <= end; i++) {
			if (!boundaries.has(i)) continue
			parts.push({order, start: from, end: i, replacement: replacement.slice(from - start, i - start)})
			from = i
		}
		return parts
	})
}

// The only unambiguous inline image anchors are the two ends of a single
// plain text node. Leave formatting, internal images and changed tags intact.
function paragraphParts(block: string) {
	const p = new DOMParser().parseFromString(block, 'text/html').body.firstElementChild
	if (p?.tagName !== 'P') return
	const before: Node[] = [], after: Node[] = []
	let text: string | undefined
	for (const node of p.childNodes) {
		if (node.nodeName === 'IMG') {
			const images = text === undefined ? before : after
			images.push(node)
		} else if (node.nodeType === Node.TEXT_NODE && text === undefined) {
			text = node.textContent || ''
		} else return
	}
	if (!text?.trim()) return
	return {shell: p.cloneNode(false) as Element, text, before, after}
}

function combineEdgeImages(base: string, options: string[][]) {
	if (!options.some(blocks => blocks[0]?.includes('<img')) || options.some(blocks => blocks.length !== 1)) return
	const source = paragraphParts(base)
	if (!source || source.before.length || source.after.length) return
	let text = source.text
	const before: Node[] = [], after: Node[] = []
	for (const [block] of options) {
		const part = paragraphParts(block)
		if (!part || part.shell.outerHTML !== source.shell.outerHTML) return
		if (part.text !== source.text) {
			if (text !== source.text && text !== part.text) return
			text = part.text
		}
		before.push(...part.before)
		after.push(...part.after)
	}
	source.shell.append(...before, text, ...after)
	return source.shell.outerHTML
}

// One broad edit can overlap several smaller changes from another branch.
// Rebuild each branch once across the whole overlap in its original order.
function competingChanges(base: string[], start: number, end: number, group: BlockChange[]) {
	const options = new Map<string, string[]>()
	group.sort((a, b) => a.order - b.order)
	for (let i = 0; i < group.length;) {
		const order = group[i].order
		const blocks: string[] = []
		let cursor = start
		while (i < group.length && group[i].order === order) {
			const change = group[i++]
			while (cursor < change.start) blocks.push(base[cursor++])
			for (const block of change.replacement) blocks.push(block)
			cursor = change.end
		}
		while (cursor < end) blocks.push(base[cursor++])
		options.set(blocks.join(''), blocks)
	}
	const variants = [...options.values()]
	if (end === start + 1) {
		const merged = combineEdgeImages(base[start], variants)
		if (merged) return merged
	}
	return mergeAlternatives(variants)
}

function mergeAgainstBase(base: string[], branches: string[][]) {
	const runs = branches.flatMap((branch, order) => branchChanges(base, branch, order))
	const changes = splitParagraphRuns(base, branches, runs)
		.sort((a, b) => a.start - b.start || a.end - b.end || a.order - b.order)

	const result: string[] = []
	let cursor = 0
	for (let i = 0; i < changes.length;) {
		const {start, replacement} = changes[i]
		let end = changes[i].end
		let next = i + 1
		while (next < changes.length) {
			const candidate = changes[next]
			const sameInsertion = start === end && candidate.start === start && candidate.end === end
			if (!sameInsertion && candidate.start >= end) break
			end = Math.max(end, candidate.end)
			next++
		}
		result.push(base.slice(cursor, start).join(''))
		result.push(next === i + 1 ? replacement.join('') : competingChanges(base, start, end, changes.slice(i, next)))
		cursor = end
		i = next
	}
	result.push(base.slice(cursor).join(''))
	return result.join('')
}

// Compare complete top-level blocks, never slices of HTML or repeated lines
// within a single revision. Keep bare text and complex markup intact.
function mergeBranchBodies(heads: ProgressNote[], base?: string) {
	const bodies = [...new Set(heads.map(note => note.ownProgress))]
	if (bodies.length === 1) return bodies[0]
	const blocks: string[][] = []
	for (const html of bodies) {
		const branch = progressBlocks(html)
		if (!branch) return bodies.join('')
		blocks.push(branch)
	}
	const original = base === undefined ? undefined : progressBlocks(base)
	// Complementary deletions can otherwise turn nonempty branches into a blank day.
	return (original?.length && mergeAgainstBase(original, blocks)) || mergeAlternatives(blocks)
}

// Input is newest first. Display one combined row per author/day. The
// individual source comments stay intact for audit history and future edits.
function visibleRevisions(notes: ProgressNote[], history: TaskComment[], keepLocal = false) {
	const groups = new Map<string, ProgressNote[]>()
	for (const note of notes) {
		if (!note.daily || (keepLocal && !note.teamId)) continue
		const key = lineage(note)
		const group = groups.get(key)
		if (group) group.push(note)
		else groups.set(key, [note])
	}
	let index: ReturnType<typeof revisionIndex> | undefined
	const siblings: string[] = []
	const visible: ProgressNote[] = []
	for (const note of notes) {
		if (!note.daily || (keepLocal && !note.teamId)) {
			visible.push(note)
			continue
		}
		const group = groups.get(lineage(note))!
		if (group[0] !== note) continue
		if (group.length === 1 || !note.teamId) {
			visible.push(note)
			continue
		}
		const {heads, base} = concurrentHeads(group, index ??= revisionIndex(history))
		if (heads.length === 1) {
			visible.push(note)
			continue
		}
		for (const head of heads.slice(0, -1)) siblings.push(head.teamId)
		const ownProgress = deduplicateHtmlImages(mergeBranchBodies(heads, base))
		const references = normalizeProgressReferences(heads.flatMap(head => head.references))
		visible.push({...note, ownProgress, references, progress: ownProgress + serializeProgressReferences(references)})
	}
	return {visible, siblings}
}

export function sortProgressNotes(notes: TaskComment[]) {
	// Read the flag before consulting the parse cache: archiving a comment does
	// not change its HTML. An archived ancestor can align live siblings above,
	// but cannot become a head or supersede a surviving branch.
	const entries = notes.filter(raw => !raw.progress_archived).map(raw => ({raw, ...readProgressNote(raw)}))
	const byId = new Map(entries.filter(entry => !!entry.raw.id).map(entry => [entry.raw.id!, entry]))
	const byTeamId = new Map(entries.filter(entry => !!entry.parsed.teamId).map(entry => [entry.parsed.teamId, entry]))
	const absorbed = new Set<number>()
	const absorbedTeam = new Set<string>()
	for (const source of entries) {
		if (!source.parsed.daily) continue
		const lineage = `${source.parsed.date}\u0000${progressAuthorKey(source.parsed.author)}`
		for (const value of source.mergedIds) {
			const id = Number(value)
			const target = byId.get(id)
			// Database ids are device-local. Once the target has a shared identity,
			// only stable team references may absorb it. Otherwise an older revision
			// imported from another computer can hide the newest revision as well.
			const olderLocalRecord = target && !target.parsed.teamId && (target.parsed.created < source.parsed.created || (target.parsed.created === source.parsed.created && id < (source.raw.id || 0)))
			if (id > 0 && olderLocalRecord && target?.parsed.daily && `${target.parsed.date}\u0000${progressAuthorKey(target.parsed.author)}` === lineage) absorbed.add(id)
		}
		for (const id of source.mergedTeamIds) {
			const target = byTeamId.get(id)
			if (id !== source.parsed.teamId && target?.parsed.daily && `${target.parsed.date}\u0000${progressAuthorKey(target.parsed.author)}` === lineage) absorbedTeam.add(id)
		}
	}
	return entries.filter(entry => !absorbed.has(entry.raw.id || 0) && (!entry.parsed.teamId || !absorbedTeam.has(entry.parsed.teamId)))
		.filter(entry => !entry.outstandingRecord)
		.map(entry => copyParsedNote(entry.parsed))
		.sort((a, b) => (b.date === '日期未知' ? '' : b.date).localeCompare(a.date === '日期未知' ? '' : a.date) || compareCreated(b, a))
}

export function finalProgressNotes(notes: TaskComment[]) {
	return visibleRevisions(sortProgressNotes(notes), notes).visible
}

export function limitProgressNotes(notes: ReturnType<typeof sortProgressNotes>, days: number): ReturnType<typeof sortProgressNotes> {
	if (!Number.isSafeInteger(days) || days <= 0) return notes
	const dates = notes.map(note => {
		if (!/^\d{4}-\d{2}-\d{2}$/.test(note.date)) return null
		const parsed = new Date(`${note.date}T00:00:00Z`)
		if (Number.isNaN(+parsed) || parsed.toISOString().slice(0, 10) !== note.date) return null
		// UTC day numbers avoid local daylight-saving changes at month/day boundaries.
		return +parsed / 86400000
	})
	let latest: number | null = null
	for (const date of dates) if (date !== null && (latest === null || date > latest)) latest = date
	if (latest === null) return notes
	const earliest = latest - days + 1
	return notes.filter((_, index) => {
		const date = dates[index]
		return date === null || date >= earliest
	})
}

export type ProgressBacklink = {id: number, date: string, html: string}

export function progressBacklinks(history: TaskComment[]): Record<number, ProgressBacklink[]> {
	const result: Record<number, ProgressBacklink[]> = {}
	for (const note of sortProgressNotes(history)) {
		if (!note.daily || !note.id || !note.references.length) continue
		for (const reference of note.references) {
			for (const sourceId of reference.commentIds) {
				const items = result[sourceId] ||= []
				if (!items.some(item => item.id === note.id)) items.push({id: note.id, date: note.date, html: note.ownProgress})
			}
		}
	}
	for (const items of Object.values(result)) items.sort((a, b) => b.date.localeCompare(a.date) || b.id - a.id)
	return result
}
export function mergedDay(history: TaskComment[], date: string, author?: string) {
	const authorKey = author ? progressAuthorKey(author) : ''
	const notes = sortProgressNotes(history).filter(note => note.daily && note.date === date && (!authorKey || progressAuthorKey(note.author) === authorKey))
	const {visible, siblings} = visibleRevisions(notes, history, !author)
	const primaryNote = notes[0]
	const primary = primaryNote?.id
	const primaryTeamId = primaryNote?.teamId || ''
	const ids = new Set(notes.map(note => note.id).filter((id): id is number => !!id && id !== primary))
	const teamIds = new Set(notes.map(note => note.teamId).filter(id => !!id && id !== primaryTeamId))
	const activeIds = new Set(notes.map(note => note.id))
	for (const note of history) {
		if (note.progress_archived || !activeIds.has(note.id)) continue
		const original = readProgressNote(note)
		for (const id of original.mergedIds) if (Number(id) > 0 && Number(id) !== primary) ids.add(Number(id))
		for (const id of original.mergedTeamIds) if (id !== primaryTeamId) teamIds.add(id)
	}
	const contentNotes = visible.reverse()
	const html = deduplicateHtmlImages(contentNotes.map(note => note.ownProgress).join(''))
	const references = normalizeProgressReferences(contentNotes.flatMap(note => note.references))
	const doc = new DOMParser().parseFromString(html, 'text/html')
	const images = Array.from(doc.querySelectorAll('img')).map(img => img.outerHTML).join('')
	doc.querySelectorAll('img').forEach(img => img.remove())
	doc.querySelectorAll('br').forEach(br => br.replaceWith('\n'))
	doc.querySelectorAll('p,div,li').forEach(el => el.append('\n'))
	return {id: primary, teamId: primaryTeamId, siblings, mergedIds: [...ids], mergedTeamIds: [...teamIds], html, images, text: (doc.body.textContent || '').trim(), references}
}
