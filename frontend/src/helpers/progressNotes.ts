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
		if (record.parsed.teamId) byTeam.set(record.parsed.teamId, record)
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
	const common = new Set(shared)
	const included = new Set([latest.teamId])
	const result = [latest]
	for (const candidate of heads.slice(1)) {
		if (!candidate.teamId || included.has(candidate.teamId)) continue
		const parents = ancestors(candidate)
		if (![...parents].some(id => shared.has(id))) continue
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
	if (body.childNodes.length !== body.children.length) return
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

// Each branch changes one interval in the original block coordinates. Apply
// independent edits once. Only competing intervals need alternative versions.
function mergeAgainstBase(base: string[], branches: string[][]) {
	const changes = branches.map((blocks, order) => {
		const {start, tail} = commonEdges([base, blocks])
		return {order, start, end: base.length - tail, replacement: blocks.slice(start, blocks.length - tail)}
	}).filter(change => change.start !== change.end || change.replacement.length > 0)
		.sort((a, b) => a.start - b.start || a.end - b.end || a.order - b.order)

	const result: string[] = []
	let cursor = 0
	for (let i = 0; i < changes.length;) {
		const {start, replacement} = changes[i]
		let end = changes[i].end
		let next = i + 1
		while (next < changes.length && changes[next].start < end) {
			end = Math.max(end, changes[next].end)
			next++
		}
		result.push(base.slice(cursor, start).join(''))
		if (next === i + 1) {
			result.push(replacement.join(''))
		} else {
			const options = new Map<string, string[]>()
			for (const change of changes.slice(i, next).sort((a, b) => a.order - b.order)) {
				const blocks = [...base.slice(start, change.start), ...change.replacement, ...base.slice(change.end, end)]
				options.set(blocks.join(''), blocks)
			}
			result.push(mergeAlternatives([...options.values()]))
		}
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
	return (original && mergeAgainstBase(original, blocks)) || mergeAlternatives(blocks)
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
	const entries = notes.map(raw => ({raw, ...readProgressNote(raw)}))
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
		if (!activeIds.has(note.id)) continue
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
