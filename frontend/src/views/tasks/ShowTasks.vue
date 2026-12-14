<template>
	<div
		v-cy="'showTasks'"
		class="is-max-width-desktop has-text-start"
	>
		<h2 class="mbe-2 title">
			{{ pageTitle }}
		</h2>
		<TaskStatusFilter
			v-model="selectedStatuses"
			label="任务显示范围"
			class="mbe-3"
		/>
		<Message
			v-if="filteredLabels.length > 0"
			class="label-filter-info mbe-2"
		>
			<i18n-t
				keypath="task.show.filterByLabel"
				tag="span"
				class="filter-label-text"
			>
				<template #label>
					<XLabel
						v-for="label in filteredLabels"
						:key="label.id"
						:label="label"
					/>
				</template>
			</i18n-t>
			<BaseButton
				v-tooltip="$t('task.show.clearLabelFilter')"
				class="clear-filter-button"
				:aria-label="$t('task.show.clearLabelFilter')"
				@click="clearLabelFilter"
			>
				<Icon icon="times" />
			</BaseButton>
		</Message>
		<Message
			v-if="savedFilterIgnored"
			class="mbe-2"
		>
			{{ $t('task.show.savedFilterIgnored') }}
		</Message>
		<p
			v-if="!showAll"
			class="show-tasks-options"
		>
			<DatepickerWithRange
				:model-value="{dateFrom: dateFrom ?? null, dateTo: dateTo ?? null}"
				@update:modelValue="setDate"
			>
				<template #trigger="{toggle}">
					<XButton
						variant="primary"
						:shadow="false"
						class="mbe-2"
						@click.prevent.stop="toggle()"
					>
						{{ $t('task.show.select') }}
					</XButton>
				</template>
			</DatepickerWithRange>
			<FancyCheckbox
				:model-value="showNulls"
				class="mie-2"
				@update:modelValue="setShowNulls"
			>
				{{ $t('task.show.noDates') }}
			</FancyCheckbox>
			<FancyCheckbox
				:model-value="showOverdue"
				@update:modelValue="setShowOverdue"
			>
				{{ $t('task.show.overdue') }}
			</FancyCheckbox>
		</p>
		<p
			v-if="readFailed"
			role="alert"
		>
			任务读取失败，请检查连接。
			<button
				class="button is-small"
				type="button"
				@click="updateTasks"
			>
				重新读取
			</button>
		</p>
		<template v-else-if="!loading && (!tasks || tasks.length === 0) && showNothingToDo && !hasEmptyProjectGroups">
			<h3 class="has-text-centered mbs-6">
				{{ $t('task.show.noTasks') }}
			</h3>
			<LlamaCool class="llama-cool" />
		</template>

		<Card
			v-if="hasTasks || hasEmptyProjectGroups"
			:padding="false"
			class="has-overflow"
			:has-content="false"
			:loading="loading"
		>
			<OverviewTaskGroups
				:tasks="tasks"
				:ancestors="ancestors"
				:show-empty-projects="showEmptyProjects"
				:loading="loading"
				@taskMoved="updateTasks"
				@taskUpdated="updateTasks"
			/>
		</Card>
		<div
			v-else
			:class="{ 'is-loading': loading}"
			class="spinner"
		/>
	</div>
</template>

<script setup lang="ts">
import TaskStatusFilter from '@/components/tasks/partials/TaskStatusFilter.vue'
import {useTaskStatusFilter} from '@/composables/useTaskStatusFilter'
import {taskStatusFilterExpression} from '@/helpers/taskStatusFilter'
import {computed, ref, watch, watchEffect, onBeforeUnmount} from 'vue'
import {useRoute, useRouter} from 'vue-router'
import {useI18n} from 'vue-i18n'

import {formatDate} from '@/helpers/time/formatDate'
import {setTitle} from '@/helpers/setTitle'

import BaseButton from '@/components/base/BaseButton.vue'
import Icon from '@/components/misc/Icon'
import Message from '@/components/misc/Message.vue'
import FancyCheckbox from '@/components/input/FancyCheckbox.vue'
import OverviewTaskGroups from '@/components/tasks/partials/OverviewTaskGroups.vue'
import DatepickerWithRange from '@/components/date/DatepickerWithRange.vue'
import XLabel from '@/components/tasks/partials/Label.vue'
import {DATE_RANGES} from '@/components/date/dateRanges'
import LlamaCool from '@/assets/llama-cool.svg?component'
import type {ITask} from '@/modelTypes/ITask'
import {useAuthStore} from '@/stores/auth'
import {useTaskStore} from '@/stores/tasks'
import {useProjectStore} from '@/stores/projects'
import {useLabels} from '@/composables/useLabels'
import type {TaskFilterParams} from '@/services/taskCollection'
import TaskCollectionService from '@/services/taskCollection'
import TaskService from '@/services/task'
import {queueProgressRead} from '@/helpers/projectProgress'
import {useTasktraceTaskChanges} from '@/composables/useTasktraceTaskChanges'
import {undoBlockReason} from '@/helpers/tasktraceUndo'

const props = withDefaults(defineProps<{
	dateFrom?: Date | string,
	dateTo?: Date | string,
	showNulls?: boolean,
	showOverdue?: boolean,
	labelIds?: string[],
	showEmptyProjects?: boolean,
}>(), {
	showNulls: false,
	showOverdue: false,
	dateFrom: undefined,
	dateTo: undefined,
	labelIds: undefined,
	showEmptyProjects: false,
})
const emit = defineEmits<{
	'tasksLoaded': true,
	'clearLabelFilter': void,
}>()
const selectedStatuses = useTaskStatusFilter('tasktrace:overview-statuses', () => localStorage.getItem('tasktrace-completion-scope') || 'pending')
const legacyPendingScope = computed(() => taskStatusFilterExpression(selectedStatuses.value) === 'done = false')
const authStore = useAuthStore()
const taskStore = useTaskStore()
const projectStore = useProjectStore()
const {getLabelById} = useLabels()

const route = useRoute()
const router = useRouter()
const {t} = useI18n({useScope: 'global'})

const tasks = ref<ITask[]>([])
const ancestors = ref<ITask[]>([])
const hierarchyLoading = ref(false)
const readFailed = ref(false)
let loadVersion = 0
onBeforeUnmount(() => { ++loadVersion })
const showNothingToDo = ref<boolean>(false)
const taskCollectionService = ref(new TaskCollectionService())

setTimeout(() => showNothingToDo.value = true, 100)

const showAll = computed(() => typeof props.dateFrom === 'undefined' || typeof props.dateTo === 'undefined')

const filteredLabels = computed(() => {
	if (!props.labelIds || props.labelIds.length === 0) {
		return []
	}
	return props.labelIds
		.map(id => getLabelById(Number(id)))
		.filter(label => label !== null && label !== undefined)
})

const savedFilterIgnored = computed(() => {
	return (filteredLabels.value.length > 0 || !legacyPendingScope.value)
		&& filterIdUsedOnOverview.value
		&& typeof projectStore.projects[filterIdUsedOnOverview.value] !== 'undefined'
})

const pageTitle = computed(() => {
	// We need to define "key" because it is the first parameter in the array and we need the second
	const predefinedRange = Object.entries(DATE_RANGES)
		.find(([, value]) => props.dateFrom === value[0] && props.dateTo === value[1])
		?.[0]
	if (typeof predefinedRange !== 'undefined') {
		return t(`input.datepickerRange.ranges.${predefinedRange}`)
	}

	return showAll.value
		? t('task.show.titleCurrent')
		: t('task.show.fromuntil', {
			from: formatDate(props.dateFrom, 'LL'),
			until: formatDate(props.dateTo, 'LL'),
		})
})
const hasEmptyProjectGroups = computed(() => props.showEmptyProjects && Object.values(projectStore.projects).some(project => project.id > 0 && !project.isArchived))
const hasTasks = computed(() => tasks.value && tasks.value.length > 0)
const userAuthenticated = computed(() => authStore.authenticated)
const loading = computed(() => hierarchyLoading.value || taskStore.isLoading || taskCollectionService.value.loading)
const filterIdUsedOnOverview = computed(() => authStore.settings?.frontendSettings?.filterIdUsedOnOverview)

interface dateStrings {
	dateFrom: string,
	dateTo: string,
}

function setDate(dates: dateStrings) {
	router.push({
		name: route.name as string,
		query: {
			from: dates.dateFrom ?? props.dateFrom,
			to: dates.dateTo ?? props.dateTo,
			showOverdue: props.showOverdue ? 'true' : 'false',
			showNulls: props.showNulls ? 'true' : 'false',
		},
	})
}

function setShowOverdue(show: boolean) {
	router.push({
		name: route.name as string,
		query: {
			...route.query,
			showOverdue: show ? 'true' : 'false',
		},
	})
}

function setShowNulls(show: boolean) {
	router.push({
		name: route.name as string,
		query: {
			...route.query,
			showNulls: show ? 'true' : 'false',
		},
	})
}

function clearLabelFilter() {
	emit('clearLabelFilter')
}

async function loadPendingTasks(from: Date|string, to: Date|string, filterId: number | null | undefined) {
	// FIXME: HACK! This should never happen.
	// Since this route is authentication only, users would get an error message if they access the page unauthenticated.
	// Since this component is mounted as the home page before unauthenticated users get redirected
	// to the login page, they will almost always see the error message.
	if (!userAuthenticated.value) {
		return
	}

	const params: TaskFilterParams = {
		sort_by: ['due_date', 'id'],
		order_by: ['asc', 'desc'],
		filter: taskStatusFilterExpression(selectedStatuses.value),
		filter_include_nulls: props.showNulls,
		filter_timezone: authStore.settings.timezone,
		s: '',
		expand: ['comment_count', 'is_unread'],
	}

	if (!showAll.value) {

		params.filter += (params.filter ? ' && ' : '') + `due_date < '${to instanceof Date ? to.toISOString() : to}'`

		// NOTE: Ideally we could also show tasks with a start or end date in the specified range, but the api
		//       is not capable (yet) of combining multiple filters with 'and' and 'or'.

		if (!props.showOverdue) {
			params.filter += ` && due_date > '${from instanceof Date ? from.toISOString() : from}'`
		}
	}

	// Add label filtering
	if (props.labelIds && props.labelIds.length > 0) {
		const labelFilter = `labels in ${props.labelIds.join(', ')}`
		params.filter += params.filter ? ` && ${labelFilter}` : labelFilter
	}

	let projectId = null
	if (legacyPendingScope.value && showAll.value && filterId && typeof projectStore.projects[filterId] !== 'undefined'
		&& (!props.labelIds || props.labelIds.length === 0)) {
		projectId = filterId
	}

	const request = ++loadVersion
	hierarchyLoading.value = true
	readFailed.value = false
	try {
		const service = projectId === null ? new TaskService() : new TaskCollectionService()
		const matches: ITask[] = []
		for (let page = 1; ; page++) {
			const batch = await service.getAll(projectId === null ? {} : {projectId}, params, page)
			if (request !== loadVersion) return
			matches.push(...batch)
			if (page >= service.totalPages || !batch.length) break
		}
		const known = new Map(matches.map(task => [task.id, task]))
		const attempted = new Set(known.keys())
		let frontier = matches
		while (frontier.length) {
			const ids = frontier.flatMap(task => (task.relatedTasks?.parenttask || [])
				.filter(parent => parent.projectId === task.projectId).map(parent => parent.id))
				.filter(id => { if (attempted.has(id)) return false; attempted.add(id); return true })
			frontier = (await Promise.all(ids.map(id => queueProgressRead(async () => {
				try { return await new TaskService().get({id}) } catch { return null }
			})))).filter((task): task is ITask => task !== null)
			if (request !== loadVersion) return
			frontier.forEach(task => known.set(task.id, task))
		}
		tasks.value = matches
		const matchedIds = new Set(matches.map(task => task.id))
		ancestors.value = [...known.values()].filter(task => !matchedIds.has(task.id))
		emit('tasksLoaded', true)
	} catch {
		if (request === loadVersion) readFailed.value = true
	} finally { if (request === loadVersion) hierarchyLoading.value = false }
}

function updateTasks() {
	return loadPendingTasks(props.dateFrom, props.dateTo, filterIdUsedOnOverview.value)
}

// Both new matches and tasks leaving the current filter need a fresh query.
useTasktraceTaskChanges(updateTasks, () => true, () => hierarchyLoading.value || !!undoBlockReason.value)

// Keep sidebar setting changes from reloading tasks.
watch(
	[() => props.dateFrom, () => props.dateTo, filterIdUsedOnOverview, () => props.showOverdue, () => props.showNulls, selectedStatuses, () => props.labelIds],
	([from, to, filterId]) => loadPendingTasks(from, to, filterId),
	{immediate: true},
)
watchEffect(() => setTitle(pageTitle.value))
</script>

<style lang="scss" scoped>
.tasks {
	list-style: none;
	margin: 0;
}

.show-tasks-options {
	display: flex;
	flex-direction: column;
}

.llama-cool {
	margin: 3rem auto 0;
	display: block;
}

.label-filter-info {
	margin-block-end: 1rem;
	
	.clear-filter-button {
		margin-inline-start: auto;
		padding: 0.25rem 0.5rem;
		
		&:hover {
			color: var(--danger);
		}
	}

	:deep(.message.info) {
		inline-size: 100%;
		display: flex;
		align-items: center;
		justify-content: center;
		gap: 0.5rem;
	}
}
</style>
