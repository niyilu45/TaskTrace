export const outstandingHeading = 'TaskTrace 遗留事项清单'
export const outstandingTypeAttribute = 'data-tasktrace-comment-type'
export const outstandingType = 'outstanding'

const activityType = 'item-activity'
const noteSelector = 'aside[data-tasktrace-outstanding-note]'

function outstandingCommentType(comment: string, parsed?: Document) {
	const doc = parsed || new DOMParser().parseFromString(comment || '', 'text/html')
	let seenRow = false
	let seenHeading = false
	// An activity can quote a whole checklist in its snapshot, and a checklist
	// can contain pasted activities. Only the enclosing record owns the type.
	for (const node of doc.body.querySelectorAll(`[${outstandingTypeAttribute}], h3, li, ${noteSelector}`)) {
		if (node.closest('[data-tasktrace-review-change]')) continue
		if (node.tagName === 'LI') seenRow = true
		const type = node.getAttribute(outstandingTypeAttribute)
		if (!seenRow && type === activityType) return activityType
		if (type === outstandingType || node.matches(noteSelector)) return outstandingType
		if (!seenHeading && node.tagName === 'H3') {
			seenHeading = true
			if (node.textContent?.trim() === outstandingHeading) return outstandingType
		}
	}
}

export function isOutstandingActivity(comment: string, parsed?: Document) {
	return outstandingCommentType(comment, parsed) === activityType
}

export function isOutstandingComment(comment: string, parsed?: Document) {
	return outstandingCommentType(comment, parsed) === outstandingType
}
