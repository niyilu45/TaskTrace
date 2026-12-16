import type {TaskTraceTeamConflict} from '@/client/generated'
import {manualCompletion} from './tasktraceCompletion'
import {repeatRuleText} from './reminderRepeat'
import {attachmentImageKey} from './tasktraceImages'

export type ConflictDetail = {key: string, label: string, text: string, images?: string, comparison: string}
export function conflictFieldLabel(field = '') {
	if (field.startsWith('outstanding:')) return '遗留事项'
	return ({percent_done: '填写完成度', title: '任务名', description: '任务描述', done: '完成状态', status: '任务状态', outstanding: '遗留事项清单'} as Record<string, string>)[field] || '内容'
}
const statusLabels: Record<string, string> = {todo: '待办', 'to-do': '待办', doing: '进行中', done: '已完成', hold: '暂停'}

function richDetail(key: string, label: string, html: string): ConflictDetail {
	const doc = new DOMParser().parseFromString(html, 'text/html')
	doc.querySelectorAll('script, style, [data-tasktrace-outstanding-state]').forEach(node => node.remove())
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
		const done = state?.getAttribute('data-done') === 'true'
		const reminder = state?.getAttribute('data-reminder') || ''
		const repeat = state?.getAttribute('data-reminder-repeat') || ''
		const note = doc.querySelector('aside[data-tasktrace-outstanding-note]')
		const noteHtml = note?.innerHTML || ''
		note?.remove()
		doc.querySelectorAll('[data-tasktrace-outstanding-state]').forEach(node => node.remove())
		const details = [plain('presence', '条目', '保留遗留事项'), richDetail('content', '内容', doc.body.innerHTML), plain('done', '完成状态', done ? '已完成' : '未完成'), richDetail('note', '备注', noteHtml)]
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

function itemField(detail: ConflictDetail) {
	return detail.key === 'repeat' ? 'reminder' : detail.key
}

export function conflictChoices(conflict?: TaskTraceTeamConflict) {
	const versions = conflict ? conflictVersions(conflict) : []
	const fields = [...new Set(conflict?.item_fields)]
	// Older servers, single-field conflicts and deletions use whole versions.
	if (!conflict?.field?.startsWith('outstanding:') || fields.length < 2 || versions.some(version => !version.value)) {
		return {versions, groups: [{field: 'whole', label: '选择此冲突要保留的版本', versions}], retained: []}
	}

	// A preview can change when an attachment arrives. Use the original value
	// for grouping, and keep its original index even if other rows collapse.
	const originals = versions.map(version => version.value === version.preview
		? version.details
		: conflictDetails(conflict.field, version.value))
	const groups = fields.map(field => {
		const distinct = new Map<string, typeof versions[number]>()
		const matches = (detail: ConflictDetail) => itemField(detail) === field
		for (const version of versions) {
			const key = JSON.stringify(originals[version.index].filter(matches).map(detail => detail.comparison))
			const existing = distinct.get(key)
			if (!existing) {
				distinct.set(key, {...version, details: version.details.filter(matches)})
			} else if (existing.index !== 0 && version.author) {
				existing.author = [...new Set([existing.author, version.author].join('、').split('、').filter(Boolean))].join('、')
			}
		}
		return {field, label: fieldLabels[field] || field, versions: [...distinct.values()]}
	})
	const retained = versions[0].details.filter(detail => detail.key !== 'presence' && !fields.includes(itemField(detail)))
	return {versions, groups, retained}
}
