import type {TaskTraceTeamConflict} from '@/client/generated'
import {manualCompletion} from './tasktraceCompletion'
import {repeatRuleText} from './reminderRepeat'
import {attachmentImageKey} from './tasktraceImages'
import {outstandingCompletionLabel} from './time/outstandingTime'

export type ConflictDetail = {key: string, label: string, text: string, images?: string, comparison: string}
export function conflictFieldLabel(field = '') {
	if (field.startsWith('outstanding:')) return '遗留事项'
	return ({percent_done: '填写完成度', title: '任务名', description: '任务描述', done: '完成状态', status: '任务状态', outstanding: '遗留事项清单'} as Record<string, string>)[field] || '内容'
}
const statusLabels: Record<string, string> = {todo: '待办', 'to-do': '待办', doing: '进行中', done: '已完成', hold: '暂停'}

function richDetail(key: string, label: string, html: string): ConflictDetail {
	const doc = new DOMParser().parseFromString(html, 'text/html')
	doc.querySelectorAll('script, style, [data-tasktrace-outstanding-state]').forEach(node => node.remove())
	doc.querySelectorAll('a[href]').forEach(link => {
		const href = link.getAttribute('href')?.trim()
		if (href && href !== link.textContent?.trim()) link.append(doc.createTextNode(` (${href})`))
	})
	doc.querySelectorAll('br').forEach(node => node.replaceWith(doc.createTextNode('\n')))
	doc.querySelectorAll('p, div, li, h1, h2, h3, blockquote').forEach(node => node.append(doc.createTextNode('\n')))
	const text = (doc.body.textContent || '').trim()
	if (!doc.body.querySelector('img')) return {key, label, text: text || '无', comparison: JSON.stringify([text])}

	// Keep text runs and images in the same order for both preview and comparison.
	// Only copy text and the image source, never arbitrary markup from the share.
	const preview = doc.createElement('div')
	const parts: string[] = []
	const walker = doc.createTreeWalker(doc.body, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT)
	let run = ''
	for (let node = walker.nextNode(); node; node = walker.nextNode()) {
		if (node.nodeType === Node.TEXT_NODE) run += node.textContent || ''
		if (node.nodeName !== 'IMG') continue
		const image = node as Element
		const source = image.getAttribute('data-tasktrace-src') || image.getAttribute('data-src') || image.getAttribute('src') || ''
		parts.push(run, attachmentImageKey(source))
		preview.append(run)
		run = ''
		if (!source || source.startsWith('tasktrace-team-attachment:')) {
			preview.append('〔图片尚未同步到本机〕')
		} else {
			const picture = doc.createElement('img')
			picture.setAttribute('src', source)
			preview.append(picture)
		}
	}
	parts.push(run)
	preview.append(run)
	return {key, label, text: text || '仅包含图片', images: preview.innerHTML, comparison: JSON.stringify(parts)}
}
function plain(key: string, label: string, text: string): ConflictDetail { return {key, label, text, comparison: text} }

export function conflictDetails(field = '', value = ''): ConflictDetail[] {
	if (field === 'percent_done') return [plain('completion', '填写完成度', `${manualCompletion(Number(value) * 100)}%`)]
	if (field === 'done') return [plain('done', '完成状态', value === 'true' ? '已完成' : '未完成')]
	if (field === 'status') return [plain('status', '任务状态', statusLabels[value] || value || '未设置')]
	if (field === 'description') return [richDetail('content', '描述', value)]
	if (field === 'outstanding' || field.startsWith('outstanding:')) {
		if (!value) return [plain('presence', '条目', '此版本不保留该遗留事项')]
		const doc = new DOMParser().parseFromString(value, 'text/html')
		const state = doc.querySelector('[data-tasktrace-outstanding-state], li[data-id]')
		const done = outstandingCompletionLabel(state?.getAttribute('data-done') === 'true', state?.getAttribute('data-completed-at'))
		const reminder = state?.getAttribute('data-reminder') || ''
		const repeat = state?.getAttribute('data-reminder-repeat') || ''
		const note = doc.querySelector('aside[data-tasktrace-outstanding-note]')
		const noteHtml = note?.innerHTML || ''
		note?.remove()
		doc.querySelectorAll('[data-tasktrace-outstanding-state]').forEach(node => node.remove())
		const details = [plain('presence', '条目', '保留遗留事项'), richDetail('content', '内容', doc.body.innerHTML), plain('done', '完成状态', done), richDetail('note', '备注', noteHtml)]
		details.push(plain('completion', '填写完成度', `${manualCompletion(state?.getAttribute('data-progress'))}%`))
		details.push(plain('reminder', '提醒时间', reminder ? (Number.isNaN(Date.parse(reminder)) ? reminder : new Date(reminder).toLocaleString()) : '未设置'))
		details.push(plain('repeat', '周期提醒', repeatRuleText(repeat) || repeat || '不重复'))
		return details
	}
	return [plain('content', conflictFieldLabel(field), value || '空')]
}

// Bound the work to linear time even for very long notes. Vue escapes every segment.
export function changedText(base: string, next: string) {
	if (base === next) return [{text: next, changed: false}]
	const a = Array.from(base), b = Array.from(next)
	let start = 0, end = 0
	while (start < a.length && start < b.length && a[start] === b[start]) start++
	while (end < a.length - start && end < b.length - start && a[a.length - end - 1] === b[b.length - end - 1]) end++
	return [
		{text: b.slice(0, start).join(''), changed: false},
		{text: b.slice(start, b.length - end).join(''), changed: true},
		{text: end ? b.slice(b.length - end).join('') : '', changed: false},
	].filter(part => part.text)
}

export function conflictVersions(conflict: TaskTraceTeamConflict) {
	return [
		{key: 'base', author: '', label: '上次同步版本', value: conflict.base || '', preview: conflict.base_preview ?? conflict.base ?? ''},
		...(conflict.options || []).map((option, index) => ({key: `option-${index}`, label: '成员修改版本', author: option.author || '', value: option.value || '', preview: option.preview ?? option.value ?? ''})),
	].map((version, index) => ({...version, index, details: conflictDetails(conflict.field, version.preview)}))
}

const fieldLabels: Record<string, string> = {
	content: '遗留事项内容', note: '备注', done: '完成状态', completion: '填写完成度', reminder: '提醒时间与周期',
}

// The server hashes the entire row. A change to an automatically retained
// field may move this conflict in the list and replace its id.
export function conflictItemKey(item: TaskTraceTeamConflict) {
	const fields = item.item_fields
	if (!item.share_id || !item.node_id || !item.task_id || !item.field?.startsWith('outstanding:') || item.field === 'outstanding:' ||
		!fields || fields.length < 2 || new Set(fields).size !== fields.length || fields.some(field => !Object.keys(fieldLabels).includes(field)) ||
		!item.base || !item.options?.length || item.options.some(option => !option.value)) return
	return JSON.stringify([item.share_id, item.node_id, item.task_id, item.field])
}

// Compare canonical HTML including real image references, not local previews,
// collapsed display text or formatted times. Only accept the standard wire shape.
function disputedValues(value: string, fields: string[]) {
	const template = document.createElement('template')
	template.innerHTML = value
	const states = template.content.querySelectorAll('[data-tasktrace-outstanding-state]')
	const notes = template.content.querySelectorAll('[data-tasktrace-outstanding-note]')
	const state = states[0], note = notes[0]
	if (states.length !== 1 || state.parentNode !== template.content || !state.matches('span[data-tasktrace-outstanding-state="true"]') ||
		notes.length > 1 || (note && (note.parentNode !== template.content || note.tagName !== 'ASIDE'))) return
	state.remove()
	note?.remove()
	const parts: Record<string, unknown> = {
		content: template.innerHTML,
		note: note?.innerHTML || '',
		done: [state.getAttribute('data-done'), state.getAttribute('data-completed-at')],
		completion: state.getAttribute('data-progress'),
		reminder: [state.getAttribute('data-reminder'), state.getAttribute('data-reminder-repeat')],
	}
	return fields.map(field => parts[field])
}

// Number both complete paragraphs and soft breaks. Parse in an inert
// template, never compose replacement HTML in the browser.
function splitLines(value: string, note: boolean) {
	const template = document.createElement('template')
	template.innerHTML = value
	const notes = template.content.querySelectorAll('aside[data-tasktrace-outstanding-note]')
	const root = note ? notes[0] : template.content
	if (!root || (note && (notes.length !== 1 || root.parentNode !== template.content))) return
	const rows: {html: string, text: string, plain: boolean, paragraph: number, tag: string}[] = []
	for (const [paragraph, block] of Array.from(root.childNodes).entries()) {
		if (block.nodeName !== 'P') return
		const tag = (block.cloneNode(false) as Element).outerHTML
		const line = template.content.ownerDocument.createElement('div')
		const finish = () => {
			rows.push({html: line.innerHTML, text: line.textContent || '', plain: line.childElementCount === 0, paragraph, tag})
			line.replaceChildren()
		}
		for (const node of block.childNodes) {
			if (node.nodeName === 'BR') finish()
			else {
				if (node.nodeType !== Node.TEXT_NODE && (node.nodeType !== Node.ELEMENT_NODE || (node as Element).querySelector('br'))) return
				line.append(node.cloneNode(true))
			}
		}
		finish()
	}
	return rows
}

function lineGroups(item?: TaskTraceTeamConflict) {
	const numbers = item?.line_fields
	if (!item || !numbers || numbers.length < 2 || !item.base || !item.options?.length) return
	const note = !!item.field?.startsWith('outstanding:')
	if (!note && item.field !== 'description') return
	const kind = note ? 'note' : 'description'
	const originalFields = item.item_fields?.length ? item.item_fields : [kind]
	if (!originalFields.includes(kind) || new Set(originalFields).size !== originalFields.length ||
		originalFields.some(field => field !== kind && (!note || !Object.keys(fieldLabels).includes(field)))) return

	const versions = [item.base, ...item.options.map(option => option.value || '')]
	const rows = versions.map(value => splitLines(value, note))
	const base = rows[0]
	if (!base || numbers.some((n, i) => !Number.isSafeInteger(n) || n < 1 || n > base.length || (i && n <= numbers[i - 1]))) return
	const disputed = new Set(numbers)
	// Match the server's uniqueness check before trusting a row across renumbering.
	const positions = new Map<string, number>()
	for (const lines of rows) {
		if (!lines || lines.length !== base.length) return
		for (const [i, line] of lines.entries()) {
			if (line.paragraph !== base[i].paragraph || line.tag !== base[i].tag) return
			const key = (line.plain ? line.text : line.html).trim()
			if (disputed.has(i + 1) ? !line.plain || !key : line.html !== base[i].html) return
			if (!key) continue
			if (positions.has(key) && positions.get(key) !== i) return
			positions.set(key, i)
		}
	}

	// Compare paragraph attributes and grouping, ignoring independent rows
	// inserted before, between or after the disputed lines.
	const paragraphs = numbers.map((n, i) =>
		i > 0 && base[n - 1].paragraph === base[numbers[i - 1] - 1].paragraph ? '' : base[n - 1].tag,
	)
	const lineKeys = numbers.map(n => `${kind}:${n}`)
	const fields = originalFields.flatMap(field => field === kind ? lineKeys : [field])
	const values: unknown[][] = []
	for (const [index, version] of versions.entries()) {
		const raw = note && originalFields.length > 1 ? disputedValues(version, originalFields) : []
		if (!raw) return
		values.push(originalFields.flatMap((field, i) => field === kind ? numbers.map(n => rows[index]![n - 1].html) : [raw[i]]))
	}
	const label = note ? '备注' : '描述'
	const details = rows.map(lines => numbers.map((n, i) => {
		const line = lines![n - 1]
		return {key: lineKeys[i], label: `${label}第 ${n} 行`, text: line.text || '（空行）', comparison: line.html}
	}))
	const preview = item.base_preview && splitLines(item.base_preview, note)
	const context = preview && preview.length === base.length && preview.every((line, i) => line.paragraph === base[i].paragraph) ? preview : base
	const retained = context.length === numbers.length ? [] : [richDetail('context', `${label}中的其他行`,
		context.map((line, i) => disputed.has(i + 1) ? `〔第 ${i + 1} 行待选择〕` : line.html).join('<br>'))]
	return {fields, values, paragraphs, details, retained, source: note ? 'note' : 'content'}
}

export function conflictReview(item?: TaskTraceTeamConflict, conflicts?: TaskTraceTeamConflict[]) {
	const lines = lineGroups(item)
	if (lines && item?.options && item.share_id && item.node_id && item.task_id &&
		(!conflicts || conflicts.filter(row => row.share_id === item.share_id && row.node_id === item.node_id &&
			row.task_id === item.task_id && row.field === item.field).length === 1)) {
		return {key: JSON.stringify([item.share_id, item.node_id, item.task_id, item.field]), fields: lines.fields,
			values: lines.values, paragraphs: lines.paragraphs, authors: item.options.map(option => option.author)}
	}
	const key = !lines && item && conflictItemKey(item)
	const fields = lines?.fields || item?.item_fields?.slice()
	if (key && fields && item?.options && (!conflicts || conflicts.filter(other => conflictItemKey(other) === key).length === 1)) {
		const values = [item.base, ...item.options.map(option => option.value)].map(value => disputedValues(value || '', fields))
		if (values.every(Boolean)) return {key, fields, values, authors: item.options.map(option => option.author)}
	}
	// Whole versions include every field and must still match the original id.
	return {
		id: item?.id, share: item?.share_id, node: item?.node_id, task: item?.task_id, field: item?.field, fields,
		base: item?.base || '', options: item?.options?.map(({author, value}) => ({author, value})),
	}
}

function itemField(detail: ConflictDetail) {
	return detail.key === 'repeat' ? 'reminder' : detail.key
}

function combinedAuthors(first: string, second: string) {
	return [...new Set([first, second].join('、').split('、').filter(Boolean))].join('、')
}

function removalChoices(versions: ReturnType<typeof conflictVersions>) {
	// The base can already be the removal or the merged item. Keep its index
	// for comparison and merge contributors only on the displayed choices.
	const distinct = new Map<string, typeof versions[number]>()
	for (const version of versions) {
		const existing = distinct.get(version.value)
		if (existing) {
			existing.author = combinedAuthors(existing.author, version.author)
			continue
		}
		const action = version.value ? '保留遗留事项' : '移除遗留事项'
		const label = version.index === 0 ? `${action}（${version.label}）` : action
		distinct.set(version.value, {...version, label})
	}
	return [...distinct.values()]
}

export function conflictChoices(conflict?: TaskTraceTeamConflict) {
	const versions = conflict ? conflictVersions(conflict) : []
	const lines = lineGroups(conflict)
	const fields = lines?.fields || [...new Set(conflict?.item_fields)]
	if (lines) {
		for (const version of versions) {
			version.details = version.details.flatMap(detail => detail.key === lines.source ? lines.details[version.index] : [detail])
		}
	}
	const item = conflict?.field?.startsWith('outstanding:')
	const removal = item && versions.some(version => !version.value)
	// Older servers, single-field conflicts and deletions use whole versions.
	if ((!item && !lines) || fields.length < 2 || removal) {
		const choices = removal ? removalChoices(versions) : versions
		return {versions, groups: [{field: 'whole', label: '选择此冲突要保留的版本', versions: choices}], retained: []}
	}

	// A preview can change when an attachment arrives. Use the original value
	// for grouping, and keep its original index even if other rows collapse.
	const originals = lines?.values || versions.map(version => {
		// The rendered label may hide meaningful differences such as a link
		// target or inline formatting. Group by the same fields we submit.
		const raw = disputedValues(version.value, fields)
		if (raw) return raw
		const details = version.value === version.preview ? version.details : conflictDetails(conflict?.field, version.value)
		return fields.map(field => details.filter(detail => itemField(detail) === field).map(detail => detail.comparison))
	})
	const groups = fields.map((field, index) => {
		const distinct = new Map<string, typeof versions[number]>()
		const matches = (detail: ConflictDetail) => itemField(detail) === field
		for (const version of versions) {
			const key = JSON.stringify(originals[version.index][index])
			const existing = distinct.get(key)
			if (!existing) {
				distinct.set(key, {...version, details: version.details.filter(matches)})
			} else if (existing.index !== 0 && version.author) {
				existing.author = combinedAuthors(existing.author, version.author)
			}
		}
		return {field, label: fieldLabels[field] || versions[0].details.find(matches)?.label || field, versions: [...distinct.values()]}
	})
	const retained = versions[0].details.filter(detail => detail.key !== 'presence' && !fields.includes(itemField(detail)))
	if (lines) retained.push(...lines.retained)
	return {versions, groups, retained}
}
