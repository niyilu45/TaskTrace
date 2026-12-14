export class TaskSaveTimeoutError extends Error {
	constructor() {
		super('等待本机服务响应超时。')
		this.name = 'TaskSaveTimeoutError'
	}
}

export async function withTaskSaveDeadline<T>(operation: (signal: AbortSignal) => Promise<T>, milliseconds = 30_000): Promise<T> {
	const controller = new AbortController()
	let timer: ReturnType<typeof setTimeout> | undefined
	const timeout = new Promise<never>((_, reject) => {
		timer = setTimeout(() => {
			reject(new TaskSaveTimeoutError())
			controller.abort()
		}, milliseconds)
	})
	try { return await Promise.race([operation(controller.signal), timeout]) }
	finally { clearTimeout(timer) }
}

// Hash the exact API string, including original whitespace, attribute order and
// comments. Re-serializing the parsed list would produce a different digest.
export async function commentWriteHeaders(headers: Record<string, string>, original?: string) {
	if (original === undefined || !globalThis.crypto?.subtle) return headers
	const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(original))
	const value = Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, '0')).join('')
	return {...headers, 'X-TaskTrace-Comment-SHA256': value}
}

type SaveFailure = {status?: number, detail?: string, message?: string, response?: {status?: number, data?: {detail?: string, message?: string}}, reason?: {response?: {status?: number, data?: {detail?: string, message?: string}}}}
export function taskSaveStatus(cause: unknown) {
	const failure = cause as SaveFailure | null
	return failure?.status ?? failure?.response?.status ?? failure?.reason?.response?.status
}
export function transientTaskSaveFailure(cause: unknown) {
	const status = taskSaveStatus(cause)
	return status != null ? [500, 502, 503, 504].includes(status) : cause instanceof TaskSaveTimeoutError || cause instanceof TypeError && /fetch|network|load failed/i.test(cause.message)
}
export function taskSaveFailureMessage(cause: unknown) {
	if (cause instanceof TaskSaveTimeoutError) return '等待保存结果超时，输入已保留。服务可能已收到请求，请核对后重试。'
	const failure = cause as SaveFailure | null
	const status = taskSaveStatus(cause)
	const detail = failure?.detail || failure?.response?.data?.detail || failure?.response?.data?.message || failure?.reason?.response?.data?.detail || failure?.reason?.response?.data?.message || failure?.message || ''
	if (status === 403) return `当前读写权限不足，内容已保留。所属人开放写权限后可直接重试。${detail && !/^forbidden$/i.test(detail) ? ' ' + detail : ''}`
	if (status === 409 || status === 412) return `内容已在其他地方修改，请核对后重试；当前输入已保留。${detail ? ' ' + detail : ''}`
	if (detail && !/unexpected error occurred|failed to fetch|networkerror|load failed/i.test(detail)) return `保存未完成：${detail} 输入已保留，请重试。`
	return status ? `保存暂时失败（${status}），输入已保留，请稍后重试。` : '连接暂时中断，输入已保留，请检查本机服务后重试。'
}
