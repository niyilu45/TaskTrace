import AbstractModel from './abstractModel'
import type {ITaskReminder} from '@/modelTypes/ITaskReminder'
import {parseDateOrNull} from '@/helpers/parseDateOrNull'
import type {IReminderPeriodRelativeTo} from '@/types/IReminderPeriodRelativeTo'

// Preserve precision across model copies without adding fields to API payloads.
const preciseTimes = new WeakMap<Date, string>()

export function reminderStamp(date: Date | null) {
	if (!date) return undefined
	const raw = preciseTimes.get(date)
	return raw && Date.parse(raw) === date.getTime() ? raw : date.toISOString()
}

export default class TaskReminderModel extends AbstractModel<ITaskReminder> implements ITaskReminder {
	reminder: Date | null
	repeatRule = ''
	relativePeriod = 0
	relativeTo: IReminderPeriodRelativeTo | null = null

	constructor({reminder, ...data}: Omit<Partial<ITaskReminder>, 'reminder'> & {reminder?: Date | string | null} = {}) {
		super()
		this.assignData(data)
		this.reminder = parseDateOrNull(reminder)
		if (this.reminder && typeof reminder === 'string' && /\.\d{3}\d+/.test(reminder)) {
			preciseTimes.set(this.reminder, reminder)
		}
		if (this.relativeTo === '') {
			this.relativeTo = null
		}
	}

}
