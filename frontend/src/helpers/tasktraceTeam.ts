import {isOutstandingComment} from './tasktraceCommentTypes'

const marker = /<!--tasktrace-team:([A-Za-z0-9_-]+)-->/
const teamLinkPrefix = 'tasktrace-team://import/'

export type TeamCommentMarker = {id: string, author: string, editor?: string}

// The marker identifies the stored revision. It must never become part of a
// draft, otherwise a reference-only edit can be mistaken for a retried save.
export function stripTeamCommentMarkers(html: string) {
	return html.replace(new RegExp(marker, 'g'), '')
}

// The marker can precede references on an older client. A marker copied as
// part of a checklist row, its history or a reference belongs to its source.
function recordMarker(html: string) {
	const first = marker.exec(html)
	if (!first || first.index + first[0].length === html.length) return first?.[1]
	const doc = new DOMParser().parseFromString(html, 'text/html')
	const excluded = [
		'aside[data-tasktrace-outstanding-note]',
		'[data-tasktrace-review-change="1"]',
		'[data-tasktrace-reference="1"]',
	]
	if (isOutstandingComment(html, doc)) excluded.push('ul', 'li')
	const selector = excluded.join(',')
	const nodes = doc.createTreeWalker(doc, NodeFilter.SHOW_ALL)
	for (let node = nodes.nextNode(); node; node = nodes.nextNode()) {
		if (node.nodeType !== Node.COMMENT_NODE) continue
		const encoded = /^tasktrace-team:([A-Za-z0-9_-]+)$/.exec(node.nodeValue || '')?.[1]
		if (encoded && !node.parentElement?.closest(selector)) return encoded
	}
}

export function readTeamCommentMarker(html: string): TeamCommentMarker | null {
	const encoded = recordMarker(html)
	if (!encoded) return null
	try {
		const padded = encoded.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - encoded.length % 4) % 4)
		const bytes = Uint8Array.from(atob(padded), char => char.charCodeAt(0))
		const value = JSON.parse(new TextDecoder().decode(bytes)) as TeamCommentMarker
		return value?.id ? value : null
	} catch {
		return null
	}
}

export function teamCommentAuthor(html: string, fallback: string) {
	return readTeamCommentMarker(html)?.author || fallback
}

export function teamCommentActor(html: string, fallback: string) {
	const value = readTeamCommentMarker(html)
	return value?.editor || value?.author || fallback
}

export function serializeTeamCommentMarker(value: TeamCommentMarker) {
	const bytes = new TextEncoder().encode(JSON.stringify(value))
	let binary = ''
	for (const byte of bytes) binary += String.fromCharCode(byte)
	return `<!--tasktrace-team:${btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')}-->`
}

export function createTeamCommentId() {
	return globalThis.crypto?.randomUUID?.() || `web-${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`
}

export function overrideTeamLinkRepository(link: string, repository: string) {
	let normalized = repository.trim().replace(/^['"]|['"]$/g, '').replace(/[\\/]+$/, '')
	if (!normalized) return link
	if (/^\\\\[^\\/]+$/.test(normalized)) normalized += '\\teamData'
	const trimmed = link.trim()
	if (!trimmed.toLowerCase().startsWith(teamLinkPrefix)) return link
	try {
		const encoded = trimmed.slice(teamLinkPrefix.length)
		const padded = encoded.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - encoded.length % 4) % 4)
		const bytes = Uint8Array.from(atob(padded), char => char.charCodeAt(0))
		const value = JSON.parse(new TextDecoder().decode(bytes)) as {repository?: string, repositories?: string[]}
		value.repository = normalized
		value.repositories = []
		const result = new TextEncoder().encode(JSON.stringify(value))
		let binary = ''
		for (const byte of result) binary += String.fromCharCode(byte)
		return teamLinkPrefix + btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
	} catch {
		return link
	}
}

export function collaborationMembers(
	binding?: {owner?: string, members?: Array<string> | null},
	currentUsername = '',
) {
	const seen = new Set<string>()
	const result: string[] = []
	for (const candidate of [binding?.owner, currentUsername, ...(binding?.members ?? [])]) {
		const member = candidate?.trim()
		if (!member) continue
		const key = (member.split('\\').pop()?.split('@')[0] || member).toLocaleLowerCase()
		if (seen.has(key)) continue
		seen.add(key)
		result.push(member)
	}
	return result
}
