import {describe, it, expect} from 'vitest'

import {getErrorText} from './index'

describe('getErrorText', () => {
	it('interpolates i18n_params into the translated error message', () => {
		const text = getErrorText({
			response: {
				data: {
					code: 14002,
					message: 'The permission frobnicate of group tasks is invalid.',
					i18n_params: {permission: 'frobnicate', group: 'tasks'},
				},
			},
		})

		expect(text).toContain('frobnicate')
		expect(text).toContain('tasks')
	})

	it('falls back to empty placeholders when i18n_params is missing, without crashing', () => {
		const text = getErrorText({
			response: {
				data: {
					code: 14002,
					message: 'The permission frobnicate of group tasks is invalid.',
				},
			},
		})

		expect(text).not.toContain('{permission}')
		expect(text).not.toContain('{group}')
		expect(text).not.toContain('undefined')
	})

	it('falls back to data.message when there is no error code', () => {
		const text = getErrorText({
			response: {
				data: {
					message: 'Something went wrong',
				},
			},
		})

		expect(text).toBe('Something went wrong')
	})

	it('falls back to data.message for an unknown error code', () => {
		const text = getErrorText({
			response: {
				data: {
					code: 99999,
					message: 'some backend message',
				},
			},
		})

		expect(text).toBe('some backend message')
	})

	it('appends the server message of a request error given as cause', () => {
		const text = getErrorText(Object.assign(new Error('Error while refreshing user info:'), {
			cause: {
				message: 'Request failed with status code 500',
				response: {data: {message: 'Internal server error'}},
			},
		}))

		expect(text).toBe('Error while refreshing user info: Internal server error')
	})

	it('reads a direct problem response', () => {
		const text = getErrorText({
			code: 99999,
			detail: 'direct problem detail',
		})

		expect(text).toBe('direct problem detail')
	})

	it('includes nested v2 error details', () => {
		const text = getErrorText({
			response: {
				data: {
					detail: 'cannot import team task',
					errors: [{message: '无法读取团队共享目录'}],
				},
			},
		})

		expect(text).toBe('cannot import team task：无法读取团队共享目录')
	})
})

describe('permission failure messages', () => {
	it('preserves the specific outstanding-item permission denial instead of a general task restriction', () => {
		const problem = {status: 403, code: 4036, detail: '这条遗留事项为只读，无法修改。'}
		expect(getErrorText(problem)).toBe(problem.detail)
		expect(getErrorText({response: {status: 403, data: problem}})).toBe(problem.detail)
	})

	it('explains a shared-task write denial', () => {
		expect(getErrorText({status: 403, detail: 'forbidden'})).toContain('读写权限')
		expect(getErrorText({response: {status: 403, data: {detail: 'forbidden'}}})).toContain('任务所属人')
	})
	it('explains a filesystem permission failure without hiding its cause', () => {
		const text = getErrorText({detail: 'save shared task', errors: [{message: 'Access is denied'}]})
		expect(text).toContain('共享目录')
		expect(text).toContain('Access is denied')
	})
	it('preserves the actionable administrator authorization marker', () => {
		expect(getErrorText({status: 403, detail: 'Windows administrator authorization required'})).toBe('Windows administrator authorization required')
	})
})
