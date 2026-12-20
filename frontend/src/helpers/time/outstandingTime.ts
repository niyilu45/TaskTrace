// Date.parse loses the floating editor's sub-millisecond precision.
function instantParts(value: string) {
	const fraction = value.match(/\.(\d+)/)
	return {
		whole: Date.parse(fraction ? value.replace(fraction[0], '') : value),
		fraction: fraction?.[1].replace(/0+$/, '') || '',
	}
}

export function instantKey(value?: string) {
	if (!value) return value
	const {whole, fraction} = instantParts(value)
	return Number.isFinite(whole) ? `${whole}/${fraction}` : `invalid:${value}`
}

export function sameInstant(a?: string, b?: string) {
	return a === b || instantKey(a) === instantKey(b)
}

export function outstandingCompletionLabel(done: boolean, stamp?: string | null) {
	if (!done) return '未完成'
	if (!stamp) return '已完成'
	const {whole, fraction} = instantParts(stamp)
	if (!Number.isFinite(whole)) return '已完成'
	const local = new Date(whole).toLocaleString('zh-CN', {hour12: false})
	return `已完成（${local}${fraction ? '.' + fraction : ''}）`
}
