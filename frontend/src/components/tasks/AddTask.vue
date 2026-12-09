<template>
	<div
		ref="taskAdd"
		class="task-add"
	>
		<div class="add-task__field field">
			<p class="control task-input-wrapper">
				<label
					class="is-sr-only"
					:for="textareaId"
				>
					{{ $t('project.list.addPlaceholder') }}
				</label>
				<span class="icon is-small task-icon">
					<Icon icon="tasks" />
				</span>
				<textarea
					:id="textareaId"
					ref="newTaskInput"
					v-model="newTaskTitle"
					v-focus
					class="add-task-textarea input"
					:class="{'textarea-empty': newTaskTitle.trim() === ''}"
					:placeholder="$t('project.list.addPlaceholder')"
					:disabled="loading"
					rows="1"
					@keydown="resetEmptyTitleError"
					@keydown.enter="handleEnter"
					@keydown.esc="blurTaskInput"
				/>
				<QuickAddMagic
					:highlight-hint-icon="taskAddHovered"
				/>
			</p>
			<p class="control">
				<XButton
					class="add-task-button"
					:disabled="newTaskTitle.trim() === '' || loading || undefined"
					icon="plus"
					:loading="loading"
					:aria-label="$t('project.list.add')"
					@click="addTask()"
				>
					<span class="button-text">
						{{ $t('project.list.add') }}
					</span>
				</XButton>
			</p>
		</div>
		<Expandable :open="errorMessage !== ''">
			<p
				v-if="errorMessage !== ''"
				class="pbs-3 mbs-0 help is-danger"
			>
				{{ errorMessage }}
			</p>
		</Expandable>
	</div>
</template>

<script setup lang="ts">
import {computed, ref} from 'vue'
import {useTasktraceUndoGuard, undoInProgress, undoGroupHeaders} from '@/helpers/tasktraceUndo'
import {isLocalBuild} from '@/helpers/tasktraceLocal'
import {createSubtaskRequestKey} from '@/helpers/taskHierarchyDepth'
import {publishTasktraceTaskChanges} from '@/helpers/tasktraceTaskEvents'
import {useI18n} from 'vue-i18n'
import {useElementHover} from '@vueuse/core'
import {useRouter} from 'vue-router'

import {RELATION_KIND} from '@/types/IRelationKind'
import type {ITask} from '@/modelTypes/ITask'

import Expandable from '@/components/base/Expandable.vue'
import QuickAddMagic from '@/components/tasks/partials/QuickAddMagic.vue'
import {parseSubtasksViaIndention, type TaskWithParent} from '@/helpers/parseSubtasksViaIndention'
import TaskRelationService from '@/services/taskRelation'
import TaskRelationModel from '@/models/taskRelation'
import {getLabelsFromPrefix} from '@/modules/quickAddMagic'
import {runWrites} from '@/helpers/runWrites'
import {error, getErrorText} from '@/message'
import {taskSaveFailureMessage, taskSaveStatus} from '@/helpers/taskSave'

import {useAuthStore} from '@/stores/auth'
import {useConfigStore} from '@/stores/config'
import {useTaskStore, type HierarchyCreateEntry, type QuickAddTaskPreparation} from '@/stores/tasks'

import {useAutoHeightTextarea} from '@/composables/useAutoHeightTextarea'

const emit = defineEmits<{
	tasksAdded: [tasks: ITask[]],
}>()

const textareaId = computed(() => `task-add-textarea-${Math.random().toString(36).substr(2, 9)}`)

const newTaskTitle = ref('')
const {textarea: newTaskInput} = useAutoHeightTextarea(newTaskTitle)

const {t} = useI18n({useScope: 'global'})
const authStore = useAuthStore()
const configStore = useConfigStore()
const taskStore = useTaskStore()
const router = useRouter()

// enable only if we don't have a modal
// onStartTyping(() => {
// 	if (newTaskInput.value === null || document.activeElement === newTaskInput.value) {
// 		return
// 	}
// 	newTaskInput.value.focus()
// })

const taskAdd = ref<HTMLElement | null>(null)
const taskAddHovered = useElementHover(taskAdd)

const errorMessage = ref('')

function resetEmptyTitleError() {
	if (!newTaskTitle.value.trim()) {
		errorMessage.value = ''
	}
}

type PendingHierarchyRow = {
	key: string,
	preparation: QuickAddTaskPreparation,
	task: ITask | null,
}
let pendingHierarchy: {
	projectId: number,
	headers: Record<string, string>,
	rows: Map<string, PendingHierarchyRow>,
} | undefined
const adding = ref(false)
const loading = computed(() => adding.value || taskStore.isLoading)
useTasktraceUndoGuard(() => !!newTaskTitle.value.trim() || loading.value, '请先添加或清空新任务草稿，再撤销。')

async function addTask() {
	if (newTaskTitle.value.trim() === '') {
		errorMessage.value = t('project.create.addTitleRequired')
		return
	}
	errorMessage.value = ''

	if (loading.value || undoInProgress.value) {
		return
	}

	const taskTitleBackup = newTaskTitle.value
	const tasksToCreate = parseSubtasksViaIndention(taskTitleBackup, authStore.settings.frontendSettings.quickAddMagicMode)
	const currentProjectId = Number(router.currentRoute.value.params.projectId) || authStore.settings.defaultProjectId || 0
	const previousAttempt = pendingHierarchy?.projectId === currentProjectId ? pendingHierarchy : undefined
	const hierarchy = isLocalBuild && (previousAttempt || tasksToCreate.some(task => task.parentIndex != null))
	const attempt = hierarchy ? {
		projectId: currentProjectId,
		headers: previousAttempt?.headers ?? undoGroupHeaders(),
		rows: new Map<string, PendingHierarchyRow>(),
	} : undefined

	adding.value = true
	try {
		if (tasksToCreate.length === 0) {
			errorMessage.value = t('project.create.addTitleRequired')
			return
		}
		if (!attempt) {
			// Ensure all labels exist before independent bulk writes to avoid
			// trying to create a label multiple times.
			const allLabels = tasksToCreate.flatMap(({title}) => getLabelsFromPrefix(title, authStore.settings.frontendSettings.quickAddMagicMode) ?? [])
			const requested = [...new Set(allLabels)]
			const resolved = await taskStore.ensureLabelsExist(requested)
			const available = new Set(resolved.map(label => (label.title ?? '').toLowerCase()))
			const missing = requested.filter(title => !available.has(title.toLowerCase()))
			if (missing.length > 0) error({message: t('task.label.createFailed', {labels: missing.join(', ')})})
		}

		const entries: HierarchyCreateEntry[] = []
		const rowIds: string[] = []
		const repetitions = new Map<string, number>()
		for (const {title, project, parentIndex} of tasksToCreate) {
			const projectId = attempt && parentIndex != null
				? entries[parentIndex].projectId
				: (project !== null ? taskStore.findProjectId({project, projectId: 0}) : currentProjectId) || authStore.settings.defaultProjectId || 0
			if (!attempt) {
				entries.push({title, projectId})
				continue
			}

			// Keep the keys and committed tasks of unaffected rows when the user
			// corrects a failed line. Duplicate sibling titles remain distinct.
			const branch = `${parentIndex == null ? '' : rowIds[parentIndex]}/${JSON.stringify([projectId, title])}`
			const count = (repetitions.get(branch) ?? 0) + 1
			repetitions.set(branch, count)
			const rowId = `${branch}:${count}`
			const row = previousAttempt?.rows.get(rowId) ?? {key: createSubtaskRequestKey(), preparation: {}, task: null}
			rowIds.push(rowId)
			attempt.rows.set(rowId, row)
			entries.push({title, projectId, parentIndex, previous: row.task, requestKey: row.key, preparation: row.preparation})
		}
		if (attempt) pendingHierarchy = attempt

		newTaskTitle.value = ''

		const bulk = await taskStore.createNewTasksBulk(entries, attempt?.headers ?? undoGroupHeaders())
		if (attempt) {
			const added = bulk.tasks.filter((task, index): task is ITask => !!task && !entries[index].previous)
			bulk.tasks.forEach((task, index) => {
				const row = attempt.rows.get(rowIds[index])
				if (row && task) row.task = task
			})
			if (added.length) {
				emit('tasksAdded', added)
				publishTasktraceTaskChanges(added.map(task => task.parentTaskId
					? {task_id: task.parentTaskId, related_task_id: task.id, project_id: task.projectId}
					: {task_id: task.id, project_id: task.projectId},
				))
			}
			if (bulk.error !== null) {
				newTaskTitle.value = taskTitleBackup
				const detail = taskSaveStatus(bulk.error) === 403 ? taskSaveFailureMessage(bulk.error) : getErrorText(bulk.error)
				errorMessage.value = `已添加 ${bulk.tasks.filter(Boolean).length} 项，重试将继续添加剩余条目。${detail}`
			} else {
				pendingHierarchy = undefined
			}
			return
		}

		// Duplicate titles remain separate task rows in the upstream entry point.
		const createdTasks = new Map<ITask['title'], ITask>()
		const allCreated: ITask[] = []
		entries.forEach(({title}, index) => {
			const task = bulk.tasks[index]
			if (!task) return
			createdTasks.set(title, task)
			allCreated.push(task)
		})

		const taskRelationService = new TaskRelationService()
		const allParentTasks = tasksToCreate.filter(t => t.parent !== null).map(t => t.parent)
		const createRelation = async (t: TaskWithParent) => {
			const createdTask = createdTasks.get(t.title)
			if (typeof createdTask === 'undefined') {
				return
			}

			const isParent = allParentTasks.includes(t.title)
			if (t.parent === null && !isParent) {
				return
			}

			const createdParentTask = createdTasks.get(t.parent ?? '')
			if (typeof createdTask === 'undefined' || typeof createdParentTask === 'undefined') {
				return
			}

			const rel = await taskRelationService.create(new TaskRelationModel({
				taskId: createdTask.id,
				otherTaskId: createdParentTask.id,
				relationKind: RELATION_KIND.PARENTTASK,
			}))

			if (typeof createdTask.relatedTasks === 'undefined') {
				createdTask.relatedTasks = {}
			}
			if (typeof createdTask.relatedTasks[RELATION_KIND.PARENTTASK] === 'undefined') {
				createdTask.relatedTasks[RELATION_KIND.PARENTTASK] = []
			}
			createdTask.relatedTasks[RELATION_KIND.PARENTTASK].push({
				...createdParentTask,
				relatedTasks: {}, // To avoid endless references
			})

			if (typeof createdParentTask.relatedTasks === 'undefined') {
				createdParentTask.relatedTasks = {}
			}
			if (typeof createdParentTask.relatedTasks[RELATION_KIND.SUBTASK] === 'undefined') {
				createdParentTask.relatedTasks[RELATION_KIND.SUBTASK] = []
			}
			createdParentTask.relatedTasks[RELATION_KIND.SUBTASK].push({
				...createdTask,
				relatedTasks: {}, // To avoid endless references
			})

			return rel
		}

		try {
			await runWrites(tasksToCreate, createRelation, configStore.concurrentWrites)
		} catch (e) {
			// The tasks themselves exist by now — reporting and moving on beats
			// restoring the input and letting the user duplicate all of them.
			error(e)
		}

		if (allCreated.length > 0) {
			emit('tasksAdded', allCreated)
		}

		if (bulk.error !== null) {
			newTaskTitle.value = isLocalBuild ? entries.filter((_, index) => !bulk.tasks[index]).map(entry => entry.title).join('\n') : taskTitleBackup
			error(bulk.error)
		}
	} catch (e) {
		newTaskTitle.value = taskTitleBackup
		if (e instanceof Error && e.message === 'NO_PROJECT') {
			errorMessage.value = t('project.create.addProjectRequired')
			return
		}
		errorMessage.value = getErrorText(e)
	} finally {
		adding.value = false
	}
}

function handleEnter(e: KeyboardEvent) {
	// when pressing shift + enter we want to continue as we normally would. Otherwise, we want to create 
	// the new task(s). The vue event modifier don't allow this, hence this method.
	if (e.shiftKey) {
		return
	}

	if (e.isComposing) {
		return
	}

	e.preventDefault()
	addTask()
}

function focusTaskInput() {
	newTaskInput.value?.focus()
}

function blurTaskInput() {
	newTaskInput.value?.blur()
}

defineExpose({
	focusTaskInput,
})
</script>

<style lang="scss" scoped>
.task-add,
	// overwrite bulma styles
.task-add .add-task__field {
	margin-block-end: 0;
}

.task-add .add-task__field {
	display: flex;
	justify-content: flex-start;
	gap: .75rem;

	.control {
		flex-shrink: 0;
		margin-block-end: 0;
	}
}

.task-input-wrapper {
	position: relative;
	flex-shrink: 1;
	flex-grow: 1;

	textarea {
		padding-inline: 2.5rem;
	}

	.icon {
		color: var(--grey-300);
	}

	.task-icon, 
	:deep(.quick-add-magic-trigger-btn) {
		position: absolute;
		inset-block-start: .75rem;
	}

	:deep(.quick-add-magic-trigger-btn) {
		inset-inline-end: .75rem;
	}

	.task-icon {
		inset-inline-start: 1rem;
	}
}

.add-task-button {
	block-size: 100% !important;

	@media screen and (max-width: $tablet) {
		.button-text {
			display: none;
		}

		:deep(.icon) {
			margin: 0 !important;
		}
	}
}

.add-task-textarea {
	transition: border-color $transition;
	resize: none;
}

// Adding this class when the textarea has no text prevents the textarea from wrapping the placeholder.
.textarea-empty {
	white-space: nowrap;
	text-overflow: ellipsis;
}

.control .icon {
	transition: all $transition;
	z-index: 4;
}
</style>

<style>
button.show-helper-text {
	inset-inline-end: 0;
}
</style>
