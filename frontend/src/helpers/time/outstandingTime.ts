// Date.parse loses the floating editor's sub-millisecond precision.
function instantParts(value: string) {
	const fraction = value.match(/\.(\d+)/)
	return {
		whole: Date.parse(fraction ? value.replace(fraction[0], '') : value),
		fraction: fraction?.[1].replace(/0+$/, '') || '',
	}
}

export function sameInstant(a?: string, b?: string) {
	if (a === b) return true
	if (!a || !b) return false
	const left = instantParts(a), right = instantParts(b)
	return left.whole === right.whole && left.fraction === right.fraction
}

export function outstandingCompletionLabel(done: boolean, stamp?: string | null) {
	if (!done) return '未完成'
	if (!stamp) return '已完成'
	const {whole, fraction} = instantParts(stamp)
	if (!Number.isFinite(whole)) return '已完成'
	const local = new Date(whole).toLocaleString('zh-CN', {hour12: false})
	return `已完成（${local}${fraction ? '.' + fraction : ''}）`
}
