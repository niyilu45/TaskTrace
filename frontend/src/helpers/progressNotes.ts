import type {TaskComment} from '@/client/generated'
import {mergeIndependentLines} from './mergeOutstandingNote'
import {splitProgressReferences, normalizeProgressReferences, serializeProgressReferences} from './progressReferences'
import {readTeamCommentMarker, stripTeamCommentMarkers} from './tasktraceTeam'
import {teamMemberKey} from './tasktraceTeamMembers'
import {attachmentImageKey, deduplicateHtmlImages} from './tasktraceImages'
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

const emptyDayOrigin = 'tasktrace-empty-day-v1'
type Revision = ReturnType<typeof readProgressNote> & {archived: boolean}
type Revisions = Pick<Map<string, Revision>, 'get' | 'has'>

function revisionIndex(history: TaskComment[]) {
	const known = new Map<string, Revision>()
	const groups = new Map<string, Map<string, Revision>>()
	for (const raw of history) {
		const record = readProgressNote(raw)
		const id = record.parsed.teamId
		if (!id) continue
		const entry = {...record, archived: !!raw.progress_archived}
		known.set(id, entry)
		if (!record.parsed.daily || record.outstandingRecord) continue
		const key = lineage(record.parsed)
		let group = groups.get(key)
		if (!group) {
			group = new Map()
			groups.set(key, group)
		}
		if (!raw.progress_archived || !group.has(id)) group.set(id, entry)
	}
	// An imported marker can recur on another date or author. Prefer the
	// matching lineage, but still distinguish foreign parents from missing ones.
	return (key: string): Revisions => ({
		get: id => groups.get(key)?.get(id) ?? known.get(id),
		has: id => known.has(id),
	})
}

// Walk each head once even when a version names both its immediate parents
// and the versions they absorbed. Unknown parents connect edits but provide
// no body. An archived parent can still provide comparison text.
function revisionAncestors(head: ProgressNote, index: Revisions) {
	const key = lineage(head)
	const ids = new Set<string>()
	const active = new Set([head.teamId])
	const stack = [{id: head.teamId, cursor: 0}]
	let cyclic = false
	while (stack.length) {
		const top = stack[stack.length - 1]
		const parent = index.get(top.id)?.mergedTeamIds[top.cursor++]
		if (!parent) {
			active.delete(top.id)
			stack.pop()
			continue
		}
		if (active.has(parent)) {
			cyclic = true
			continue
		}
		if (ids.has(parent)) continue
		const row = index.get(parent)
		if (row && (!row.parsed.daily || row.outstandingRecord || lineage(row.parsed) !== key)) continue
		ids.add(parent)
		if (row) {
			active.add(parent)
			stack.push({id: parent, cursor: 0})
		}
	}
	return {ids, cyclic}
}

type ProgressMergeContext = {
	index: Revisions
	ancestors: (head: ProgressNote) => Set<string>
	groups: number
	exhausted: boolean
}

// Recreate the body the writers saw, applying the same offline grouping at
// every round. Keep one work budget across all branches of the reconstruction.
function commonProgressBody(heads: ProgressNote[], context: ProgressMergeContext, depth: number): string | undefined {
	if (depth > 32 || ++context.groups > 256) {
		context.exhausted = true
		return
	}
	const {index, ancestors} = context
	const common = new Set(ancestors(heads[0]))
	for (const head of heads.slice(1)) {
		const parents = ancestors(head)
		for (const id of common) if (!parents.has(id)) common.delete(id)
		if (!common.size) break
	}
	const nearest = new Set(common)
	for (const id of common) {
		for (const parent of index.get(id)?.mergedTeamIds || []) nearest.delete(parent)
	}
	if (!nearest.size) return
	const parents: ProgressNote[] = []
	for (const id of nearest) {
		const row = index.get(id)
		if (!row || id === emptyDayOrigin) return
		parents.push(row.parsed)
	}
	if (parents.length === 1) return parents[0].ownProgress
	// Only a group that would have appeared together can be a shared
	// baseline. A lost older parent means that display had no comparison
	// text, not that its surviving branches were invisible.
	const connected = connectedProgressHeads(parents.sort((a, b) => compareCreated(b, a)), context)
	if (connected.length !== parents.length) return
	const base = commonProgressBody(connected, context, depth + 1)
	if (context.exhausted) return
	const drafts = groupedProgressBodies(connected, context, depth + 1)
	if (!context.exhausted) return deduplicateHtmlImages(mergeBranchBodies(drafts, base))
}

// A review may have several concurrent edits, as may each of its side
// branches. Only compare group representatives when every revision shared
// across groups was read by two complete groups, with one common reviewer.
function progressReviewGroup(groups: ProgressNote[][], counts: Map<string, number>, context: ProgressMergeContext, total: number) {
	if (groups.length < 3) return
	const first = new Map<string, number>()
	const links = groups.map(() => 0)
	let required = 0
	for (const [i, group] of groups.entries()) {
		const seen = new Set<string>()
		for (const head of group) {
			for (const id of context.ancestors(head)) {
				const count = counts.get(id)
				if (count === 1 || count === total || seen.has(id)) continue
				seen.add(id)
				const other = first.get(id)
				if (other === undefined) {
					first.set(id, i)
					continue
				}
				if (other < 0 || count !== group.length + groups[other].length) return
				first.set(id, -1)
				links[other]++
				links[i]++
				required++
			}
		}
	}
	if (links.every(count => count > 0)) return groups[links.indexOf(required)]?.[0].teamId
}

function mergeReviewedProgress(active: ProgressNote[], groups: ProgressNote[][], reviewId: string, context: ProgressMergeContext, depth: number) {
	const participants = new Set(groups.map(group => group[0].teamId))
	const writers = active.filter(head => participants.has(head.teamId))
	const review = writers.find(head => head.teamId === reviewId)
	if (!review || !progressBlocks(review.ownProgress)?.length) return

	const alternatives: ProgressNote[] = []
	const reviewer = writers.indexOf(review)
	for (const [i, other] of writers.entries()) {
		if (other === review) continue
		const pair = i < reviewer ? [other, review] : [review, other]
		const previous = commonProgressBody(pair, context, depth + 1)
		if (context.exhausted || !previous || !progressBlocks(previous)?.length) return
		alternatives.push({...other, ownProgress: deduplicateHtmlImages(mergeBranchBodies(pair, previous))})
	}
	const ownProgress = deduplicateHtmlImages(mergeBranchBodies(alternatives, review.ownProgress))
	const rest = new Set(writers.slice(1))
	return active.filter(head => !rest.has(head)).map(head => head === writers[0] ? {...head, ownProgress} : head)
}

function groupedProgressBodies(active: ProgressNote[], context: ProgressMergeContext, depth: number) {
	if (active.length < 3 || context.exhausted) return active
	// Group by versions seen by more than one writer, but not all of them.
	// A reviewer may also have seen a private branch. It contributes text,
	// but must not separate the reviewer from the writers of a shared edit.
	const counts = new Map<string, number>()
	for (const head of active) {
		for (const id of context.ancestors(head)) counts.set(id, (counts.get(id) || 0) + 1)
	}
	function sharedBySome(id: string) {
		const count = counts.get(id) || 0
		return count > 1 && count < active.length
	}
	const groups = new Map<string, ProgressNote[]>()
	for (const head of active) {
		const history = context.ancestors(head)
		const forks = [...history].filter(id => sharedBySome(id) &&
			!context.index.get(id)?.mergedTeamIds.some(earlier => history.has(earlier) && sharedBySome(earlier)))
		if (!forks.length) continue
		const key = JSON.stringify(forks.sort())
		const group = groups.get(key)
		if (group) group.push(head)
		else groups.set(key, [head])
	}
	const branches = [...groups.values()]
	let reviewer = progressReviewGroup(branches, counts, context, active.length)
	const combined = new Map<ProgressNote, string | null>()
	for (const group of branches) {
		if (group.length < 2 || group.length === active.length) continue
		const previous = commonProgressBody(group, context, depth + 1)
		if (context.exhausted) return active
		if (!previous) {
			reviewer = undefined
			continue
		}
		const parts = groupedProgressBodies(group, context, depth + 1)
		if (context.exhausted) return active
		combined.set(group[0], deduplicateHtmlImages(mergeBranchBodies(parts, previous)))
		for (const member of group.slice(1)) combined.set(member, null)
	}
	const merged = active.flatMap(head => {
		const text = combined.get(head)
		if (text === undefined) return [head]
		return text === null ? [] : [{...head, ownProgress: text}]
	})
	return reviewer ? mergeReviewedProgress(merged, branches, reviewer, context, depth) ?? merged : merged
}

// Find the connected component containing the newest version. Deletions may
// leave different missing parents on two devices. Link them for visibility
// only, without adding a fictitious common ancestor to the merge.
function connectedProgressHeads(heads: ProgressNote[], {index, ancestors}: ProgressMergeContext) {
	const latest = heads[0]
	if (!ancestors(latest).size) return [latest]
	const links = new Map<string, ProgressNote[]>()
	const candidates = new Map<string, ProgressNote>()
	const linkKey = (id: string) => !index.has(id) || index.get(id)?.archived ? emptyDayOrigin : id
	for (const head of heads) {
		if (!head.teamId || candidates.has(head.teamId)) continue
		candidates.set(head.teamId, head)
		for (const id of ancestors(head)) {
			const key = linkKey(id)
			const members = links.get(key)
			if (members) members.push(head)
			else links.set(key, [head])
		}
	}
	const included = new Set([latest])
	for (const head of included) {
		for (const id of ancestors(head)) {
			const key = linkKey(id)
			const members = links.get(key)
			if (!members) continue
			links.delete(key)
			for (const member of members) included.add(member)
		}
	}
	return [...candidates.values()].filter(head => included.has(head)).reverse()
}

function concurrentHeads(heads: ProgressNote[], index: Revisions) {
	const latest = heads[0]
	if (heads.length < 2 || !latest.teamId) return {heads: [latest]}
	const cache = new Map<string, ReturnType<typeof revisionAncestors>>()
	const ancestors = (head: ProgressNote) => {
		let result = cache.get(head.teamId)
		if (!result) {
			result = revisionAncestors(head, index)
			cache.set(head.teamId, result)
		}
		return result.ids
	}
	const context = {index, ancestors, groups: 0, exhausted: false}
	const active = connectedProgressHeads(heads, context)
	if (active.length < 2 || active.some(head => cache.get(head.teamId)?.cyclic)) return {heads: active}
	const base = commonProgressBody(active, context, 0)
	const drafts = groupedProgressBodies(active, context, 0)
	return context.exhausted ? {heads: active} : {heads: active, base, drafts}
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

// A shared addition may have been extended on one device. Align unequal
// runs only when the shorter one is an entire edge of unique new paragraphs.
function insertionEdge(anchor: string[] | undefined, candidate: string[], original: Set<string>, left: boolean) {
	if (!anchor?.length) return []
	const [short, long] = anchor.length <= candidate.length ? [anchor, candidate] : [candidate, anchor]
	const prefix = short.every((block, i) => block === long[i])
	const suffix = short.every((block, i) => block === long[long.length - short.length + i])
	if (anchor.length <= candidate.length && (left ? prefix : suffix)) return anchor
	if ((!prefix && !suffix) || new Set(long).size !== long.length) return []
	return long.every(block => !original.has(block) && /^<p>[^<]+<\/p>$/.test(block) &&
		new DOMParser().parseFromString(block, 'text/html').body.textContent?.trim()) ? candidate : []
}

// An appended paragraph may also be the tail of a neighboring replacement.
// Split only a proven addition, without treating it as part of the original.
function alignInsertions(base: string[], edits: BlockChange[]) {
	if (!edits.some(edit => edit.start !== edit.end && edit.replacement.length > edit.end - edit.start)) return edits
	const gaps = new Map<number, string[]>()
	const original = new Set(base)
	for (const {start, end, replacement} of edits) {
		if (start !== end) continue
		const other = gaps.get(start)
		const valid = (!other || other.join('') === replacement.join('')) && replacement.every(block =>
			!original.has(block) && /^<p[ >]/.test(block) && new DOMParser().parseFromString(block, 'text/html').body.textContent?.trim())
		gaps.set(start, valid ? replacement : [])
	}
	return edits.flatMap(edit => {
		const {order, start, end, replacement} = edit
		const extra = replacement.length - (end - start)
		if (start === end || extra <= 0) return [edit]
		const left = insertionEdge(gaps.get(start), replacement.slice(0, extra), original, true)
		const right = insertionEdge(gaps.get(end), replacement.slice(-extra), original, false)
		if (left.length + right.length > extra || (!left.length && !right.length)) return [edit]
		const parts = [{...edit, replacement: replacement.slice(left.length, replacement.length - right.length)}]
		if (left.length) parts.unshift({order, start, end: start, replacement: left})
		if (right.length) parts.push({order, start: end, end, replacement: right})
		return parts
	})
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

// Mirror the desktop and Markdown merge. A line has image runs at
// both edges (possibly empty) and between text nodes. Keep the actual
// DOM nodes so that escaped words never become markup.
function inlineSlots(block: string, imagePositions: Map<string, number>) {
	const {body} = new DOMParser().parseFromString(block, 'text/html')
	const p = body.firstElementChild
	if (p?.tagName !== 'P' || body.childNodes.length !== 1) return
	const slots: {key: string, nodes: Node[]}[] = []
	let images: Element[] = []
	let lineStart = true
	function flushImages() {
		slots.push({key: images.map(image => image.outerHTML).join(''), nodes: images})
		images = []
	}
	function endLine() {
		flushImages()
		if (lineStart) {
			slots.push({key: '', nodes: []})
			flushImages()
		}
		lineStart = true
	}
	for (const node of p.childNodes) {
		if (node.nodeType === Node.TEXT_NODE) {
			flushImages()
			slots.push({key: 'text:' + node.textContent, nodes: [node]})
			lineStart = false
		} else if (node.nodeName === 'BR' && !(node as Element).hasAttributes()) {
			endLine()
			slots.push({key: '<br>', nodes: [node]})
		} else if (node.nodeName === 'IMG') {
			const image = node as Element
			const key = attachmentImageKey(image.getAttribute('data-tasktrace-src') || image.getAttribute('data-src') || image.getAttribute('src') || '')
			if (!key || (imagePositions.has(key) && imagePositions.get(key) !== slots.length)) return
			imagePositions.set(key, slots.length)
			images.push(image)
		} else return
	}
	endLine()
	return {shell: p.cloneNode(false) as Element, slots}
}

function combineInlineSlots(base: string, options: string[][]) {
	if (!base.includes('<br') && !base.includes('<img')) return
	const positions = new Map<string, number>()
	const source = inlineSlots(base, positions)
	if (!source) return
	const merged = [...source.slots]
	const original = new Set(source.slots.map(slot => slot.key))
	for (const blocks of options) {
		if (blocks.length !== 1) return
		const next = inlineSlots(blocks[0], positions)
		if (!next || next.shell.outerHTML !== source.shell.outerHTML || next.slots.length !== merged.length) return
		for (const [i, slot] of next.slots.entries()) {
			const prior = source.slots[i].key
			if (slot.key === prior || slot.key === merged[i].key) continue
			if (slot.key === '<br>' || prior === '<br>' || (slot.key && original.has(slot.key)) || merged[i].key !== prior) return
			merged[i] = slot
		}
	}
	for (const {nodes} of merged) {
		for (const node of nodes) source.shell.append(node)
	}
	if (source.shell.textContent?.trim() || source.shell.querySelector('img')) return source.shell.outerHTML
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
		const merged = combineEdgeImages(base[start], variants) || combineInlineSlots(base[start], variants) || mergeIndependentLines(base[start], variants)
		if (merged) return merged
	}
	return mergeAlternatives(variants)
}

function mergeAgainstBase(base: string[], branches: string[][]) {
	const runs = branches.flatMap((branch, order) => branchChanges(base, branch, order))
	const changes = splitParagraphRuns(base, branches, alignInsertions(base, runs))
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
		index ??= revisionIndex(history)
		const {heads, base, drafts} = concurrentHeads(group, index(lineage(note)))
		if (heads.length === 1) {
			visible.push(note)
			continue
		}
		for (const head of heads.slice(0, -1)) siblings.push(head.teamId)
		const ownProgress = deduplicateHtmlImages(mergeBranchBodies(drafts ?? heads, base))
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
	const absorbed = new Set<number>()
	const absorbedTeam = new Set<string>()
	for (const source of entries) {
		if (!source.parsed.daily) continue
		const key = lineage(source.parsed)
		for (const value of source.mergedIds) {
			const id = Number(value)
			const target = byId.get(id)
			// Database ids are device-local. Once the target has a shared identity,
			// only stable team references may absorb it. Otherwise an older revision
			// imported from another computer can hide the newest revision as well.
			const olderLocalRecord = target && !target.parsed.teamId && (target.parsed.created < source.parsed.created || (target.parsed.created === source.parsed.created && id < (source.raw.id || 0)))
			if (id > 0 && olderLocalRecord && target?.parsed.daily && lineage(target.parsed) === key) absorbed.add(id)
		}
		for (const id of source.mergedTeamIds) {
			if (id !== source.parsed.teamId) absorbedTeam.add(key + '\u0000' + id)
		}
	}
	return entries.filter(entry => !absorbed.has(entry.raw.id || 0) &&
		(!entry.parsed.daily || !entry.parsed.teamId || !absorbedTeam.has(lineage(entry.parsed) + '\u0000' + entry.parsed.teamId)))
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
	const siblingMarkers = new Set(siblings)
	const siblingIds = notes.filter(note => siblingMarkers.has(note.teamId)).map(note => note.id)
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
	return {id: primary, teamId: primaryTeamId, siblings, siblingIds, mergedIds: [...ids], mergedTeamIds: [...teamIds], html, images, text: (doc.body.textContent || '').trim(), references}
}
