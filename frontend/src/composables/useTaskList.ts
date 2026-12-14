import {useTasktraceTaskChanges} from './useTasktraceTaskChanges'
import {undoBlockReason} from '@/helpers/tasktraceUndo'
import {projectTasksList} from '@/client/generated'
import TaskModel from '@/models/task'
import {useProjectStore} from '@/stores/projects'
import {ref, shallowRef, shallowReactive, watch, computed, type ComputedGetter} from 'vue'
import {useRouter, isNavigationFailure} from 'vue-router'
import type {LocationQueryRaw} from 'vue-router'
import {useRouteQuery} from '@vueuse/router'

import TaskCollectionService, {
	type ExpandTaskFilterParam,
	getDefaultTaskFilterParams,
	type TaskFilterParams,
} from '@/services/taskCollection'
import type {ITask} from '@/modelTypes/ITask'
import {error} from '@/message'
import type {IProject} from '@/modelTypes/IProject'
import {useAuthStore} from '@/stores/auth'
import {useViewFiltersStore} from '@/stores/viewFilters'
import type {IProjectView} from '@/modelTypes/IProjectView'

export type Order = 'asc' | 'desc' | 'none'

export interface SortBy {
	id?: Order
	index?: Order
	done?: Order
	title?: Order
	priority?: Order
	due_date?: Order
	start_date?: Order
	end_date?: Order
	percent_done?: Order
	created?: Order
	updated?: Order
	done_at?: Order,
	position?: Order,
}

const VALID_SORT_FIELDS = new Set<string>(
	['id', 'index', 'done', 'title', 'priority', 'due_date', 'start_date',
		'end_date', 'percent_done', 'created', 'updated', 'done_at', 'position'],
)

function parseSortQuery(raw: string, fallback: SortBy): SortBy {
	const result: Record<string, Order> = {}
	for (const part of raw.split(',')) {
		const [field, order] = part.split(':')
		if (!VALID_SORT_FIELDS.has(field)) continue
		if (order !== 'asc' && order !== 'desc') continue
		result[field] = order
	}
	return Object.keys(result).length > 0 ? result as SortBy : {...fallback}
}

function serializeSortBy(sortBy: SortBy, defaultSort: SortBy): string | undefined {
	const keys = Object.keys(sortBy) as (keyof SortBy)[]
	const defaultKeys = Object.keys(defaultSort) as (keyof SortBy)[]
	const isDefault = keys.length === defaultKeys.length &&
		keys.every(k => sortBy[k] === defaultSort[k])
	if (isDefault) return undefined
	return keys.map(k => `${k}:${sortBy[k]}`).join(',')
}

const SORT_BY_DEFAULT: SortBy = {
	id: 'desc',
}

interface TaskListQueryState {
	sort: string | undefined
	filter: string | undefined
	s: string | undefined
	page: number
}

export function buildStoredQuery(state: TaskListQueryState): LocationQueryRaw {
	const query: LocationQueryRaw = {}
	if (state.sort) query.sort = state.sort
	if (state.filter) query.filter = state.filter
	if (state.s) query.s = state.s
	if (state.page > 1) query.page = String(state.page)
	return query
}

// This makes sure an id sort order is always sorted last.
// When tasks would be sorted first by id and then by whatever else was specified, the id sort takes
// precedence over everything else, making any other sort columns pretty useless.
function formatSortOrder(sortBy: SortBy, params: TaskFilterParams) {
	const sortKeys: (keyof SortBy)[] = (Object.keys(sortBy) as (keyof SortBy)[]).filter(key => key !== 'id')
	if (sortBy.id) sortKeys.push('id')
	return {...params, sort_by: sortKeys, order_by: sortKeys.map(key => sortBy[key] ?? 'asc')}
}

/**
 * This mixin provides a base set of methods and properties to get tasks.
 */
export function useTaskList(
	projectIdGetter: ComputedGetter<IProject['id']>,
	projectViewIdGetter: ComputedGetter<IProjectView['id']>,
	sortByDefault: SortBy = SORT_BY_DEFAULT,
	expandGetter: ComputedGetter<ExpandTaskFilterParam> = () => 'subtasks',
	includeCompletedGetter?: ComputedGetter<boolean>,
	statusFilterGetter?: ComputedGetter<string>,
) {
	
	const projectId = computed(() => projectIdGetter())
	const projectViewId = computed(() => projectViewIdGetter())

	const router = useRouter()
	const projectStore = useProjectStore()
	const includeCompleted = computed(() => includeCompletedGetter?.() ?? false)
	// The upstream default list has a persisted done=false view filter. Use the
	// project collection to include completed tasks without changing shared views.
	const useProjectCollection = computed(() => projectId.value > 0 && includeCompleted.value &&
        /^done\s*=\s*false$/i.test(projectStore.projects[projectId.value]?.views.find(view => view.id === projectViewId.value)?.filter?.filter?.trim() || ''))
	const viewFiltersStore = useViewFiltersStore()

	const params = ref<TaskFilterParams>({...getDefaultTaskFilterParams()})

	const page = useRouteQuery('page', '1', { transform: Number })
	const filter = useRouteQuery('filter')
	const s = useRouteQuery('s')

	watch(filter, v => { params.value.filter = (Array.isArray(v) ? v[0] : v) ?? '' }, { immediate: true })
	watch(s, v => { params.value.s = (Array.isArray(v) ? v[0] : v) ?? '' }, { immediate: true })

	watch(() => params.value.filter, v => { filter.value = v || undefined })
	watch(() => params.value.s, v => { s.value = v || undefined })

	const sortQuery = useRouteQuery('sort')

	const sortBy = computed<SortBy>({
		get() {
			const raw = sortQuery.value as string | undefined
			if (!raw) return {...sortByDefault}
			return parseSortQuery(raw, sortByDefault)
		},
		set(val: SortBy) {
			sortQuery.value = serializeSortBy(val, sortByDefault) || undefined
		},
	})

	const pendingQueryRestore = shallowRef<Promise<unknown>>()
	// Sidebar links omit the query, and project views are reused across navigation.
	let lastSyncedViewId: number | undefined
	watch(
		[projectViewId, sortQuery, filter, s, page],
		([viewId, sortValue, filterValue, sValue, pageValue]) => {
			const viewIdChanged = viewId !== lastSyncedViewId
			lastSyncedViewId = viewId

			// An invalid `?page=` becomes NaN via `transform: Number`; treat it as
			// the default so it neither blocks restoration nor wipes stored state.
			const currentPage = Number.isInteger(pageValue) ? pageValue : 1
			const urlIsEmpty = !sortValue && !filterValue && !sValue && currentPage === 1
			if (viewIdChanged && urlIsEmpty) {
				const storedQuery = viewFiltersStore.getViewQuery(viewId)
				if (Object.keys(storedQuery).length > 0) {
					const restore = router.replace({query: {...router.currentRoute.value.query, ...storedQuery}})
					pendingQueryRestore.value = restore
					restore
						.catch(failure => {
							if (!isNavigationFailure(failure)) throw failure
						})
						.finally(() => {
							if (pendingQueryRestore.value === restore) {
								pendingQueryRestore.value = undefined
							}
						})
					return
				}
			}

			const query = buildStoredQuery({
				sort: sortValue as string | undefined,
				filter: filterValue as string | undefined,
				s: sValue as string | undefined,
				page: currentPage,
			})
			if (Object.keys(query).length > 0) {
				viewFiltersStore.setViewQuery(viewId, query)
			} else {
				viewFiltersStore.clearViewQuery(viewId)
			}
		},
		{immediate: true},
	)

	const allParams = computed(() => {
		const loadParams = {...params.value}
		const statusFilter = statusFilterGetter?.()
		if (statusFilter) loadParams.filter = loadParams.filter ? `(${loadParams.filter}) && (${statusFilter})` : statusFilter

		// Relevance ranking only engages when no sort is sent, so omit the default
		// sort while searching and let an explicit user sort still take precedence.
		if (loadParams.s && !sortQuery.value) {
			loadParams.sort_by = []
			loadParams.order_by = []
			return loadParams
		}

		return formatSortOrder(sortBy.value, loadParams)
	})

	watch(
		[params, sortBy, page],
		([, , newPage], [, , oldPage]) => {
			// A redundant page write can cancel the navigation restoring a saved sort.
			if (newPage === oldPage && newPage !== 1) {
				page.value = 1
			}
		},
		{deep: true},
	)
	
	const authStore = useAuthStore()
	
	const getAllTasksParams = computed(() => {
		return [
			{
				projectId: projectId.value,
				viewId: projectViewId.value,
			},
			{
				...allParams.value,
				filter_timezone: authStore.settings.timezone,
				expand: expandGetter(),
			},
			page.value,
		] as const
	})

	watch([includeCompleted, () => statusFilterGetter?.()], () => { page.value = 1 })

	const taskCollectionService = shallowReactive(new TaskCollectionService())
	const projectLoading = ref(false)
	const projectPages = ref(0)
	const loading = computed(() => projectLoading.value || taskCollectionService.loading)
	const totalPages = computed(() => useProjectCollection.value ? projectPages.value : taskCollectionService.totalPages)

	const tasks = ref<ITask[]>([])
	let requestId = 0
	async function loadTasks(resetBeforeLoad: boolean = true) {
		const request = ++requestId
		if(resetBeforeLoad) {
			tasks.value = []
		}
		try {
			let loadedTasks: ITask[]
			if (useProjectCollection.value) {
				projectLoading.value = true
				const query = allParams.value
				const sort = query.sort_by.map((field, index) => ({field, order: query.order_by[index]})).filter(item => item.field !== 'position')
				const result = await projectTasksList({path: {project: projectId.value}, query: {
					page: page.value, per_page: query.per_page || 50, q: query.s,
					filter: query.filter, filter_timezone: authStore.settings.timezone,
					filter_include_nulls: query.filter_include_nulls,
					sort_by: sort.map(item => item.field), order_by: sort.map(item => item.order),
					expand: ['subtasks', 'comment_count', 'is_unread'],
				}})
				loadedTasks = (result.data.items || []).map(task => new TaskModel(task as unknown as Partial<ITask>))
				if (request === requestId) projectPages.value = result.data.total_pages || 0
			} else {
				loadedTasks = await taskCollectionService.getAll(...getAllTasksParams.value)
			}
			if (request === requestId) {
				tasks.value = loadedTasks
			}
		} catch (e) {
			error(e)
		} finally {
			if (request === requestId) projectLoading.value = false
		}
		return tasks.value
	}

	watch(() => pendingQueryRestore.value ? null : JSON.stringify([getAllTasksParams.value, useProjectCollection.value]), newParams => {
		if (newParams === null) {
			requestId++
			tasks.value = []
			return
		}

		loadTasks()
	}, {immediate: true, flush: 'post'})

	useTasktraceTaskChanges(() => loadTasks(false),
		change => !change.project_id || projectId.value <= 0 || change.project_id === projectId.value || tasks.value.some(task => task.id === change.task_id || task.id === change.related_task_id),
		() => loading.value || !!undoBlockReason.value)

	return {
		tasks,
		loading,
		totalPages,
		currentPage: page,
		loadTasks,
		params,
		sortByParam: sortBy,
	}
}
