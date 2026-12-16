import {computed, ref, type Ref, shallowReactive, watch, type ComputedRef} from 'vue'
import {saveTaskFields, type DateKey} from '@/helpers/saveTaskFields'
import {parseDateOrNull} from '@/helpers/parseDateOrNull'
import {toISOStringOrNull} from '@/helpers/time/toISOStringOrNull'
import {publishTasktraceTaskChanges} from '@/helpers/tasktraceTaskEvents'

import type {Filters} from '@/composables/useRouteFilters'
import type {ITask, ITaskPartialWithId} from '@/modelTypes/ITask'

import TaskCollectionService, {type TaskFilterParams} from '@/services/taskCollection'
import TaskService from '@/services/task'

import TaskModel from '@/models/task'
import {error, success} from '@/message'
import {useAuthStore} from '@/stores/auth'
import {useTaskStore} from '@/stores/tasks'
import type {IProjectView} from '@/modelTypes/IProjectView'
import {isLocalBuild} from '@/helpers/tasktraceLocal'
import {tasktraceNewTaskStoredPriority} from '@/helpers/tasktracePriority'

const dateFields = [
	['startDate', 'start_date'],
	['endDate', 'end_date'],
	['dueDate', 'due_date'],
] as const
type Dates = Partial<Record<DateKey, string | null>>
interface Drag {
	row: ITask
	confirmed: Dates
	target: Dates
	saving?: Promise<void>
}

export interface UseGanttTaskListReturn {
	tasks: Ref<Map<ITask['id'], ITask>>
	isLoading: ComputedRef<boolean>
	loadTasks: () => Promise<void>
	addTask: (task: Partial<ITask>) => Promise<ITask>
	updateTask: (task: ITaskPartialWithId) => Promise<void>
}

// FIXME: unify with general `useTaskList`
export function useGanttTaskList<F extends Filters>(
	filters: Ref<F>,
	filterToApiParams: (filters: F) => TaskFilterParams,
	viewId: Ref<IProjectView['id']>,
	loadAll: boolean = true,
) : UseGanttTaskListReturn {
	const taskCollectionService = shallowReactive(new TaskCollectionService())
	const taskService = shallowReactive(new TaskService())
	const authStore = useAuthStore()

	const isLoading = computed(() => taskCollectionService.loading)

	const tasks = ref<Map<ITask['id'], ITask>>(new Map())

	async function fetchTasks(params: TaskFilterParams, page = 1): Promise<ITask[]> {

		if (params.filter_timezone === '') {
			params.filter_timezone = authStore.settings.timezone
		}
		
		const tasks = await taskCollectionService.getAll({projectId: filters.value.projectId, viewId: viewId.value}, params, page) as ITask[]
		if (loadAll && page < taskCollectionService.totalPages) {
			const nextTasks = await fetchTasks(params, page + 1)
			return tasks.concat(nextTasks)
		}
		return tasks
	}

	/**
	 * Load and assign new tasks
	 * Normally there is no need to trigger this manually
	 */
	let loadVersion = 0
	async function loadTasks() {
		const version = ++loadVersion
		const params: TaskFilterParams = filterToApiParams(filters.value)

		const loadedTasks = await fetchTasks(params)
		if (version !== loadVersion) return
		tasks.value = new Map(loadedTasks.map(task => [task.id, task]))
	}

	/**
	 * Load tasks when filters change
	 */
	watch(
		filters,
		() => loadTasks(),
		{immediate: true, deep: true},
	)

	// Sync task updates from other views (e.g. task detail modal)
	const taskStore = useTaskStore()
	watch(
		() => taskStore.lastUpdatedTask,
		(updatedTask) => {
			if (updatedTask && tasks.value.has(updatedTask.id)) {
				tasks.value.set(updatedTask.id, updatedTask)
			}
		},
	)

	async function addTask(task: Partial<ITask>) {
		const newTask = await taskService.create(new TaskModel({
			...task,
			priority: tasktraceNewTaskStoredPriority(task.priority ?? null, isLocalBuild),
		}))
		tasks.value.set(newTask.id, newTask)

		return newTask
	}

	// Coalesce rapid drags on one row. Only a confirmed write can advance
	// its baseline. Other tasks can be saved independently.
	const pending = new Map<number, Drag>()

	async function saveDates(id: number, drag: Drag) {
		const current = () => pending.get(id) === drag && tasks.value.get(id) === drag.row
		try {
			while (current()) {
				const before: Dates = {}, changes: Dates = {}
				for (const [, key] of dateFields) {
					if (drag.target[key] === drag.confirmed[key]) continue
					before[key] = drag.confirmed[key]
					changes[key] = drag.target[key]
				}
				if (!Object.keys(changes).length) break
				const {data, conflict} = await saveTaskFields(id, before, changes)
				publishTasktraceTaskChanges([{task_id: id, project_id: drag.row.projectId}])
				if (!current()) return
				if (conflict) {
					// A queued drag was also based on the old dates. Never
					// silently resubmit it against another editor's version.
					for (const [, key] of dateFields) {
						if (key in drag.target && key in data) drag.confirmed[key] = data[key] ?? null
					}
					error({message: '甘特图日期已在其他地方修改，已加载最新日期，请核对后重试。'})
					return
				}
				Object.assign(drag.confirmed, changes)
			}
			if (current()) success('Saved')
		} catch (cause) {
			if (current()) error(cause)
		} finally {
			// A refresh can replace or remove the row while the request runs.
			// Never reinsert it or overwrite unrelated updates on rollback.
			if (current()) {
				for (const [field, key] of dateFields) {
					if (toISOStringOrNull(drag.row[field]) === drag.target[key] && drag.target[key] !== drag.confirmed[key]) {
						drag.row[field] = parseDateOrNull(drag.confirmed[key])
					}
				}
			}
			if (pending.get(id) === drag) pending.delete(id)
		}
	}

	async function updateTask(task: ITaskPartialWithId) {
		const row = tasks.value.get(task.id)
		if (!row) return
		const previous = pending.get(task.id)
		const drag: Drag = previous?.row === row ? previous : {row, confirmed: {}, target: {}}
		const next = {...row}
		let changed = false
		// The chart supplies only persisted date endpoints. A missing endpoint
		// can be synthetic, and an unchanged one must not block a peer's edit.
		for (const [field, key] of dateFields) {
			const value = task[field]
			if (value === undefined || toISOStringOrNull(row[field]) === toISOStringOrNull(value)) continue
			if (!(key in drag.confirmed)) drag.confirmed[key] = toISOStringOrNull(row[field])
			drag.target[key] = toISOStringOrNull(value)
			next[field] = value
			changed = true
		}
		if (!changed) return
		tasks.value.set(task.id, next)
		drag.row = tasks.value.get(task.id)!
		pending.set(task.id, drag)
		drag.saving ??= saveDates(task.id, drag)
		await drag.saving
	}


	return {
		tasks,

		isLoading,
		loadTasks,

		addTask,
		updateTask,
	}
}
