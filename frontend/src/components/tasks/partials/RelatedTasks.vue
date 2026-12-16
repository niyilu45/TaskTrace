<template>
	<div class="task-relations">
		<p
			v-if="editEnabled"
			role="status"
		>
			{{ depthLoading ? '正在读取任务层级…' : taskDepth === null ? '任务最多支持 5 级' : `当前第 ${taskDepth} 级 · 最多 5 级` }}
		</p>
		<form
			v-if="editEnabled"
			class="subtask-quick-add field"
			@submit.prevent="addSubtask"
		>
			<label
				class="label"
				:for="`subtask-title-${taskId}`"
			>新子任务名称</label>
			<div class="field has-addons">
				<div class="control is-expanded">
					<input
						:id="`subtask-title-${taskId}`"
						v-model="subtaskTitle"
						class="input"
						placeholder="例如：整理本周验收结果"
						:disabled="subtaskSaving"
					>
				</div>
				<div class="control">
					<button
						class="button is-primary"
						type="submit"
						:disabled="subtaskSaving || !subtaskTitle.trim()"
					>
						添加子任务
					</button>
				</div>
			</div>
		</form>
		<p
			v-if="subtaskMessage"
			role="status"
		>
			{{ subtaskMessage }}
		</p>
		<XButton
			v-if="editEnabled"
			id="showRelatedTasksFormButton"
			v-tooltip="$t('task.relation.add')"
			:aria-label="$t('task.relation.add')"
			class="is-pulled-end add-task-relation-button d-print-none"
			:class="{'is-active': showNewRelationForm}"
			variant="secondary"
			icon="plus"
			:shadow="false"
			@click="showNewRelationForm = !showNewRelationForm"
		/>
		<transition-group name="fade">
			<template v-if="editEnabled && showCreate">
				<label
					key="label"
					class="label"
				>
					{{ $t('task.relation.new') }}
					<CustomTransition name="fade">
						<span
							v-if="taskRelationService.loading"
							class="is-inline-flex"
						>
							<span class="loader is-inline-block mie-2" />
							{{ $t('misc.saving') }}
						</span>
						<span
							v-else-if="!taskRelationService.loading && saved"
							class="has-text-success"
						>
							{{ $t('misc.saved') }}
						</span>
					</CustomTransition>
				</label>
				<div
					key="field-search"
					class="field task-relation-search-field"
				>
					<!-- @vue-generic {RelationOption} -->
					<Multiselect
						v-focus
						:model-value="newTaskRelation.task"
						:placeholder="$t('task.relation.searchPlaceholder')"
						:loading="taskService.loading || subtaskSaving"
						:disabled="subtaskSaving"
						:search-results="mappedFoundTasks"
						label="title"
						:creatable="true"
						:create-placeholder="$t('task.relation.createPlaceholder')"
						@update:modelValue="task => newTaskRelation.task = Array.isArray(task) ? null : task"
						@search="findTasks"
						@create="createAndRelateTask"
					>
						<template #searchResult="{option: task}">
							<span 
								v-if="typeof task !== 'string'"
								class="search-result"
								:class="{'is-strikethrough': task.done}"
							>
								<span
									v-if="task.projectId !== projectId"
									class="different-project"
								>
									<span
										v-if="task.differentProject !== null"
										v-tooltip="$t('task.relation.differentProject')"
									>
										{{ task.differentProject }} >
									</span>
								</span>
								<span class="task-identifier">{{ getTaskIdentifier(task) }}</span>
								{{ task.title }}
							</span>
							<span
								v-else
								class="search-result"
							>
								{{ task }}
							</span>
						</template>
					</Multiselect>
					<QuickAddMagic />
				</div>
				<div
					key="field-kind"
					class="field has-addons mbe-4"
				>
					<div class="control is-expanded">
						<div class="select is-fullwidth has-defaults">
							<select
								v-model="newTaskRelation.kind"
								:disabled="subtaskSaving"
								:aria-label="$t('task.relation.select')"
							>
								<option value="unset">
									{{ $t('task.relation.select') }}
								</option>
								<option
									v-for="rk in RELATION_KINDS"
									:key="`option_${rk}`"
									:value="rk"
								>
									{{ $t(`task.relation.kinds.${rk}`, 1) }}
								</option>
							</select>
						</div>
					</div>
					<div class="control">
						<XButton
							:disabled="subtaskSaving"
							@click="addTaskRelation()"
						>
							{{ $t('task.relation.add') }}
						</XButton>
					</div>
				</div>
			</template>
		</transition-group>

		<div
			v-for="rts in mappedRelatedTasks"
			:key="rts.kind"
			class="related-tasks"
		>
			<span class="title">{{ rts.title }}</span>
			<div class="tasks">
				<div
					v-for="task in rts.tasks"
					:key="task.id"
					class="task"
				>
					<div class="is-flex is-align-items-center">
						<FancyCheckbox
							class="task-done-checkbox"
							:model-value="pendingDone.get(task.id) ?? task.done"
							:disabled="!editEnabled || pendingDone.has(task.id)"
							@update:modelValue="toggleTaskDone(task, $event)"
						/>
						<RouterLink
							v-if="renamingId !== task.id"
							:to="{ name: route.name as string, params: { id: task.id }, state: { backdropView: route.fullPath } }"
							:class="{ 'is-strikethrough': task.done}"
						>
							<span
								v-if="task.projectId !== projectId"
								class="different-project"
							>
								<span
									v-if="task.differentProject !== null"
									v-tooltip="$t('task.relation.differentProject')"
								>
									{{ task.differentProject }} >
								</span>
							</span>
							<span class="task-identifier">{{ getTaskIdentifier(task) }}</span>
							{{ task.title }}
						</RouterLink>
						<form
							v-if="renamingId === task.id"
							class="subtask-rename field"
							@submit.prevent="saveSubtaskName"
						>
							<label
								class="label"
								:for="`subtask-rename-${task.id}`"
							>修改子任务名称</label>
							<p
								v-if="renameConflict !== null"
								role="alert"
							>
								子任务名称已在其他地方修改。最新名称为「{{ renameConflict }}」。
							</p>
							<div class="field has-addons">
								<div class="control is-expanded">
									<input
										:id="`subtask-rename-${task.id}`"
										v-model="renameTitle"
										v-focus
										class="input"
										:disabled="renameSaving"
										maxlength="250"
										@keydown.esc.prevent="cancelRename"
									>
								</div>
								<div class="control">
									<button
										type="submit"
										class="button is-primary"
										:disabled="renameSaving || !renameTitle.trim()"
									>
										{{ renameConflict !== null ? '保存我的名称' : '保存名称' }}
									</button>
								</div>
								<div class="control">
									<button
										type="button"
										class="button"
										:disabled="renameSaving"
										@click="cancelRename"
									>
										{{ renameConflict !== null ? '使用最新名称' : '取消' }}
									</button>
								</div>
							</div>
						</form>
						<button
							v-else-if="editEnabled && rts.kind === 'subtask'"
							type="button"
							class="button is-small"
							:disabled="renamingId !== null"
							:aria-label="`修改子任务名称：${task.title}`"
							@click="startRename(task)"
						>
							改名
						</button>
					</div>
					<BaseButton
						v-if="editEnabled"
						class="remove"
						:aria-label="isLocalBuild && rts.kind === 'subtask' ? `删除子任务：${task.title}` : `移除关联：${task.title}`"
						:title="isLocalBuild && rts.kind === 'subtask' ? '删除子任务及其下级事项' : '仅移除关联，保留事项'"
						@click="setRelationToDelete({
							relationKind: rts.kind,
							otherTaskId: task.id
						})"
					>
						<Icon :icon="isLocalBuild && rts.kind === 'subtask' ? 'trash-alt' : 'unlink'" />
					</BaseButton>
				</div>
			</div>
		</div>
		<p
			v-if="showNoRelationsNotice && Object.keys(relatedTasks).length === 0"
			class="none"
		>
			{{ $t('task.relation.noneYet') }}
		</p>

		<Modal
			:enabled="relationToDelete !== undefined"
			:submit-label="isLocalBuild && relationToDelete?.relationKind === 'subtask' ? '删除子任务' : '移除关联'"
			@close="cancelRelationDelete"
			@submit="removeTaskRelation()"
		>
			<template #header>
				<span>{{ isLocalBuild && relationToDelete?.relationKind === 'subtask' ? '删除子任务' : '移除事项关联' }}</span>
			</template>

			<template #text>
				<p>
					{{ isLocalBuild && relationToDelete?.relationKind === 'subtask' ? '确定删除此子任务及其下级事项吗？子任务会被删除，不会变成独立事项。' : '只移除所选关联，事项内容仍会保留。移除父子关联后，子任务会成为独立事项。' }}<br>
					<strong>{{ isLocalBuild ? relationToDelete?.relationKind === 'subtask' ? '删除后可使用“撤销”恢复子任务。' : '移除后可使用“撤销”恢复关系。' : $t('misc.cannotBeUndone') }}</strong>
				</p>
			</template>
		</Modal>
	</div>
</template>

<script setup lang="ts">
import {ref, reactive, shallowReactive, watch, computed} from 'vue'
import {useI18n} from 'vue-i18n'
import {useRoute} from 'vue-router'

import {isLocalBuild} from '@/helpers/tasktraceLocal'
import {TASKTRACE_DEFAULT_STORED_PRIORITY} from '@/helpers/tasktracePriority'
import {useTasktraceUndoGuard, undoGroupHeaders} from '@/helpers/tasktraceUndo'
import {tasksCreate} from '@/client/generated'
import {saveTaskText} from '@/helpers/saveTaskText'
import {TASK_STATUSES} from '@/types/ITaskStatus'
import {saveTaskStatus} from '@/helpers/saveTaskStatus'
import TaskService from '@/services/task'
import {createSubtaskRequestKey, taskHierarchySpan, MAX_TASK_DEPTH, TASK_DEPTH_MESSAGE} from '@/helpers/taskHierarchyDepth'
import TaskModel, {getTaskIdentifier} from '@/models/task'
import type {ITask} from '@/modelTypes/ITask'
import type {ITaskRelation} from '@/modelTypes/ITaskRelation'
import {RELATION_KINDS, type IRelationKind} from '@/types/IRelationKind'

import TaskRelationService from '@/services/taskRelation'
import TaskRelationModel from '@/models/taskRelation'

import CustomTransition from '@/components/misc/CustomTransition.vue'
import BaseButton from '@/components/base/BaseButton.vue'
import Multiselect from '@/components/input/Multiselect.vue'
import FancyCheckbox from '@/components/input/FancyCheckbox.vue'
import QuickAddMagic from '@/components/tasks/partials/QuickAddMagic.vue'

import {error, getErrorText, success} from '@/message'
import {useTaskStore, type QuickAddTaskPreparation} from '@/stores/tasks'
import {useProjectStore} from '@/stores/projects'
import {useAuthStore} from '@/stores/auth'
import {playPopSound} from '@/helpers/playPop'
import {publishTasktraceTaskChanges} from '@/helpers/tasktraceTaskEvents'
import {TaskSaveTimeoutError, taskSaveFailureMessage, taskSaveProblem, taskSaveStatus, transientTaskSaveFailure, withTaskSaveDeadline} from '@/helpers/taskSave'

const props = withDefaults(defineProps<{
	taskId: number,
	initialRelatedTasks?: ITask['relatedTasks'],
	showNoRelationsNotice?: boolean,
	projectId: number,
	editEnabled: boolean,
}>(), {
	initialRelatedTasks: () => ({}),
	showNoRelationsNotice: false,
})

const emit = defineEmits<{subtaskCreated: [parentId: number]}>()

const taskStore = useTaskStore()
const projectStore = useProjectStore()
const authStore = useAuthStore()
const route = useRoute()
const {t} = useI18n({useScope: 'global'})

type RelationOption = ITask & {differentProject?: string | null} & Record<string, unknown>
type TaskRelation = {kind: IRelationKind, task: RelationOption | null}

const taskService = shallowReactive(new TaskService())

const relatedTasks = ref<ITask['relatedTasks']>({})

const newTaskRelation: TaskRelation = reactive({
	kind: authStore.settings.frontendSettings.defaultTaskRelationType as IRelationKind,
	task: null,
})

watch(
	() => props.initialRelatedTasks,
	(value) => {
		relatedTasks.value = {...value}
	},
	{immediate: true},
)

const showNewRelationForm = ref(false)
const showCreate = computed(() => showNewRelationForm.value)

const taskDepth = ref<number | null>(null)
const depthLoading = ref(false)
let depthRequest = 0
watch([
	() => props.taskId,
	() => props.projectId,
	() => props.editEnabled,
	() => props.initialRelatedTasks.parenttask?.map(task => task.id).join(','),
], async ([taskId, , editEnabled]) => {
	const request = ++depthRequest
	taskDepth.value = null
	depthLoading.value = editEnabled
	if (!editEnabled) return
	try {
		const depth = await taskHierarchySpan(taskId)
		if (request === depthRequest) taskDepth.value = depth
	} catch {
		// Advisory only. The create request checks the current depth in its transaction.
	} finally {
		if (request === depthRequest) depthLoading.value = false
	}
}, {immediate: true})

const subtaskTitle = ref('')
const subtaskSaving = ref(false)
const subtaskMessage = ref('')
const query = ref('')
const foundTasks = ref<ITask[]>([])
let subtaskEditor = 0
let lastSubtaskAttempt: {input: string, key: string, preparation: QuickAddTaskPreparation} | undefined

watch([() => props.taskId, () => props.projectId], () => {
	subtaskEditor++
	subtaskTitle.value = ''
	subtaskMessage.value = ''
	query.value = ''
	foundTasks.value = []
	newTaskRelation.task = null
	showNewRelationForm.value = false
}, {flush: 'sync'})

function addSubtask() {
	return submitSubtask(subtaskTitle.value, false)
}

async function submitSubtask(title: string, quickAdd: boolean) {
	title = title.trim()
	if (!props.editEnabled || subtaskSaving.value || !title) return

	const parentId = props.taskId
	const projectId = props.projectId
	const editor = subtaskEditor
	const input = JSON.stringify([parentId, projectId, title, quickAdd])
	if (lastSubtaskAttempt?.input !== input) lastSubtaskAttempt = {input, key: createSubtaskRequestKey(), preparation: {}}
	const {key, preparation} = lastSubtaskAttempt
	const headers = {...undoGroupHeaders(key), 'Idempotency-Key': key}
	const create = async () => {
		if (quickAdd) return taskStore.createNewTask({title, projectId, parentTaskId: parentId}, headers, preparation)
		const {data} = await withTaskSaveDeadline(signal => tasksCreate({path: {project: projectId}, body: {
			title,
			parent_task_id: parentId,
			priority: isLocalBuild ? TASKTRACE_DEFAULT_STORED_PRIORITY : undefined,
		}, headers, signal}))
		if (!data.id) throw new Error('创建子任务返回了无效结果，请刷新后检查。')
		return new TaskModel({id: data.id, title: data.title, projectId, parentTaskId: parentId})
	}

	subtaskSaving.value = true
	subtaskMessage.value = ''
	let child: ITask
	try {
		try {
			child = await create()
		} catch (cause) {
			if (!isLocalBuild || !transientTaskSaveFailure(cause) || cause instanceof TaskSaveTimeoutError) throw cause
			await new Promise(resolve => setTimeout(resolve, 150))
			child = await create()
		}
	} catch (cause) {
		if (editor === subtaskEditor) {
			if ((cause as {code?: number} | null)?.code === 4090) {
				subtaskMessage.value = TASK_DEPTH_MESSAGE
			} else {
				const detail = getErrorText(cause)
				subtaskMessage.value = taskSaveStatus(cause) === 403 || transientTaskSaveFailure(cause)
					? `子任务添加未完成。${taskSaveFailureMessage(cause)}`
					: `子任务添加未完成，名称已保留。${detail ? ` ${detail}` : ' 请稍后重试。'}`
			}
		}
		return
	} finally {
		subtaskSaving.value = false
	}

	lastSubtaskAttempt = undefined
	emit('subtaskCreated', parentId)
	if (editor === subtaskEditor) {
		if (!relatedTasks.value.subtask?.some(task => task.id === child.id)) {
			relatedTasks.value.subtask = [...(relatedTasks.value.subtask || []), child]
		}
		if (quickAdd) {
			newTaskRelation.task = null
			query.value = ''
			showNewRelationForm.value = false
		} else {
			subtaskTitle.value = ''
		}
		subtaskMessage.value = '子任务已添加，可点击名称查看和记录进展。'
	}
	publishTasktraceTaskChanges([{task_id: parentId, project_id: projectId, related_task_id: child.id}])
}
const renamingId = ref<number | null>(null)
const renameTitle = ref('')
const renameSaving = ref(false)
const renameConflict = ref<string | null>(null)
let renameBase = ''
function startRename(task: ITask) {
	renamingId.value = task.id
	renameTitle.value = renameBase = task.title
	renameConflict.value = null
	subtaskMessage.value = ''
}
function cancelRename() {
	if (renameSaving.value) return
	renamingId.value = null
	renameConflict.value = null
	subtaskMessage.value = ''
}
watch([() => props.taskId, () => props.projectId], () => {
	renameSaving.value = false
	cancelRename()
})
async function saveSubtaskName() {
	if (!props.editEnabled || renameSaving.value || renamingId.value === null || !renameTitle.value.trim()) return
	const id = renamingId.value
	const editor = subtaskEditor
	const title = renameTitle.value.trim()
	const original = renameConflict.value ?? renameBase
	if (title === original) return cancelRename()
	renameSaving.value = true
	try {
		const result = await saveTaskText({id, projectId: props.projectId}, 'title', original, title, props.taskId)
		if (editor !== subtaskEditor) return
		const child = relatedTasks.value.subtask?.find(task => task.id === id)
		if (child) child.title = result.value
		if (result.conflict) {
			renameConflict.value = result.value
			subtaskMessage.value = ''
			return
		}
		renamingId.value = null
		subtaskMessage.value = '子任务名称已保存。'
	} catch (cause) {
		if (editor === subtaskEditor) subtaskMessage.value = taskSaveFailureMessage(cause)
	} finally {
		if (editor === subtaskEditor) renameSaving.value = false
	}
}

async function findTasks(newQuery: string) {
	query.value = newQuery
	const editor = subtaskEditor
	try {
		const result = await taskService.getAll(new TaskModel(), {s: newQuery, sort_by: 'done'})
		if (editor === subtaskEditor && query.value === newQuery) foundTasks.value = mapRelatedTasks(result)
	} catch {
		if (editor === subtaskEditor && query.value === newQuery) foundTasks.value = []
	}
}

function mapRelatedTasks(tasks: ITask[]) {
	return tasks.map(task => {
		// by doing this here once we can save a lot of duplicate calls in the template
		const project = projectStore.projects[task.projectId]

		return {
			...task,
			differentProject:
				(project &&
					task.projectId !== props.projectId &&
					project?.title) || null,
		}
	})
}

function sortTasksForRelationSearch(tasks: ITask[]) {
	return [...tasks].sort((a, b) => {
		if (a.done !== b.done) {
			return a.done ? 1 : -1
		}

		const aIsCurrentProject = a.projectId === props.projectId
		const bIsCurrentProject = b.projectId === props.projectId

		if (aIsCurrentProject === bIsCurrentProject) {
			return 0
		}

		return aIsCurrentProject ? -1 : 1
	})
}

const mapRelationKindsTitleGetter = computed(() => ({
	'subtask': (count: number) => t('task.relation.kinds.subtask', count),
	'parenttask': (count: number) => t('task.relation.kinds.parenttask', count),
	'related': (count: number) => t('task.relation.kinds.related', count),
	'duplicateof': (count: number) => t('task.relation.kinds.duplicateof', count),
	'duplicates': (count: number) => t('task.relation.kinds.duplicates', count),
	'blocking': (count: number) => t('task.relation.kinds.blocking', count),
	'blocked': (count: number) => t('task.relation.kinds.blocked', count),
	'precedes': (count: number) => t('task.relation.kinds.precedes', count),
	'follows': (count: number) => t('task.relation.kinds.follows', count),
	'copiedfrom': (count: number) => t('task.relation.kinds.copiedfrom', count),
	'copiedto': (count: number) => t('task.relation.kinds.copiedto', count),
}))

const mappedRelatedTasks = computed(() => Object.entries(relatedTasks.value).map(
	([kind, tasks]) => ({
		title: mapRelationKindsTitleGetter.value[kind as IRelationKind](tasks.length),
		tasks: mapRelatedTasks(tasks),
		kind: kind as IRelationKind,
	}),
))
const mappedFoundTasks = computed(() => mapRelatedTasks(sortTasksForRelationSearch(foundTasks.value.filter(t => t.id !== props.taskId))))

const taskRelationService = shallowReactive(new TaskRelationService())
const saved = ref(false)

async function addTaskRelation() {
	if (!props.editEnabled || subtaskSaving.value) return
	const task = newTaskRelation.task
	if (!task?.id && query.value !== '') {
		return createAndRelateTask(query.value)
	}

	if (!task?.id) {
		error({message: t('task.relation.taskRequired')})
		return
	}

	const editor = subtaskEditor
	try {
		await taskRelationService.create(new TaskRelationModel({
			taskId: props.taskId,
			otherTaskId: task.id,
			relationKind: newTaskRelation.kind,
		}))
	} catch (cause) {
		if (editor !== subtaskEditor) return
		const {code, detail} = taskSaveProblem(cause)
		subtaskMessage.value = (code === 4100 || code === 4091) && detail
			? detail
			: `关联失败：${getErrorText(cause)}。所选事项已保留，请检查权限后重试。`
		return
	}
	if (editor !== subtaskEditor) return
	relatedTasks.value[newTaskRelation.kind] = [
		...(relatedTasks.value[newTaskRelation.kind] || []),
		task,
	]
	newTaskRelation.task = null
	query.value = ''
	newTaskRelation.kind = authStore.settings.frontendSettings.defaultTaskRelationType as IRelationKind
	saved.value = true
	showNewRelationForm.value = false
	setTimeout(() => {
		saved.value = false
	}, 2000)
}

const relationToDelete = ref<Partial<ITaskRelation>>()
const relationDeleting = ref(false)
function cancelRelationDelete() {
	if (!relationDeleting.value) relationToDelete.value = undefined
}

function setRelationToDelete(relation: Partial<ITaskRelation>) {
	relationToDelete.value = relation
}

async function removeTaskRelation() {
	if (relationDeleting.value) return
	const parentId = props.taskId
	const projectId = props.projectId
	const relation = relationToDelete.value
	if (!relation || !relation.relationKind || !relation.otherTaskId) {
		relationToDelete.value = undefined
		return
	}
	relationDeleting.value = true
	try {
		const relationKind = relation.relationKind
		if (isLocalBuild && relationKind === 'subtask') {
			const child = relatedTasks.value.subtask?.find(task => task.id === relation.otherTaskId)
			if (!child) throw new Error('子任务已删除或移出，请重新读取。')
			await taskStore.delete(child)
		} else {
			await taskRelationService.delete(new TaskRelationModel({
				relationKind,
				taskId: props.taskId,
				otherTaskId: relation.otherTaskId,
			}))
		}
		publishTasktraceTaskChanges([{task_id: parentId, project_id: projectId, related_task_id: relation.otherTaskId}])
		if (props.taskId !== parentId) return
		relatedTasks.value[relationKind] = relatedTasks.value[relationKind]?.filter(
			({id}) => id !== relation.otherTaskId,
		)

		saved.value = true
		setTimeout(() => {
			saved.value = false
		}, 2000)
	} catch (cause) {
		if (props.taskId === parentId) subtaskMessage.value = `${isLocalBuild && relation.relationKind === 'subtask' ? '删除子任务' : '移除关联'}失败：${getErrorText(cause)}`
	} finally {
		relationToDelete.value = undefined
		relationDeleting.value = false
	}
}

async function createAndRelateTask(title: string) {
	if (!props.editEnabled || subtaskSaving.value) return
	const {taskId, projectId} = props
	const kind = newTaskRelation.kind
	if (kind === 'subtask') return submitSubtask(title, true)

	try {
		if (kind === 'parenttask' && await taskHierarchySpan(taskId, 'subtask') >= MAX_TASK_DEPTH) throw new Error(TASK_DEPTH_MESSAGE)
		if (props.taskId !== taskId || props.projectId !== projectId) return
		const newTask = await taskStore.createNewTask({title, projectId})
		if (props.taskId !== taskId || props.projectId !== projectId) return
		newTaskRelation.task = {...newTask}
		await addTaskRelation()
	} catch (cause) {
		if (props.taskId === taskId && props.projectId === projectId) {
			subtaskMessage.value = `添加失败，名称已保留。原因：${getErrorText(cause)}`
		}
	}
}

// Related rows are lightweight snapshots. Never send their stale title,
// description, dates or reminders back when only the checkbox changed.
const pendingDone = reactive(new Map<number, boolean>())
async function toggleTaskDone(task: ITask, done: boolean) {
	if (!props.editEnabled || pendingDone.has(task.id) || done === task.done) return
	const editor = subtaskEditor, parentId = props.taskId
	const id = task.id
	const status = done ? TASK_STATUSES.DONE : TASK_STATUSES.TODO
	pendingDone.set(id, done)
	subtaskMessage.value = ''
	try {
		const {fields, conflict} = await saveTaskStatus(task, status, {parentId})
		if (editor !== subtaskEditor) return
		for (const tasks of Object.values(relatedTasks.value)) {
			const row = tasks?.find(item => item.id === id)
			if (row) Object.assign(row, fields)
		}
		if (conflict) {
			subtaskMessage.value = '任务状态已在其他地方修改，已加载最新状态，请核对后重试。'
			return
		}
		if (done) playPopSound()
		success({message: t('task.detail.updateSuccess')})
	} catch (cause) {
		if (editor === subtaskEditor) error(cause)
	} finally {
		pendingDone.delete(id)
	}
}
useTasktraceUndoGuard(() => pendingDone.size > 0 || subtaskSaving.value || renameSaving.value || !!subtaskTitle.value.trim() || renamingId.value !== null || showNewRelationForm.value, '请先完成或取消子任务编辑。')
</script>

<style lang="scss" scoped>
.subtask-quick-add,
.subtask-rename {
	.label {
		margin-block-end: .25rem;
	}

	.field {
		margin-block-end: 0;
	}
}

.subtask-rename {
	flex: 1;
	min-inline-size: min(100%, 22rem);
	margin-inline-start: .5rem;
}

.add-task-relation-button {
	margin-block-start: 0;

	svg {
		transition: transform $transition;
	}

	&.is-active svg {
		transform: rotate(45deg);
	}
}

.different-project {
	color: var(--grey-500);
	inline-size: auto;
}

.task-identifier {
	color: var(--grey-500);
	margin-inline-end: .35rem;
}

.title {
	font-size: 1rem;
	margin: 0;
}

.tasks {
	padding: .5rem;
}

.task {
	display: flex;
	flex-wrap: wrap;
	justify-content: space-between;
	padding: .75rem;
	transition: background-color $transition;
	border-radius: $radius;

	&:hover {
		background-color: var(--grey-200);
	}

	a {
		color: var(--text);
		transition: color ease $transition-duration;

		&:hover {
			color: var(--grey-900);
		}
	}

}

.remove {
	text-align: center;
	color: var(--danger);
	opacity: 0;
	transition: opacity $transition;
}

.task:hover .remove {
	opacity: 1;
}

.none {
	font-style: italic;
	text-align: center;
}

:deep(.multiselect .search-results button) {
	padding: 0.5rem;
}

.task-relation-search-field {
	position: relative;

	:deep(.quick-add-magic-trigger-btn) {
		position: absolute;
		inset-block-start: .75rem;
		inset-inline-end: .75rem;
		z-index: 4;
	}
}

// FIXME: The height of the actual checkbox in the <FancyCheckbox/> component is too much resulting in a 
//  weired positioning of the checkbox. Setting the height here is a workaround until we fix the styling 
//  of the component.
.task-done-checkbox {
	padding: 0;
	block-size: 18px; // The exact height of the checkbox in the container
	margin-inline-end: .75rem;
}
</style>
