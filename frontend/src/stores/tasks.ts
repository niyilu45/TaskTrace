import {computed, ref} from 'vue'
import {acceptHMRUpdate, defineStore} from 'pinia'
import {useMutation} from '@tanstack/vue-query'
import router from '@/router'

import TaskService from '@/services/task'
import TaskAssigneeService from '@/services/taskAssignee'
import TaskDuplicateService from '@/services/taskDuplicateService'
import TaskDuplicateModel from '@/models/taskDuplicateModel'

import {cleanupItemText, parseTaskText, PREFIXES} from '@/modules/quickAddMagic'

import TaskAssigneeModel from '@/models/taskAssignee'
import TaskModel from '@/models/task'
import TaskReminderModel from '@/models/taskReminder'

import type {ITask} from '@/modelTypes/ITask'
import type {ITaskReminder} from '@/modelTypes/ITaskReminder'
import type {IUser} from '@/modelTypes/IUser'
import type {IAttachment} from '@/modelTypes/IAttachment'
import type {IProject} from '@/modelTypes/IProject'

import {REMINDER_PERIOD_RELATIVE_TO_TYPES} from '@/types/IReminderPeriodRelativeTo'

import {setModuleLoading} from '@/stores/helper'
import {useConfigStore} from '@/stores/config'
import {useProjectStore} from '@/stores/projects'
import {useKanbanStore} from '@/stores/kanban'
import {useBaseStore} from '@/stores/base'
import ProjectUserService from '@/services/projectUsers'
import {useAuthStore} from '@/stores/auth'
import TaskCollectionService, {type TaskFilterParams} from '@/services/taskCollection'
import {getRandomColorHex} from '@/helpers/color/randomColor'
import {runWrites} from '@/helpers/runWrites'
import {toISOStringOrNull} from '@/helpers/time/toISOStringOrNull'
import {error} from '@/message'
import {REPEAT_TYPES} from '@/types/IRepeatAfter'
import {TASK_REPEAT_MODES} from '@/types/IRepeatMode'
import {taskLabelsCreate, taskLabelsDelete, tasksCreate} from '@/client/generated'
import type {Label, Task as ApiTask} from '@/client/generated'
import {isLocalBuild} from '@/helpers/tasktraceLocal'
import {saveTaskFields} from '@/helpers/saveTaskFields'
import {tasktraceNewTaskStoredPriority} from '@/helpers/tasktracePriority'
import {undoGroupHeaders} from '@/helpers/tasktraceUndo'
import {withTaskSaveDeadline} from '@/helpers/taskSave'
import {MAX_TASK_DEPTH, TASK_DEPTH_MESSAGE} from '@/helpers/taskHierarchyDepth'
import {publishTasktraceTaskChanges, tasktraceDeletionScope} from '@/helpers/tasktraceTaskEvents'
import {
	createLabelMutationOptions,
	ensureLabels,
	getLabelByExactTitle,
	refreshLabels,
} from '@/client/queries/labels'
import {queryClient} from '@/client/queryClient'

async function createTaskWithUndo(taskService: TaskService, task: ITask, headers: Record<string, string>, signal?: AbortSignal) {
	const processed = taskService.beforeCreate(task) as unknown as ApiTask
	// The v2 schema rejects the adapter's frontend-only properties. Keep the
	// same create fields as TaskService.bulkCreate, including quick-add dates.
	const body: ApiTask = {
		title: processed.title,
		description: processed.description,
		done: processed.done,
		status: processed.status,
		due_date: processed.due_date,
		start_date: processed.start_date,
		end_date: processed.end_date,
		priority: processed.priority,
		hex_color: processed.hex_color,
		percent_done: processed.percent_done,
		repeat_after: processed.repeat_after,
		repeat_mode: processed.repeat_mode,
		is_favorite: processed.is_favorite,
		bucket_id: processed.bucket_id,
		parent_task_id: task.parentTaskId || undefined,
		assignees: processed.assignees?.map(a => ({id: a.id, username: a.username})),
		reminders: processed.reminders?.map(r => ({reminder: r.reminder, relative_period: r.relative_period, relative_to: r.relative_to})),
	}
	const {data} = await tasksCreate({path: {project: task.projectId}, body, headers, signal})
	if (!data.id) throw new Error('创建任务返回了无效结果，请刷新后检查。')
	return taskService.modelCreateFactory(data as unknown as Partial<ITask>)
}

// Single-task writes are journaled by TaskTrace. Keep one result slot per input
// so only missing tasks are retried.
export async function createTasksWithUndo(taskService: TaskService, tasks: ITask[], headers: Record<string, string>) {
	const created: (ITask | null)[] = new Array(tasks.length).fill(null)
	let error: unknown = null
	// Each create prepends to its project's views; reverse writes preserve input order.
	for (let index = tasks.length - 1; index >= 0; index--) {
		try {
			created[index] = await createTaskWithUndo(taskService, tasks[index], headers)
		} catch (cause) {
			error = cause
			break
		}
	}
	return {tasks: created, error}
}
export type QuickAddTaskPreparation = {
	prepared?: {task: TaskModel, parsedLabels: string[]},
}

export type HierarchyCreateEntry = {
	title: string,
	projectId: number,
	parentIndex?: number | null,
	previous?: ITask | null,
	requestKey?: string,
	preparation?: QuickAddTaskPreparation,
}

async function createTaskHierarchyWithUndo(taskService: TaskService, tasks: ITask[], entries: HierarchyCreateEntry[], headers: Record<string, string>) {
	const created = entries.map(entry => entry.previous ?? null)
	async function create(index: number): Promise<ITask> {
		const existing = created[index]
		if (existing) return existing
		const {parentIndex, requestKey} = entries[index]
		const parent = parentIndex == null ? null : await create(parentIndex)
		const task = tasks[index]
		if (parent) {
			task.parentTaskId = parent.id
			task.projectId = parent.projectId
		}
		const requestHeaders = requestKey ? {...headers, 'Idempotency-Key': requestKey} : headers
		const saved = await withTaskSaveDeadline(signal => createTaskWithUndo(taskService, task, requestHeaders, signal))
		created[index] = saved
		if (parent) {
			saved.parentTaskId = parent.id
			saved.relatedTasks.parenttask = [{...parent, relatedTasks: {}}]
			parent.relatedTasks.subtask = [...(parent.relatedTasks.subtask ?? []), {...saved, relatedTasks: {}}]
		}
		return saved
	}

	let error: unknown = null
	// Create each ancestor before its descendants, while preserving normal
	// order for siblings in views that put the most recent task first.
	for (let index = tasks.length - 1; index >= 0; index--) {
		try {
			await create(index)
		} catch (cause) {
			error = cause
			break
		}
	}
	return {tasks: created, error}
}

interface MatchedAssignee extends IUser {
	match: string,
}

export function buildDefaultRemindersForQuickAdd(
	defaults: readonly ITaskReminder[] | undefined,
	dueDate: string | null,
): ITaskReminder[] {
	if (!dueDate) {
		return []
	}
	if (!defaults || defaults.length === 0) {
		return []
	}
	return defaults.map(d => new TaskReminderModel({
		reminder: null,
		relativePeriod: d.relativePeriod,
		relativeTo: REMINDER_PERIOD_RELATIVE_TO_TYPES.DUEDATE,
	}))
}

// IDEA: maybe use a small fuzzy search here to prevent errors
function findPropertyByValue(object, key, value, fuzzy = false) {
	return Object.values(object).find(l => {
		if (fuzzy) {
			return l[key]?.toLowerCase().includes(value.toLowerCase())
		}
	
		return l[key]?.toLowerCase() === value.toLowerCase()
	})
}

// Check if the user exists in the search results
function validateUser(
	users: IUser[],
	query: IUser['username'] | IUser['name'] | IUser['email'],
) {
	if (users.length === 1) {
		return (
			findPropertyByValue(users, 'username', query, true) ||
			findPropertyByValue(users, 'name', query, true) ||
			findPropertyByValue(users, 'email', query, true)
		)
	}
	
	return (
		findPropertyByValue(users, 'username', query) ||
		findPropertyByValue(users, 'name', query) ||
		findPropertyByValue(users, 'email', query)
	)
}

// Check if the label exists
function validateLabel(labels: Label[], label: string) {
	return getLabelByExactTitle(labels, label)
}

async function addLabelToTask(task: ITask, label: Label) {
	if (typeof label.id === 'undefined') {
		throw new Error('Cannot add a label without an id')
	}

	const {data} = await taskLabelsCreate({
		path: {task: task.id},
		body: {label_id: label.id},
	})
	task.labels.push(label)
	return data
}

async function findAssignees(parsedTaskAssignees: string[], projectId: number): Promise<MatchedAssignee[]> {
	if (parsedTaskAssignees.length <= 0) {
		return []
	}

	const userService = new ProjectUserService()
	const assignees = parsedTaskAssignees.map(async a => {
		const users = (await userService.getAll({projectId}, {s: a}))
			.map(u => ({
				...u,
				match: a,
			}))
		return validateUser(users, a)
	})

	const validatedUsers = await Promise.all(assignees) 
	return validatedUsers.filter((item) => Boolean(item))
}

export const useTaskStore = defineStore('task', () => {
	const baseStore = useBaseStore()
	const kanbanStore = useKanbanStore()
	const projectStore = useProjectStore()
	const authStore = useAuthStore()
	// Explicit client: store setup may run outside a component, where inject() is unavailable.
	const createLabelMutation = useMutation(createLabelMutationOptions(), queryClient)
	const configStore = useConfigStore()

	const tasks = ref<{ [id: ITask['id']]: ITask }>({}) // TODO: or is this ITask[]
	const isLoading = ref(false)
	const draggedTask = ref<ITask | null>(null)
	const lastUpdatedTask = ref<ITask | null>(null)

	const hasTasks = computed(() => Object.keys(tasks.value).length > 0)

	function setIsLoading(newIsLoading: boolean) {
		isLoading.value = newIsLoading
	}

	function setDraggedTask(task: ITask | null) {
		draggedTask.value = task
	}

	function setTasks(newTasks: ITask[]) {
		newTasks.forEach(task => {
			tasks.value[task.id] = task
		})
	}

	async function loadTasks(
		params: TaskFilterParams, 
		projectId: IProject['id'] | null = null,
	) {
		
		if (!params.filter_timezone || params.filter_timezone === '') {
			params.filter_timezone = authStore.settings.timezone
		}

		const cancel = setModuleLoading(setIsLoading)
		try {
			const model = {}
			let taskCollectionService = new TaskService()
			if (projectId !== null) {
				model.projectId = projectId
				taskCollectionService = new TaskCollectionService()
			}
			tasks.value = await taskCollectionService.getAll(model, params)
			baseStore.setHasTasks(tasks.value.length > 0)
			return tasks.value
		} finally {
			cancel()
		}
	}

	async function update(task: ITask) {
		const cancel = setModuleLoading(setIsLoading)

		const taskService = new TaskService()
		try {
			const updatedTask = await taskService.update(task)
			kanbanStore.ensureTaskIsInCorrectBucket(updatedTask)
			lastUpdatedTask.value = updatedTask
			return updatedTask
		} finally {
			cancel()
		}
	}

	async function deleteTask(task: ITask) {
		const scope = tasktraceDeletionScope(task, Object.values(tasks.value), isLocalBuild)
		const taskService = new TaskService()
		const response = await taskService.delete(task)
		for (const id of scope.ids) {
			kanbanStore.removeTaskInBucket(scope.tasks.get(id) ?? new TaskModel({id}))
			delete tasks.value[id]
		}
		for (const known of Object.values(tasks.value)) {
			let changed = false
			const relatedTasks = Object.fromEntries(Object.entries(known.relatedTasks ?? {}).map(([kind, related]) => {
				const remaining = (related ?? []).filter(item => !scope.ids.has(item.id))
				if (remaining.length !== related?.length) changed = true
				return [kind, remaining]
			}))
			// Replace the cache entry without briefly promoting stale list children
			// to independent tasks while the authoritative collection is reloaded.
			if (changed) tasks.value[known.id] = {...known, relatedTasks}
		}
		if (lastUpdatedTask.value && scope.ids.has(lastUpdatedTask.value.id)) lastUpdatedTask.value = null
		publishTasktraceTaskChanges([
			...[...scope.ids].map(id => ({task_id: id, project_id: scope.tasks.get(id)?.projectId ?? task.projectId, deleted: true})),
			...[...scope.parents].map(id => ({task_id: id, project_id: scope.tasks.get(id)?.projectId ?? task.projectId, related_task_id: task.id})),
		])
		return response
	}

	// Adds a task attachment in store.
	// This is an action to be able to commit other mutations
	function addTaskAttachment({
		taskId,
		attachment,
	}: {
		taskId: ITask['id']
		attachment: IAttachment
	}) {
		const t = kanbanStore.getTaskById(taskId)
		if (t.task !== null) {
			const attachments = [
				...t.task.attachments,
				attachment,
			]

			const newTask = {
				...t,
				task: {
					...t.task,
					attachments,
				},
			}
			kanbanStore.setTaskInBucketByIndex(newTask)
		}
	}

	async function addAssignee({
		user,
		taskId,
	}: {
		user: IUser,
		taskId: ITask['id']
	}) {
		const cancel = setModuleLoading(setIsLoading)
		
		try {
			const taskAssigneeService = new TaskAssigneeService()
			const r = await taskAssigneeService.create(new TaskAssigneeModel({
				userId: user.id,
				taskId: taskId,
			}))
			const t = kanbanStore.getTaskById(taskId)
			if (t.task === null) {
				// Don't try further adding a label if the task is not in kanban
				// Usually this means the kanban board hasn't been accessed until now.
				// Vuex seems to have its difficulties with that, so we just log the error and fail silently.
				console.debug('Could not add assignee to task in kanban, task not found', t)
				return r
			}

			kanbanStore.setTaskInBucketByIndex({
				...t,
				task: {
					...t.task,
					assignees: [
						...t.task.assignees,
						user,
					],
				},
			})

			return r
		} finally {
			cancel()
		}
	}

	async function removeAssignee({
		user,
		taskId,
	}: {
		user: IUser,
		taskId: ITask['id']
	}) {
		const taskAssigneeService = new TaskAssigneeService()
		const response = await taskAssigneeService.delete(new TaskAssigneeModel({
			userId: user.id,
			taskId: taskId,
		}))
		const t = kanbanStore.getTaskById(taskId)
		if (t.task === null) {
			// Don't try further adding a label if the task is not in kanban
			// Usually this means the kanban board hasn't been accessed until now.
			// Vuex seems to have its difficulties with that, so we just log the error and fail silently.
			console.debug('Could not remove assignee from task in kanban, task not found', t)
			return response
		}

		const assignees = t.task.assignees.filter(({ id }) => id !== user.id)

		kanbanStore.setTaskInBucketByIndex({
			...t,
			task: {
				...t.task,
				assignees,
			},
		})
		return response

	}

	async function addLabel({
		label,
		taskId,
	} : {
		label: Label,
		taskId: ITask['id']
	}) {
		if (typeof label.id === 'undefined') {
			throw new Error('Cannot add a label without an id')
		}

		const {data} = await taskLabelsCreate({
			path: {task: taskId},
			body: {label_id: label.id},
		})
		const t = kanbanStore.getTaskById(taskId)
		if (t.task === null) {
			// Don't try further adding a label if the task is not in kanban
			// Usually this means the kanban board hasn't been accessed until now.
			// Vuex seems to have its difficulties with that, so we just log the error and fail silently.
			console.debug('Could not add label to task in kanban, task not found', {taskId, t})
			return data
		}

		kanbanStore.setTaskInBucketByIndex({
			...t,
			task: {
				...t.task,
				labels: [
					...t.task.labels,
					label,
				],
			},
		})

		return data
	}

	async function removeLabel(
		{label, taskId}:
		{label: Label, taskId: ITask['id']},
	) {
		if (typeof label.id === 'undefined') {
			throw new Error('Cannot remove a label without an id')
		}

		const {data} = await taskLabelsDelete({
			path: {task: taskId, label: label.id},
		})
		const t = kanbanStore.getTaskById(taskId)
		if (t.task === null) {
			// Don't try further adding a label if the task is not in kanban
			// Usually this means the kanban board hasn't been accessed until now.
			// Vuex seems to have its difficulties with that, so we just log the error and fail silently.
			console.debug('Could not remove label from task in kanban, task not found', t)
			return data
		}

		// Remove the label from the project
		const labels = t.task.labels.filter(({ id }) => id !== label.id)

		kanbanStore.setTaskInBucketByIndex({
			...t,
			task: {
				...t.task,
				labels,
			},
		})

		return data
	}
	
	async function ensureLabelsExist(labels: string[]): Promise<Label[]> {
		const all = [...new Set(labels)]
		let availableLabels: Label[] = []
		let labelsLoaded = false
		try {
			availableLabels = await ensureLabels()
			labelsLoaded = true
		} catch (e) {
			console.debug('Could not load labels before creating them from quick add magic', e)
		}

		const hasMissingLabels = all.some(labelTitle => !validateLabel(availableLabels, labelTitle))
		if (labelsLoaded && hasMissingLabels) {
			try {
				availableLabels = await refreshLabels()
			} catch (e) {
				console.debug('Could not refresh labels before creating them from quick add magic', e)
			}
		}

		const mustCreateLabel = all.map(async labelTitle => {
			let label = validateLabel(availableLabels, labelTitle)
			if (typeof label === 'undefined') {
				try {
					label = await createLabelMutation.mutateAsync({
						title: labelTitle,
						hex_color: getRandomColorHex(),
					})
				} catch (e) {
					// Link shares may not create labels; skip it instead of aborting task creation.
					console.debug('Could not create label from quick add magic', {labelTitle, e})
					return undefined
				}
			}
			return label
		})
		const resolved = await Promise.all(mustCreateLabel)
		return resolved.filter((label): label is Label => typeof label !== 'undefined')
	}

	// Do everything that is involved in finding, creating and adding the label to the task
	async function addLabelsToTask(
		{ task, parsedLabels }:
		{ task: ITask, parsedLabels: string[] },
	) {
		if (parsedLabels.length <= 0) {
			return task
		}

		const labels = await ensureLabelsExist(parsedLabels)
		await runWrites(labels, l => addLabelToTask(task, l), configStore.concurrentWrites)
		return task
	}

	function findProjectId(
		{ project: projectName, projectId }:
		{ project: string, projectId: IProject['id'] }) {
		let foundProjectId = null

		// Uses the following ways to get the project id of the new task:
		//  1. If specified in quick add magic, look in store if it exists and use it if it does
		if (typeof projectName !== 'undefined' && projectName !== null) {
			let project = projectStore.findProjectByExactname(projectName)
			
			if (project === null) {
				project = projectStore.findProjectByIdentifier(projectName)
			}
			
			foundProjectId = project === null ? null : project.id
			if (foundProjectId !== null) {
				return foundProjectId
			}
		}
		
		//  2. Else check if a project was passed as parameter
		if (foundProjectId === null && projectId !== 0) {
			foundProjectId = projectId
		}
	
		//  3. Otherwise use the id from the route parameter
		const projectIdFromRoute = Number(router.currentRoute.value.params.projectId)
		if (typeof router.currentRoute.value.params.projectId !== 'undefined' && projectIdFromRoute > 0) {
			foundProjectId = projectIdFromRoute
		}
		
		//  4. If none of the above worked, reject the promise with an error.
		if (typeof foundProjectId === 'undefined' || projectId === null) {
			throw new Error('NO_PROJECT')
		}
	
		return foundProjectId
	}
	
	async function buildTaskFromQuickAddTitle({
		title,
		bucketId,
		projectId,
		position,
		parentTaskId,
	} :
		Partial<ITask>,
	useProvidedProject = Boolean(parentTaskId),
	preparation?: QuickAddTaskPreparation,
	): Promise<{task: TaskModel, parsedLabels: string[]}> {
		if (preparation?.prepared) return preparation.prepared
		const quickAddMagicMode = authStore.settings.frontendSettings.quickAddMagicMode
		const parsedTask = parseTaskText(title, quickAddMagicMode)

		if(parsedTask.text === '') {
			const prepared = {
				task: new TaskModel({
					title,
					projectId,
					bucketId,
					position,
					parentTaskId,
					priority: tasktraceNewTaskStoredPriority(null, isLocalBuild),
				}),
				parsedLabels: [],
			}
			if (preparation) preparation.prepared = prepared
			return prepared
		}

		const foundProjectId = useProvidedProject ? projectId : findProjectId({
			project: parsedTask.project,
			projectId: projectId || 0,
		})

		if (!foundProjectId) {
			throw new Error('NO_PROJECT')
		}

		const assignees = await findAssignees(parsedTask.assignees, foundProjectId)

		// Only clean up those assignees from the task title which actually exist
		let cleanedTitle = parsedTask.text
		if (assignees.length > 0) {
			const assigneePrefix = PREFIXES[quickAddMagicMode]?.assignee
			if (assigneePrefix) {
				cleanedTitle = cleanupItemText(cleanedTitle, assignees.map(a  => a.match), assigneePrefix)
			}
		}

		// I don't know why, but it all goes up in flames when I just pass in the date normally.
		const dueDate = toISOStringOrNull(parsedTask.date)

		const task = new TaskModel({
			title: cleanedTitle,
			projectId: foundProjectId,
			dueDate,
			priority: tasktraceNewTaskStoredPriority(parsedTask.priority, isLocalBuild),
			assignees,
			bucketId: bucketId || 0,
			position,
			parentTaskId,
		})
		task.repeatAfter = parsedTask.repeats
		task.reminders = buildDefaultRemindersForQuickAdd(
			authStore.settings.frontendSettings.quickAddDefaultReminders,
			dueDate,
		)

		if (parsedTask.repeats?.type === REPEAT_TYPES.Months && parsedTask.repeats?.amount === 1) {
			task.repeatMode = TASK_REPEAT_MODES.REPEAT_MODE_MONTH
		}

		const prepared = {task, parsedLabels: parsedTask.labels}
		if (preparation) preparation.prepared = prepared
		return prepared
	}

	async function createNewTask({
		title,
		bucketId,
		projectId,
		position,
		parentTaskId,
	} :
		Partial<ITask>,
	headers?: Record<string, string>,
	preparation?: QuickAddTaskPreparation,
	) {
		const cancel = setModuleLoading(setIsLoading)
		try {
			const {task, parsedLabels} = await buildTaskFromQuickAddTitle({
				title,
				bucketId,
				projectId,
				position,
				parentTaskId,
			}, Boolean(parentTaskId), preparation)

			const taskService = new TaskService()
			if (parentTaskId) {
				const createdTask = await withTaskSaveDeadline(signal => createTaskWithUndo(taskService, task, headers ?? undoGroupHeaders(), signal))
				// Label links are separate writes. A failure here cannot undo the
				// committed child or require the user to submit its title again.
				void addLabelsToTask({task: createdTask, parsedLabels}).catch(cause => {
					console.debug('Could not add Quick Add labels to the new child task', cause)
					error({message: '子任务已添加，部分标签未能保存。'})
				})
				return createdTask
			}

			const createdTask = await taskService.create(task)
			return await addLabelsToTask({task: createdTask, parsedLabels})
		} finally {
			cancel()
		}
	}

	// Returns the created tasks aligned 1:1 with entries (null = not created),
	// error is null when nothing failed.
	async function createNewTasksBulk(
		entries: HierarchyCreateEntry[],
		headers = undoGroupHeaders(),
	): Promise<{tasks: (ITask | null)[], error: unknown}> {
		const cancel = setModuleLoading(setIsLoading)
		try {
			const hierarchy = isLocalBuild && entries.some(entry => entry.parentIndex != null || entry.requestKey)
			if (hierarchy) {
				const depths: number[] = []
				for (const [index, {parentIndex}] of entries.entries()) {
					if (parentIndex != null && (parentIndex < 0 || parentIndex >= index)) throw new Error('无法识别子任务的上级。')
					const depth = parentIndex == null ? 1 : depths[parentIndex] + 1
					if (depth > MAX_TASK_DEPTH) throw new Error(TASK_DEPTH_MESSAGE)
					depths.push(depth)
				}
			}

			const built = await Promise.all(entries.map(({title, projectId, parentIndex, preparation}) =>
				buildTaskFromQuickAddTitle({title, projectId}, hierarchy && parentIndex != null, preparation),
			))

			const taskService = new TaskService()
			const buildTasks = built.map(entry => entry.task)
			const {tasks, error: bulkError} = hierarchy
				? await createTaskHierarchyWithUndo(taskService, buildTasks, entries, headers)
				: isLocalBuild
					? await createTasksWithUndo(taskService, buildTasks, headers)
					: await taskService.bulkCreate(buildTasks)

			// Labels remain a separate existing operation. If added after creation,
			// server undo safely refuses to remove that task's newer dependencies.

			const withLabels = built
				.map(({parsedLabels}, index) => ({task: entries[index].previous ? null : tasks[index], parsedLabels}))
				.filter(c => c.task !== null && c.parsedLabels.length > 0)

			try {
				await runWrites(
					withLabels,
					c => addLabelsToTask({task: c.task as ITask, parsedLabels: c.parsedLabels}),
					configStore.concurrentWrites,
				)
			} catch (e) {
				// The tasks exist by now, so failing here must not look like the
				// whole creation failed — the caller would let the user resubmit.
				error(e)
			}

			return {tasks, error: bulkError}
		} finally {
			cancel()
		}
	}
	
	async function setCoverImage(task: ITask, attachment: IAttachment | null) {
		return update({
			...task,
			coverImageAttachmentId: attachment ? attachment.id : 0,
		})
	}
	
	async function toggleFavorite(task: ITask) {
		const {data, conflict} = await saveTaskFields(task.id, {is_favorite: task.isFavorite}, {is_favorite: !task.isFavorite})
		if (conflict) throw new Error('收藏状态已在其他窗口变更，请刷新后重试。')
		task = {...task, isFavorite: !!data.is_favorite}
		
		// reloading the projects list so that the Favorites project shows up or is hidden when there are (or are not) favorite tasks
		await projectStore.loadAllProjects() 
		
		return task
	}

	async function duplicateTask(taskId: ITask['id']) {
		const cancel = setModuleLoading(setIsLoading)
		try {
			const taskDuplicateService = new TaskDuplicateService()
			const response = await taskDuplicateService.create(new TaskDuplicateModel({taskId}))
			return response.duplicatedTask
		} finally {
			cancel()
		}
	}

	async function markTaskAsRead(taskId: ITask['id']) {
		const taskService = new TaskService()
		await taskService.markTaskAsRead(taskId)
		
		const t = kanbanStore.getTaskById(taskId)
		if (t.task !== null) {
			kanbanStore.setTaskInBucket({
				...t.task,
				isUnread: false,
			})
		}
		
		if (tasks.value[taskId]) {
			tasks.value[taskId] = {
				...tasks.value[taskId],
				isUnread: false,
			}
		}
	}

	return {
		tasks,
		isLoading,
		draggedTask,
		lastUpdatedTask,

		hasTasks,

		setTasks,
		setDraggedTask,
		loadTasks,
		update,
		delete: deleteTask, // since delete is a reserved word we have to alias here
		addTaskAttachment,
		addAssignee,
		removeAssignee,
		addLabel,
		removeLabel,
		addLabelsToTask,
		createNewTask,
		createNewTasksBulk,
		setCoverImage,
		findProjectId,
		ensureLabelsExist,
		toggleFavorite,
		duplicateTask,
		markTaskAsRead,
	}
})

// support hot reloading
if (import.meta.hot) {
	import.meta.hot.accept(acceptHMRUpdate(useTaskStore, import.meta.hot))
}
