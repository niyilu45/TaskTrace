<template>
	<div
		:data-task-id="task.id"
		:data-project-id="task.projectId"
		class="task-tree-item"
	>
		<div
			ref="taskRoot"
			:class="{
				'is-loading': inlineSaving && pendingDone === null,
				'task-drop-before': dropZone === 'before',
				'task-drop-inside': dropZone === 'inside',
				'task-drop-after': dropZone === 'after',
			}"
			class="task loader-container single-task"
			tabindex="-1"
			:data-is-overdue="isOverdue || undefined"
			@dragenter.prevent.stop
			@dragover.prevent.stop="showTaskDropZone"
			@dragleave.stop="clearTaskDropZone"
			@drop.prevent.stop="dropOnTask"
		>
			<span
				v-tooltip="!canMarkAsDone ? $t('task.readOnlyCheckbox') : ''"
				class="is-inline-flex is-align-items-center"
			>
				<FancyCheckbox
					:model-value="pendingDone ?? task.done"
					:disabled="isArchived || disabled || !canMarkAsDone || inlineSaving"
					:aria-label="$t('task.detail.markAsDone', {task: task.title})"
					@update:modelValue="markAsDone"
					@click.stop
				/>
			</span>

			<ColorBubble
				v-if="!showProjectSeparately && projectColor !== '' && currentProject?.id !== task.projectId"
				:color="projectColor"
				class="mie-1"
			/>

			<div
				:class="{ 'done': task.done, 'show-project': showProject && project}"
				class="tasktext"
			>
				<span>
					<RouterLink
						v-if="showProject && typeof project !== 'undefined'"
						v-tooltip="$t('task.detail.belongsToProject', {project: project.title})"
						:to="{ name: 'project.index', params: { projectId: task.projectId } }"
						class="task-project mie-1"
						:class="{'mie-2': task.hexColor !== ''}"
						@click.stop
					>
						{{ project.title }}
					</RouterLink>

					<ColorBubble
						v-if="task.hexColor !== ''"
						:color="getHexColor(task.hexColor)"
						class="mie-1"
					/>
	
					<label
						class="inline-task-control mie-1"
						@click.stop
						@pointerdown.stop
					>
						<span class="is-sr-only">任务优先级</span>
						<select
							:value="tasktracePriorityNumber(task.priority)"
							:disabled="inlineSaving || disabled || isArchived"
							aria-label="任务优先级"
							@change="changePriority"
						>
							<option
								v-for="priority in 10"
								:key="priority - 1"
								:value="priority - 1"
							>P{{ priority - 1 }}</option>
						</select>
					</label>

					<label
						class="inline-task-control mie-1"
						@click.stop
						@pointerdown.stop
					>
						<span class="is-sr-only">任务状态</span>
						<select
							:value="task.status"
							:disabled="inlineSaving || disabled || isArchived || !canMarkAsDone"
							aria-label="任务状态"
							@change="changeStatus"
						>
							<option
								v-for="option in TASK_STATUS_OPTIONS"
								:key="option.value"
								:value="option.value"
							>{{ option.label }}</option>
						</select>
					</label>

					<TaskGlanceTooltip :task="task">
						<RouterLink
							:to="taskDetailRoute"
							:draggable="canDrag && !pointerDrag"
							:class="{'pointer-draggable': canDrag && pointerDrag}"
							class="task-link"
							title="单击编辑；按住并拖动可改变层级"
							@pointerdown="startTaskPointerDrag"
							@dragstart.stop="startTaskDrag"
							@dragend.stop="finishTaskDrag"
						>
							{{ task.title }}
						</RouterLink>
					</TaskGlanceTooltip>
				</span>

				<Labels
					v-if="task.labels.length > 0"
					class="labels mis-2 mie-1"
					:labels="task.labels"
				/>

				<AssigneeList
					v-if="task.assignees.length > 0"
					:assignees="task.assignees"
					:avatar-size="25"
					class="mis-1"
					:inline="true"
				/>

				<Popup
					v-if="+new Date(task.dueDate) > 0"
					placement="bottom-start"
					:anchor="dueDateTriggerEl"
					sheet-on-mobile
					:sheet-title="$t('task.deferDueDate.title')"
				>
					<template #trigger="{toggle, isOpen}">
						<BaseButton
							ref="dueDateTrigger"
							v-tooltip="formatDateLong(task.dueDate)"
							class="dueDate"
							@click.prevent.stop="toggle()"
						>	
							<time
								:datetime="formatISO(task.dueDate)"
								class="is-italic"
								:aria-expanded="isOpen ? 'true' : 'false'"
							>
								– {{ $t('task.detail.due', {at: dueDateFormatted}) }}
							</time>
						</BaseButton>
					</template>
					<template #content="{isOpen}">
						<DeferTask
							v-if="isOpen"
							v-model="task"
						/>
					</template>
				</Popup>

				<span>
					<span
						v-if="task.attachments.length > 0"
						class="project-task-icon"
						role="img"
						:aria-label="$t('task.attributes.attachment', task.attachments.length)"
					>
						<Icon icon="paperclip" />
					</span>
					<span
						v-if="!isEditorContentEmpty(task.description)"
						class="project-task-icon is-mirrored-rtl"
					>
						<Icon icon="align-left" />
					</span>
					<span
						v-if="isRepeating"
						class="project-task-icon"
					>
						<Icon icon="history" />
					</span>
					<CommentCount
						:task="task"
						class="project-task-icon"
					/>
				</span>

				<ChecklistSummary :task="task" />
			</div>

			<ProgressBar
				v-if="task.done || task.percentDone > 0"
				:value="task.done ? 100 : Math.round(task.percentDone * 100)"
				is-small
			/>

			<ColorBubble
				v-if="showProjectSeparately && projectColor !== '' && currentProject?.id !== task.projectId"
				:color="projectColor"
				class="mie-1"
			/>

			<RouterLink
				v-if="showProjectSeparately"
				v-tooltip="$t('task.detail.belongsToProject', {project: project.title})"
				:to="{ name: 'project.index', params: { projectId: task.projectId } }"
				class="task-project"
				@click.stop
			>
				{{ project.title }}
			</RouterLink>

			<BaseButton
				:class="{'is-favorite': task.isFavorite}"
				class="favorite"
				:disabled="favoriteSaving"
				@click.stop="toggleFavorite"
			>
				<span class="is-sr-only">{{ task.isFavorite ? $t('task.detail.actions.unfavorite') : $t('task.detail.actions.favorite') }}</span>
				<Icon
					v-if="task.isFavorite"
					icon="star"
				/>
				<Icon
					v-else
					:icon="['far', 'star']"
				/>
			</BaseButton>
			<slot />
		</div>
		<single-task-in-project
			v-for="subtask in orderedSubtasks"
			:key="subtask.id"
			:the-task="subtask"
			:disabled="disabled"
			:can-mark-as-done="canMarkAsDone"
			:all-tasks="allTasks"
			:can-drag="canDrag"
			:pointer-drag="pointerDrag"
			class="subtask-nested"
			@taskPointerDown="emit('taskPointerDown', $event)"
			@taskUpdated="emit('taskUpdated', $event)"
			@taskDragStart="emit('taskDragStart', $event)"
			@taskDragEnd="emit('taskDragEnd', $event)"
			@taskDrop="emit('taskDrop', $event)"
		/>
	</div>
</template>

<script setup lang="ts">
import {ref, watch, onBeforeUnmount, onMounted, computed} from 'vue'
import {useI18n} from 'vue-i18n'
import {useRouter} from 'vue-router'

import TaskModel, {getHexColor} from '@/models/task'
import type {ITask} from '@/modelTypes/ITask'

import Labels from '@/components/tasks/partials/Labels.vue'
import TaskGlanceTooltip from '@/components/tasks/partials/TaskGlanceTooltip.vue'
import DeferTask from '@/components/tasks/partials/DeferTask.vue'
import ChecklistSummary from '@/components/tasks/partials/ChecklistSummary.vue'
import CommentCount from '@/components/tasks/partials/CommentCount.vue'

import ProgressBar from '@/components/misc/ProgressBar.vue'
import BaseButton from '@/components/base/BaseButton.vue'
import FancyCheckbox from '@/components/input/FancyCheckbox.vue'
import ColorBubble from '@/components/misc/ColorBubble.vue'
import Popup from '@/components/misc/Popup.vue'

import {formatDisplayDate, formatISO, formatDateLong} from '@/helpers/time/formatDate'
import {error, success} from '@/message'
import {tasksPersonalPriorityUpdate, tasksRead} from '@/client/generated'
import {saveTaskFields} from '@/helpers/saveTaskFields'
import {isRepeatingTask, saveTaskStatus} from '@/helpers/saveTaskStatus'
import {publishTasktraceTaskChanges} from '@/helpers/tasktraceTaskEvents'
import {taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from '@/helpers/taskSave'
import {isLocalBuild} from '@/helpers/tasktraceLocal'
import {undoGroupHeaders} from '@/helpers/tasktraceUndo'

import {useProjectStore} from '@/stores/projects'
import {useBaseStore} from '@/stores/base'
import {useTaskStore} from '@/stores/tasks'
import AssigneeList from '@/components/tasks/partials/AssigneeList.vue'
import {useIntervalFn} from '@vueuse/core'
import {playPopSound} from '@/helpers/playPop'
import {isEditorContentEmpty} from '@/helpers/editorContentEmpty'
import {TASK_STATUSES, TASK_STATUS_OPTIONS, isTaskStatus, type TaskStatus} from '@/types/ITaskStatus'
import {useGlobalNow} from '@/composables/useGlobalNow'
import type {TaskDropZone} from '@/helpers/taskTreeDrag'
import {tasktracePriorityNumber, tasktraceStoredPriority} from '@/helpers/tasktracePriority'
import type {Priority} from '@/constants/priorities'

interface TaskDragEvent {
	task: ITask
	event: DragEvent
}

interface TaskDropEvent extends TaskDragEvent {
	zone: TaskDropZone
}

const props = withDefaults(defineProps<{
	theTask: ITask,
	isArchived?: boolean,
	showProject?: boolean,
	disabled?: boolean,
	canMarkAsDone?: boolean,
	allTasks?: ITask[],
	canDrag?: boolean,
	pointerDrag?: boolean,
	taskDropMode?: 'tree' | 'parent',
}>(), {
	isArchived: false,
	showProject: false,
	disabled: false,
	canMarkAsDone: true,
	allTasks: () => [],
	canDrag: false,
	pointerDrag: false,
	taskDropMode: 'tree',
})

const emit = defineEmits<{
	'taskUpdated': [task: ITask],
	'taskDragStart': [payload: TaskDragEvent],
	'taskPointerDown': [payload: {task: ITask, event: PointerEvent}],
	'taskDragEnd': [payload: TaskDragEvent],
	'taskDrop': [payload: TaskDropEvent],
}>()

function getTaskById(taskId: number): ITask | undefined {
	if (typeof props.allTasks === 'undefined' || props.allTasks.length === 0) {
		return undefined
	}

	return props.allTasks.find(t => t.id === taskId)
}

const {t} = useI18n({useScope: 'global'})
const router = useRouter()

const task = ref<ITask>(new TaskModel())

const orderedSubtasks = computed(() => {
	const order = new Map(props.allTasks.map((item, index) => [item.id, index]))
	return (task.value.relatedTasks?.subtask ?? [])
		.map(subtask => getTaskById(subtask.id))
		.filter((subtask): subtask is ITask => typeof subtask !== 'undefined')
		.sort((left, right) => (order.get(left.id) ?? Number.MAX_SAFE_INTEGER) - (order.get(right.id) ?? Number.MAX_SAFE_INTEGER))
})

const isRepeating = computed(() => isRepeatingTask(task.value))

watch(
	() => props.theTask,
	newVal => {
		task.value = newVal
	},
	{
		immediate: true,
		deep: true,
	},
)

const baseStore = useBaseStore()
const projectStore = useProjectStore()
const taskStore = useTaskStore()

const project = computed(() => projectStore.projects[task.value.projectId])
const projectColor = computed(() => project.value ? project.value?.hexColor : '')

const showProjectSeparately = computed(() => !props.showProject && currentProject.value?.id !== task.value.projectId && project.value)

const currentProject = computed(() => {
	return typeof baseStore.currentProject === 'undefined' ? {
		id: 0,
		title: '',
	} : baseStore.currentProject
})

const taskDetailRoute = computed(() => ({
	name: 'task.detail',
	params: {id: task.value.id},
	// TODO: re-enable opening task detail in modal
	// state: { backdropView: router.currentRoute.value.fullPath },
}))

function updateDueDate() {
	if (!task.value.dueDate) {
		return
	}

	dueDateFormatted.value = formatDisplayDate(task.value.dueDate)
}

const dueDateFormatted = ref('')
useIntervalFn(updateDueDate, 60_000, {
	immediateCallback: true,
})
onMounted(updateDueDate)

watch(() => task.value.dueDate, updateDueDate)

const {now} = useGlobalNow()
const isOverdue = computed(() => (
	!task.value.done &&
	task.value.dueDate !== null &&
	task.value.dueDate.getTime() > 0 &&
	task.value.dueDate.getTime() <= now.value.getTime()
))

const taskRoot = ref<HTMLElement | null>(null)
const dueDateTrigger = ref<InstanceType<typeof BaseButton> | null>(null)
const dueDateTriggerEl = computed<HTMLElement | null>(() => dueDateTrigger.value?.$el ?? null)
const inlineSaving = ref(false)
const favoriteSaving = ref(false)
const pendingDone = ref<boolean | null>(null)
let revision = 0
watch(() => props.theTask.id, () => {
	revision++
	inlineSaving.value = favoriteSaving.value = false
	pendingDone.value = null
})
onBeforeUnmount(() => { revision++ })

function applyFields(fields: Partial<ITask>) {
	Object.assign(task.value, fields)
	taskStore.lastUpdatedTask = task.value
	emit('taskUpdated', task.value)
}

async function markAsDone(checked: boolean) {
	if (checked !== task.value.done) await changeTaskStatus(checked ? TASK_STATUSES.DONE : TASK_STATUSES.TODO, true)
}

async function changeTaskStatus(status: TaskStatus, checkbox = false) {
	if (inlineSaving.value || props.disabled || props.isArchived || !props.canMarkAsDone || task.value.status === status) return
	const request = revision
	const {id, projectId, status: previous, repeatAfter, repeatMode} = task.value
	const checked = status === TASK_STATUSES.DONE
	inlineSaving.value = true
	if (checkbox) pendingDone.value = checked
	try {
		// Start the request before the animation. Attach the rejection handler
		// immediately, including when the row is filtered out during the delay.
		const [result] = await Promise.all([
			saveTaskStatus(task.value, status),
			checkbox && checked ? new Promise(resolve => setTimeout(resolve, 300)) : undefined,
		])
		if (request === revision) applyFields(result.fields)
		if (result.conflict) {
			error({message: '任务状态已在其他地方修改，已加载最新状态，请核对后重试。'})
			return
		}
		if (!result.committed) return
		if (checked) playPopSound()
		if (result.rescheduled) {
			success({message: isLocalBuild ? '本次任务已完成，已排定下次时间。如需恢复本次任务，请使用全局撤销。' : t('task.doneSuccess')})
			return
		}
		if (!checkbox) return
		// The row can disappear on completion. Bind the undo to the committed
		// occurrence, never to whichever task this component shows later.
		const confirmed = {id, projectId, repeatAfter, repeatMode, ...result.fields}
		let undoing = false
		success({message: t(checked ? 'task.doneSuccess' : 'task.undoneSuccess')}, [{
			title: t('task.undo'),
			callback: async () => {
				if (undoing) return
				undoing = true
				try {
					const restored = await saveTaskStatus(confirmed, previous, {undo: true})
					if (request === revision) applyFields(restored.fields)
					if (restored.conflict) error({message: '该任务状态或周期已改变，无法撤销，请核对最新状态。'})
				} catch (cause) {
					error(cause)
				} finally { undoing = false }
			},
		}])
	} catch (cause) {
		error(cause)
	} finally {
		if (request === revision) {
			inlineSaving.value = false
			pendingDone.value = null
		}
	}
}

async function toggleFavorite() {
	if (favoriteSaving.value) return
	const request = revision
	favoriteSaving.value = true
	try {
		const result = await taskStore.toggleFavorite({...task.value})
		if (request === revision) applyFields({isFavorite: result.isFavorite})
	} catch (cause) {
		error(cause)
	} finally {
		if (request === revision) favoriteSaving.value = false
	}
}

async function changePriority(event: Event) {
	const selection = event.target as HTMLSelectElement
	const displayed = Number(selection.value)
	selection.value = String(tasktracePriorityNumber(task.value.priority))
	if (inlineSaving.value || props.disabled || props.isArchived) return
	const priority = tasktraceStoredPriority(displayed) as Priority
	const {id, projectId, priority: original} = task.value
	if (original === priority) return
	const request = revision
	inlineSaving.value = true
	try {
		let stored: number, conflict = false
		if (isLocalBuild) {
			// Personal priority is editable even on read-only shared tasks.
			try {
				const {data} = await withTaskSaveDeadline(signal => tasksPersonalPriorityUpdate({path: {task: id}, body: {priority: displayed}, headers: undoGroupHeaders(), signal}))
				stored = data.stored_priority ?? priority
			} catch (cause) {
				const http = taskSaveStatus(cause)
				if (http !== 409 && http !== 412 && http !== 422 && !transientTaskSaveFailure(cause)) throw cause
				const {data} = await withTaskSaveDeadline(signal => tasksRead({path: {task: id}, signal}))
				if (data.priority === undefined) throw cause
				stored = data.priority
				conflict = stored !== priority
			}
		} else {
			const result = await saveTaskFields(id, {priority: original}, {priority})
			stored = result.data.priority ?? original
			conflict = result.conflict
		}
		publishTasktraceTaskChanges([{task_id: id, project_id: projectId}])
		if (request === revision) applyFields({priority: stored as Priority})
		if (conflict) error({message: '优先级未保存，已加载最新值，请核对后重试。'})
	} catch (cause) {
		error(cause)
	} finally {
		if (request === revision) inlineSaving.value = false
	}
}

function changeStatus(event: Event) {
	const selection = event.target as HTMLSelectElement
	const status = selection.value
	selection.value = task.value.status
	if (isTaskStatus(status)) void changeTaskStatus(status)
}

const dropZone = ref<TaskDropZone | null>(null)

function startTaskPointerDrag(event: PointerEvent) {
	if (props.canDrag && props.pointerDrag) emit('taskPointerDown', {task: task.value, event})
}

function startTaskDrag(event: DragEvent) {
	if (!props.canDrag || props.pointerDrag) {
		event.preventDefault()
		return
	}
	if (event.dataTransfer) {
		event.dataTransfer.effectAllowed = 'move'
		event.dataTransfer.setData('text/plain', String(task.value.id))
	}
	emit('taskDragStart', {task: task.value, event})
}

function finishTaskDrag(event: DragEvent) {
	dropZone.value = null
	emit('taskDragEnd', {task: task.value, event})
}

function zoneForEvent(event: DragEvent): TaskDropZone {
	if (props.taskDropMode === 'parent') return 'inside'
	const bounds = taskRoot.value?.getBoundingClientRect()
	if (!bounds) return 'inside'
	const offset = event.clientY - bounds.top
	if (offset < bounds.height * .25) return 'before'
	if (offset > bounds.height * .75) return 'after'
	return 'inside'
}

function showTaskDropZone(event: DragEvent) {
	if (!props.canDrag) return
	dropZone.value = zoneForEvent(event)
	if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
}

function clearTaskDropZone(event: DragEvent) {
	if (event.relatedTarget instanceof Node && taskRoot.value?.contains(event.relatedTarget)) return
	dropZone.value = null
}

function dropOnTask(event: DragEvent) {
	if (!props.canDrag) return
	const zone = zoneForEvent(event)
	dropZone.value = null
	emit('taskDrop', {task: task.value, event, zone})
}

defineExpose({
	focus: () => taskRoot.value?.focus(),
	click: () => router.push(taskDetailRoute.value),
})
</script>

<style lang="scss" scoped>
.task {
	display: flex;
	flex-wrap: wrap;
	padding: .4rem;
	transition: background-color $transition;
	align-items: center;
	cursor: default;
	border-radius: $radius;
	border: 2px solid transparent;

	&:hover {
		background-color: var(--grey-100);
	}

	&:has(*:focus-visible), &:focus {
		box-shadow: 0 0 0 2px hsla(var(--primary-hsl), 0.5);

		a.task-link {
			box-shadow: none;
		}
	}

	@supports not selector(:focus-within) {
		:focus {
			box-shadow: 0 0 0 2px hsla(var(--primary-hsl), 0.5);

			a.task-link {
				box-shadow: none;
			}
		}
	}

	.tasktext,
	&.tasktext {
		text-overflow: ellipsis;
		word-wrap: break-word;
		word-break: break-word;
		display: -webkit-box;
		hyphens: auto;
		-webkit-line-clamp: 4;
		-webkit-box-orient: vertical;
		overflow: hidden;

		flex: 1 0 50%;

	}

	.dueDate {
		display: inline-block;
		margin-inline-start: 5px;

		&:focus-visible {
			box-shadow: none;

			time {
				box-shadow: 0 0 0 1px hsla(var(--primary-hsl), 0.5);
				border-radius: 3px;
			}
		}
	}

	&[data-is-overdue] .dueDate {
		color: var(--danger-text);
	}

	.task-project {
		inline-size: auto;
		color: var(--grey-400);
		font-size: .9rem;
		white-space: nowrap;
	}

	.tasktext :deep(.color-bubble),
	.tasktext :deep(.avatar-wrapper),
	.tasktext :deep(.labels .tag) {
		vertical-align: middle;
		transform: translateY(-2px);
	}

	.avatar {
		border-radius: 50%;
		vertical-align: bottom;
		margin-inline-start: 5px;
		block-size: 27px;
		inline-size: 27px;
	}

	.project-task-icon {
		margin-inline-start: 6px;

		&:not(:first-of-type) {
			margin-inline-start: 8px;
		}

	}

	a {
		color: var(--text);
		transition: color ease $transition-duration;

		&:hover {
			color: var(--grey-900);
		}
	}

	.favorite {
		opacity: 1;
		text-align: center;
		inline-size: 27px;
		transition: opacity $transition, color $transition;
		border-radius: $radius;

		&:hover {
			color: var(--warning);
		}

		&.is-favorite {
			opacity: 1;
			color: var(--warning);
		}
	}

	@media(hover: hover) and (pointer: fine) {
		& .favorite {
			opacity: 0;
		}

		&:hover .favorite {
			opacity: 1;
		}
	}

	.favorite:focus {
		opacity: 1;
	}

	:deep(.fancy-checkbox) {
		block-size: 18px;
		padding-block-start: 0;
		padding-inline-end: .5rem;

		span {
			display: none;
		}

		// Extend the hit target to >=44x44 without affecting layout (WCAG 2.5.5).
		.base-checkbox__label {
			position: relative;

			&::before {
				content: '';
				position: absolute;
				inset-block-start: 50%;
				inset-inline-start: 50%;
				min-block-size: 44px;
				min-inline-size: 44px;
				block-size: 100%;
				inline-size: 100%;
				transform: translate(-50%, -50%);
			}
		}
	}

	.tasktext.done {
		text-decoration: line-through;
		color: var(--grey-500);
	}

	span.parent-tasks {
		color: var(--grey-500);
		inline-size: auto;
	}

	.show-project .parent-tasks {
		padding-inline-start: .25rem;
	}

	.remove {
		color: var(--danger);
	}

	input[type='checkbox'] {
		vertical-align: middle;
	}

	.settings {
		float: inline-end;
		inline-size: 24px;
		cursor: pointer;
	}

	&.loader-container.is-loading:after {
		inset-block-start: calc(50% - 1rem);
		inset-inline-start: calc(50% - 1rem);
		inline-size: 2rem;
		block-size: 2rem;
		border-inline-start-color: var(--grey-300);
		border-block-end-color: var(--grey-300);
	}
}

.inline-task-control select {
	min-block-size: 1.75rem;
	border: 1px solid var(--grey-300);
	border-radius: .25rem;
	background: var(--white);
	color: var(--text);
	font: inherit;
	cursor: pointer;
	padding: .1rem 1.45rem .1rem .35rem;
}

.task-link[draggable='true'], .task-link.pointer-draggable {
	cursor: grab;
	user-select: none;

	&:active {
		cursor: grabbing;
	}
}

.task-drop-before {
	box-shadow: inset 0 3px 0 var(--primary);
}

.task-drop-inside {
	border-color: var(--primary);
	background: hsla(var(--primary-hsl), .08);
}

.task-drop-after {
	box-shadow: inset 0 -3px 0 var(--primary);
}

.subtask-nested {
	margin-inline-start: 1.75rem;
}

:deep(.popup) {
	border-radius: $radius;
	background-color: var(--white);
	box-shadow: var(--shadow-lg);
	color: var(--text);

	&.is-open {
		padding: 1rem;
		border: 1px solid var(--grey-200);
	}
}
</style>

<style scoped lang="scss">
.task-status-badge {
	display: inline-flex;
	align-items: center;
	padding: .1rem .45rem;
	border-radius: 999px;
	background: var(--grey-200);
	color: var(--grey-700);
	font-size: .75rem;
	font-weight: 600;
	white-space: nowrap;
	&[data-status="doing"] {
		background: hsl(210deg 85% 93%);
		color: hsl(214deg 75% 35%);
	}

	&[data-status="hold"] {
		background: hsl(42deg 90% 90%);
		color: hsl(34deg 75% 30%);
	}

	&[data-status="done"] {
		background: hsl(145deg 55% 90%);
		color: hsl(145deg 55% 28%);
	}
}
</style>
