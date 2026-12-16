<template>
	<div
		v-if="enabled"
		ref="commentsRef"
		class="content details comments-container"
	>
		<DailyProgress
			v-if="canWrite"
			:key="taskId"
			ref="dailyProgress"
			:task-id="taskId"
			@saved="dailyProgressSaved"
		/>
		<p
			v-if="commentRefreshWarning"
			class="notification is-warning"
			role="status"
		>
			{{ commentRefreshWarning }}
		</p>
		<h2
			v-if="canWrite || visibleComments.length > 0"
			class="comments-heading task-section-title"
			:class="{'d-print-none': visibleComments.length === 0}"
		>
			<span>
				<span class="icon is-grey">
					<Icon :icon="['far', 'comments']" />
				</span>
				{{ $t('task.comment.title') }}
			</span>
			<span
				v-if="visibleComments.length > 0"
				class="comment-sort-button"
			>最新评论在前</span>
			<label
				v-if="commentAuthors.length > 1"
				class="comment-author-filter"
			>
				<span>筛选用户</span>
				<select
					v-model="selectedAuthor"
					class="input"
				>
					<option value="">全部用户</option>
					<option
						v-for="author in commentAuthors"
						:key="author"
						:value="author"
					>{{ author }}</option>
				</select>
			</label>
		</h2>
		<div class="comments">
			<p
				v-if="sourceMessage"
				role="status"
			>
				{{ sourceMessage }}
			</p>
			<div
				v-if="linkedComment && !comments.some(item => item.id === linkedComment?.id)"
				:id="`comment-${linkedComment.id}`"
				class="media comment linked-comment"
			>
				<div class="media-content">
					<strong>引用的原记录</strong>
					<ReadonlyRichText :html="linkedComment.comment" />
				</div>
			</div>
			<span
				v-if="taskCommentService.loading && !saving.size && !creating"
				class="is-flex is-align-items-center mbs-4 mbe-4 mis-2"
			>
				<span class="loader is-inline-block mie-2" />
				{{ $t('task.comment.loading') }}
			</span>
			<div
				v-for="c in filteredComments"
				:id="`comment-${c.id}`"
				:key="c.id"
				class="media comment"
			>
				<figure class="media-left is-hidden-mobile">
					<CommentAuthorAvatar
						:user="c.author"
						:author="commentAuthor(c)"
						:avatar="commentAvatar(c)"
						:team-authored="commentIsTeamAuthored(c)"
						:size="48"
						class="image is-avatar"
					/>
					<figcaption class="is-sr-only">
						{{ $t('misc.avatarOfUser', {user: commentAuthor(c)}) }}
					</figcaption>
				</figure>
				<div class="media-content">
					<div class="comment-info">
						<CommentAuthorAvatar
							:user="c.author"
							:author="commentAuthor(c)"
							:avatar="commentAvatar(c)"
							:team-authored="commentIsTeamAuthored(c)"
							:size="20"
							class="image is-avatar d-print-none"
						/>
						<strong :title="commentAuthorTitle(c)">{{ commentAuthor(c) }}</strong>
						<span
							v-if="commentProgressEditLabel(c)"
							class="comment-progress-editor-label"
							:title="commentProgressEditTitle(c)"
						>
							{{ commentProgressEditLabel(c) }}
						</span>
						<span
							v-tooltip="formatDateLong(c.created)"
							class="has-text-grey"
						>
							{{ formatDisplayDate(c.created) }}
						</span>
						<span
							v-if="+new Date(c.created) !== +new Date(c.updated)"
							v-tooltip="formatDateLong(c.updated)"
						>
							· {{ $t('task.comment.edited', {date: formatDisplayDate(c.updated)}) }}
						</span>
						<a
							v-tooltip="$t('task.comment.permalink')"
							:href="`#comment-${c.id}`"
							class="comment-permalink"
							:title="$t('task.comment.permalink')"
							@click.prevent.stop="copy(getCommentUrl(`${c.id}`))"
						>
							<span class="is-sr-only">{{ $t('task.comment.permalink') }}</span>
							<Icon icon="link" />
						</a>
						<CustomTransition name="fade">
							<span
								v-if="saving.has(c.id)"
								class="is-inline-flex"
							>
								<span class="loader is-inline-block mie-2" />
								{{ $t('misc.saving') }}
							</span>
							<span
								v-else-if="
									!taskCommentService.loading &&
										saved === c.id
								"
								class="has-text-success"
							>
								{{ $t('misc.saved') }}
							</span>
						</CustomTransition>
					</div>
					<template v-if="isOutstandingActivity(c.comment) || progressDatesByComment[c.id]">
						<ReadonlyRichText :html="c.comment" />
						<div
							v-if="commentCanEdit(c)"
							class="reference-comment-actions d-print-none"
						>
							<button
								v-if="progressDatesByComment[c.id] && !c.progressArchived"
								type="button"
								class="button is-small"
								@click="editDailyProgress(progressDatesByComment[c.id], commentProgressAuthor(c))"
							>
								编辑当天进展
							</button>
							<button
								v-if="commentCanDelete(c)"
								type="button"
								class="button is-small"
								@click="toggleDelete(c.id)"
							>
								{{ $t('misc.delete') }}
							</button>
						</div>
					</template>
					<Editor
						v-else
						v-model="c.comment"
						:is-edit-enabled="commentCanEdit(c)"
						:upload-callback="attachmentUpload"
						:upload-enabled="true"
						:bottom-actions="actions[c.id]"
						:show-save="true"
						:enable-discard-shortcut="true"
						:enable-mentions="true"
						:project-id="projectId"
						initial-mode="preview"
						@update:modelValue="queueEdit(c)"
						@save="queueEdit(c, true)"
					/>
					<div
						v-if="failures.has(c.id)"
						role="alert"
						class="notification is-warning"
					>
						{{ failures.get(c.id) }}
						<button
							type="button"
							class="button is-small"
							@click="reloadComment(c)"
						>
							放弃本次编辑，读取最新内容
						</button>
					</div>
					<ProgressBacklinks :items="progressBacklinkMap[c.id] || []" />
					<Reactions 
						v-model="c.reactions"
						class="mbs-2 d-print-none"
						entity-kind="comments"
						:entity-id="c.id"
						:disabled="!canWrite"
					/>
				</div>
			</div>

			<PaginationEmit
				v-if="taskCommentService.totalPages > 1"
				:total-pages="taskCommentService.totalPages"
				:current-page="currentPage"
				@pageChanged="changePage"
			/>

			<div
				v-if="canWrite"
				class="media comment d-print-none"
				:class="{'new-comment-top': commentSortOrder === 'desc'}"
			>
				<figure
					v-if="authStore.info"
					class="media-left is-hidden-mobile"
				>
					<UserAvatar
						:user="authStore.info"
						:size="48"
						class="image is-avatar"
					/>
					<figcaption class="is-sr-only">
						{{ $t('misc.avatarOfUser', {user: getDisplayName(authStore.info)}) }}
					</figcaption>
				</figure>
				<div class="media-content">
					<div class="form">
						<CustomTransition name="fade">
							<span
								v-if="taskCommentService.loading && creating"
								class="is-inline-flex"
							>
								<span class="loader is-inline-block mie-2" />
								{{ $t('task.comment.creating') }}
							</span>
						</CustomTransition>
						<div class="field">
							<Editor
								v-if="editorActive"
								ref="newCommentEditor"
								v-model="newCommentText"
								:class="{
									'is-loading':
										taskCommentService.loading &&
										!saving.size,
								}"
								:upload-callback="attachmentUpload"
								:placeholder="$t('task.comment.placeholder')"
								:enable-mentions="true"
								:project-id="projectId"
								:storage-key="commentStorageKey"
								@save="addComment()"
							/>
						</div>
						<div class="field">
							<XButton
								:loading="taskCommentService.loading && !saving.size"
								:disabled="newCommentText === ''"
								@click="addComment()"
							>
								{{ $t('task.comment.comment') }}
							</XButton>
						</div>
					</div>
				</div>
			</div>
		</div>


		<Modal
			:enabled="!!commentToDelete"
			@close="!deleting && (commentToDelete = null)"
			@submit="deleteComment"
		>
			<template #header>
				<span>{{ $t('task.comment.delete') }}</span>
			</template>

			<template #text>
				<p>
					{{ $t('task.comment.deleteText1') }}<br>
					<strong class="has-text-white">{{ isLocalBuild ? '删除后可使用“撤销”恢复。' : $t('misc.cannotBeUndone') }}</strong>
				</p>
			</template>
		</Modal>
	</div>
</template>

<script setup lang="ts">
import {ref, reactive, computed, nextTick, provide, shallowReactive, watch, onBeforeUnmount} from 'vue'
import {useTasktraceTaskChanges} from '@/composables/useTasktraceTaskChanges'
import {useTasktraceUndoGuard, undoInProgress} from '@/helpers/tasktraceUndo'
import {isLocalBuild} from '@/helpers/tasktraceLocal'
import {isEditorContentEmpty} from '@/helpers/editorContentEmpty'
import {useI18n} from 'vue-i18n'
import {useRoute} from 'vue-router'
import {taskCommentsRead, taskCommentsUpdate, taskCommentsDelete, type TaskComment} from '@/client/generated'
import {commentWriteHeaders, taskSaveFailureMessage, taskSaveStatus, withTaskSaveDeadline} from '@/helpers/taskSave'
import {invalidateTaskHistory} from '@/helpers/sharedOutstanding'
import {parseProgressNote, progressBacklinks} from '@/helpers/progressNotes'
import ReadonlyRichText from './ReadonlyRichText.vue'
import ProgressBacklinks from './ProgressBacklinks.vue'

import CustomTransition from '@/components/misc/CustomTransition.vue'
import Editor from '@/components/input/AsyncEditor'
import PaginationEmit from '@/components/misc/PaginationEmit.vue'
import UserAvatar from '@/components/misc/UserAvatar.vue'
import CommentAuthorAvatar from './CommentAuthorAvatar.vue'

import TaskCommentService from '@/services/taskComment'
import TaskCommentModel from '@/models/taskComment'

import type {ITaskComment} from '@/modelTypes/ITaskComment'
import type {ITask} from '@/modelTypes/ITask'

import {uploadFile, uploadFilesForEditor} from '@/helpers/attachments'
import {success} from '@/message'
import {formatDateLong, formatDisplayDate} from '@/helpers/time/formatDate'
import {clearEditorDraft} from '@/helpers/editorDraftStorage'
import {getDisplayName} from '@/models/user'
import DailyProgress from './DailyProgress.vue'
import {useConfigStore} from '@/stores/config'
import {useAuthStore} from '@/stores/auth'
import {useTasktraceTeamStore} from '@/stores/tasktraceTeam'
import Reactions from '@/components/input/Reactions.vue'
import {useCopyToClipboard} from '@/composables/useCopyToClipboard'
import {commentReplyContextKey, scrollAndHighlightComment} from '@/components/tasks/partials/commentReplyContext'
import {readTeamCommentMarker, serializeTeamCommentMarker, stripTeamCommentMarkers, teamCommentActor} from '@/helpers/tasktraceTeam'
import {teamMemberKey} from '@/helpers/tasktraceTeamMembers'
import {isOutstandingComment, isOutstandingActivity} from '@/helpers/tasktraceCommentTypes'

const props = withDefaults(defineProps<{
	taskId: number,
	projectId: number,
	canWrite?: boolean
	initialComments: ITaskComment[]
}>(), {
	canWrite: true,
})

const copy = useCopyToClipboard()
const route = useRoute()
const dailyProgress = ref<InstanceType<typeof DailyProgress> | null>(null)
const linkedComment = ref<TaskComment | null>(null)
const sourceMessage = ref('')
let sourceRequest = 0
const progressDatesByComment = computed<Record<number, string>>(() => Object.fromEntries(comments.value.flatMap(comment => {
	const note = parseProgressNote({comment: comment.comment})
	return note.daily ? [[comment.id, note.date]] : []
})))
const progressBacklinkMap = computed(() => progressBacklinks(comments.value.filter(comment => !comment.progressArchived) as unknown as TaskComment[]))
async function editDailyProgress(date: string, author: string) {
	if (!await dailyProgress.value?.switchDate(date)) return
	await nextTick()
	const targetAuthor = teamMemberKey(author)
	const current = teamMemberKey(authStore.info?.username || teamStore.status.username || '')
	const input = targetAuthor === current
		? document.getElementById(`progress-text-${props.taskId}`)
		: [...document.querySelectorAll<HTMLElement>('[data-progress-author-key]')].find(element => element.dataset.progressAuthorKey === targetAuthor)
	input?.scrollIntoView({block: 'center', behavior: 'smooth'})
	input?.focus({preventScroll: true})
}
async function revealSourceComment() {
	const request = ++sourceRequest
	const id = Number(route.hash.match(/^#comment-([1-9]\d*)$/)?.[1])
	linkedComment.value = null; sourceMessage.value = ''
	if (!Number.isSafeInteger(id) || id < 1 || !enabled.value) return
	try {
		if (!comments.value.some(comment => comment.id === id)) {
			sourceMessage.value = '正在读取原记录…'
			const result = await taskCommentsRead({path: {task: props.taskId, commentid: id}})
			if (request !== sourceRequest) return
			linkedComment.value = result.data
		}
		sourceMessage.value = ''
		await nextTick()
		if (request === sourceRequest) scrollAndHighlightComment(id)
	} catch {
		if (request === sourceRequest) sourceMessage.value = '原记录暂时无法读取，可能已删除或无访问权限；引用中的快照仍可查看。'
	}
}

const {t} = useI18n({useScope: 'global'})
const configStore = useConfigStore()
const authStore = useAuthStore()
const teamStore = useTasktraceTeamStore()

const commentSortOrder = ref<'asc' | 'desc'>('desc')

const comments = ref<ITaskComment[]>([])
const visibleComments = computed(() => comments.value.filter(comment => !isOutstandingComment(comment.comment || '')))
const selectedAuthor = ref('')
const commentIsTeamAuthored = (comment: ITaskComment) => Boolean(readTeamCommentMarker(comment.comment || ''))
const commentAuthorIdentity = (comment: ITaskComment) => teamCommentActor(comment.comment || '', getDisplayName(comment.author))
const commentAuthor = (comment: ITaskComment) => commentIsTeamAuthored(comment) ? teamStore.displayNameFor(commentAuthorIdentity(comment)) : commentAuthorIdentity(comment)
const commentAuthorTitle = (comment: ITaskComment) => commentIsTeamAuthored(comment) ? teamStore.identityTitleFor(commentAuthorIdentity(comment)) : commentAuthor(comment)
const commentProgressEditLabel = (comment: ITaskComment) => {
	const value = readTeamCommentMarker(comment.comment || '')
	if (!value?.editor || teamMemberKey(value.editor) === teamMemberKey(value.author)) return ''
	return `修改了 ${teamStore.displayNameFor(value.author)} 的进展`
}
const commentProgressEditTitle = (comment: ITaskComment) => {
	const author = readTeamCommentMarker(comment.comment || '')?.author || ''
	return author ? `被修改的进展属于：${teamStore.identityTitleFor(author)}` : ''
}
const commentAvatar = (comment: ITaskComment) => {
	return teamStore.avatarFor(commentAuthorIdentity(comment))
}
const commentProgressAuthor = (comment: ITaskComment) => {
	return readTeamCommentMarker(comment.comment || '')?.author || comment.author.username || commentAuthorIdentity(comment)
}
const taskOwnedByCurrent = computed(() => {
	const binding = teamStore.bindingForTask?.(props.taskId)
	const current = authStore.info?.username || teamStore.status.username || ''
	return !!binding?.owner && teamMemberKey(binding.owner) === teamMemberKey(current)
})
const commentOwnedByCurrent = (comment: ITaskComment) => {
	const marker = readTeamCommentMarker(comment.comment || '')
	const current = authStore.info?.username || teamStore.status.username || ''
	return marker ? teamMemberKey(commentAuthorIdentity(comment)) === teamMemberKey(current) : comment.author.id === currentUserId.value
}
const commentCanEdit = (comment: ITaskComment) => props.canWrite && (commentOwnedByCurrent(comment) || taskOwnedByCurrent.value)
const commentCanDelete = (comment: ITaskComment) => props.canWrite && (commentOwnedByCurrent(comment) || taskOwnedByCurrent.value)
const commentAuthors = computed(() => [...new Set(visibleComments.value.map(commentAuthor).filter(Boolean))].sort((a, b) => a.localeCompare(b)))
const filteredComments = computed(() => selectedAuthor.value ? visibleComments.value.filter(comment => commentAuthor(comment) === selectedAuthor.value) : visibleComments.value)
const savedComments = reactive(new Map<number, string>())
const uploading = ref(0)
let teamProfilesRequested = false
function rememberComments() {
	savedComments.clear()
	comments.value.forEach(comment => savedComments.set(comment.id, comment.comment))
	if (isLocalBuild && !teamProfilesRequested && comments.value.some(commentIsTeamAuthored)) {
		teamProfilesRequested = true
		void teamStore.refresh().catch(() => undefined)
	}
	void revealSourceComment()
}

async function refreshDailyProgressHistory() {
	await nextTick()
	return await dailyProgress.value?.refreshHistory()
}

const commentToDelete = ref<{task: number, commentid: number, original: string} | null>(null)
const deleting = ref(false)
const saving = reactive(new Set<number>())
const newCommentText = ref('')

const saved = ref<ITask['id'] | null>(null)

const currentUserId = computed(() => authStore.info?.id)
const enabled = computed(() => configStore.taskCommentsEnabled)
const actions = computed(() => {
	if (!props.canWrite) {
		return {}
	}
	return Object.fromEntries(visibleComments.value.map((comment) => {
		const list: {action: () => void, title: string}[] = [{
			action: () => startReplyTo(comment),
			title: t('task.comment.reply'),
		}]
		if (commentCanDelete(comment)) {
			list.push({
				action: () => toggleDelete(comment.id),
				title: t('misc.delete'),
			})
		}
		return [comment.id, list]
	}))
})

const frontendUrl = computed(() => configStore.frontendUrl)
const commentStorageKey = computed(() => `task-comment-${props.taskId}`)

const currentPage = ref(1)

const commentsRef = ref<HTMLElement | null>(null)
const newCommentEditor = ref<{setReplyContent: (html: string) => Promise<void>} | null>(null)

provide(commentReplyContextKey, {
	findComment: (id: number) => comments.value.find(c => c.id === id),
	scrollToComment: scrollAndHighlightComment,
})

// Strip <mention-user> elements from a reply quote so reposting the parent
// body doesn't trigger fresh notifications for users mentioned in the
// original. The inner text is kept so the quote still reads correctly.
function stripMentionsForQuote(html: string): string {
	if (!html) {
		return ''
	}
	const doc = new DOMParser().parseFromString(`<div>${html}</div>`, 'text/html')
	doc.querySelectorAll('mention-user').forEach((el) => {
		const label = (el.getAttribute('data-label') ?? el.textContent ?? '').trim()
		el.replaceWith(label ? `@${label.replace(/^@+/, '')}` : '')
	})
	return doc.body.firstElementChild?.innerHTML ?? ''
}

async function startReplyTo(parent: ITaskComment) {
	const body = stripMentionsForQuote(parent.comment ?? '')
	const draft = `<blockquote data-comment-id="${parent.id}">${body}</blockquote><p></p>`
	if (!editorActive.value) {
		editorActive.value = true
	}
	// Editor mounts asynchronously through defineAsyncComponent; wait until
	// the ref is populated before pushing content in. Bail with a warning
	// rather than fall back to `newCommentText = draft` — the modelValue
	// watcher in TipTap.vue would land the editor in preview mode, leaving
	// the user unable to type without clicking the editor first.
	const editor = await waitForEditorRef()
	if (!editor) {
		console.warn('Reply editor did not mount in time; aborting reply prefill.')
		return
	}
	await editor.setReplyContent(draft)
}

async function waitForEditorRef() {
	const start = performance.now()
	while (!newCommentEditor.value && performance.now() - start < 2000) {

		await nextTick()
	}
	return newCommentEditor.value
}


async function attachmentUpload(files: File[] | FileList): Promise<string[]> {
	uploading.value++
	try {
		return await uploadFilesForEditor((file, onSuccess) => uploadFile(props.taskId, file, onSuccess), files)
	} finally { uploading.value-- }
}

const taskCommentService = shallowReactive(new TaskCommentService())

const commentRefreshWarning = ref('')
async function dailyProgressSaved() {
	const taskId = props.taskId
	currentPage.value = 1
	commentRefreshWarning.value = ''
	try { await loadComments(taskId, true) }
	catch {
		if (taskId === props.taskId) commentRefreshWarning.value = '进展已保存，评论列表暂时未刷新；请稍后刷新查看，无需重复保存。'
	}
}

async function loadComments(taskId: ITask['id'], force = false) {
	if (!enabled.value || hasEdits()) {
		return
	}

	if (currentPage.value === 1) {
		taskCommentService.totalPages = 0
		taskCommentService.resultCount = 0
	}

	if (!force && commentSortOrder.value === 'asc' && typeof props.initialComments !== 'undefined' && currentPage.value === 1) {
		if (props.initialComments.length < configStore.maxItemsPerPage) {
			comments.value = props.initialComments
			rememberComments()
			await refreshDailyProgressHistory()
			return
		}
	}

	const version = viewVersion
	const before = JSON.stringify(comments.value)
	const selectedPage = currentPage.value
	const loaded = await taskCommentService.getAll({taskId}, {order_by: commentSortOrder.value}, selectedPage)
	if (disposed || version !== viewVersion || hasEdits() || taskId !== props.taskId || selectedPage !== currentPage.value || before !== JSON.stringify(comments.value)) return false
	comments.value = loaded
	rememberComments()
	return await refreshDailyProgressHistory()
}

async function changePage(page: number) {
	if (hasEdits()) {
		commentRefreshWarning.value = '请先保存或放弃当前评论修改，再翻页。'
		return
	}
	commentsRef.value?.scrollIntoView({ behavior: 'smooth', block: 'start', inline: 'nearest' })
	currentPage.value = page
	await loadComments(props.taskId)
}

const editorActive = ref(true)
const creating = ref(false)

async function addComment() {
	if (undoInProgress.value || creating.value || newCommentText.value === '') {
		return
	}

	const version = viewVersion
	creating.value = true

	try {
		const newComment = new TaskCommentModel()
		newComment.taskId = props.taskId
		const submitted = newCommentText.value
		newComment.comment = submitted
		const comment = await taskCommentService.create(newComment)
		if (disposed || version !== viewVersion) return
		savedComments.set(comment.id, comment.comment)

		if (commentSortOrder.value === 'desc' && currentPage.value > 1) {
			currentPage.value = 1
			await loadComments(props.taskId)
		} else if (commentSortOrder.value === 'desc') {
			comments.value.unshift(comment)
		} else {
			comments.value.push(comment)
		}
		if (disposed || version !== viewVersion) return
		if (newCommentText.value === submitted) {
			newCommentText.value = ''
			clearEditorDraft(commentStorageKey.value)
		}

		if (commentSortOrder.value === 'desc') {
			commentsRef.value?.scrollIntoView({behavior: 'smooth', block: 'start', inline: 'nearest'})
		}

		success({message: t('task.comment.addedSuccess')})
	} finally {
		if (version === viewVersion) creating.value = false
	}
}

function toggleDelete(commentId: ITaskComment['id']) {
	const original = savedComments.get(commentId)
	if (original === undefined || deleting.value) return
	if (edits.has(commentId)) {
		commentRefreshWarning.value = '这条评论有尚未保存的修改，请先保存或放弃修改。'
		return
	}
	commentToDelete.value = {task: props.taskId, commentid: commentId, original}
}

interface CommentEdit {
	task: number
	row: ITaskComment
	original: string
	timer?: ReturnType<typeof setTimeout>
	writing: boolean
	queued: boolean
}

const edits = new Map<number, CommentEdit>()
const failures = reactive(new Map<number, string>())
let disposed = false
const hasEdits = () => saving.size > 0 || comments.value.some(comment => savedComments.get(comment.id) !== comment.comment)
const busy = () => creating.value || deleting.value || hasEdits()
useTasktraceTaskChanges(() => loadComments(props.taskId, true), change => change.task_id === props.taskId, busy)

useTasktraceUndoGuard(() => !isEditorContentEmpty(newCommentText.value) || uploading.value > 0 || busy(), '请先保存或清空评论草稿，再撤销。')
function flushEdits() {
	for (const edit of edits.values()) {
		if (edit.timer === undefined) continue
		clearTimeout(edit.timer)
		edit.timer = undefined
		if (!undoInProgress.value) void saveEdit(edit)
	}
	edits.clear()
	saving.clear()
	failures.clear()
}

onBeforeUnmount(() => {
	flushEdits()
	sourceRequest++
	disposed = true
})

// Keep the draft, timer and original version together, even when the user
// starts editing a second comment before the first write finishes.
function queueEdit(row: ITaskComment, immediate = false) {
	const original = savedComments.get(row.id)
	if (undoInProgress.value || disposed || original === undefined) return
	const edit: CommentEdit = edits.get(row.id) ?? {task: props.taskId, row, original, writing: false, queued: false}
	edits.set(row.id, edit)
	clearTimeout(edit.timer)
	edit.timer = undefined
	if (immediate) void saveEdit(edit)
	else edit.timer = setTimeout(() => {
		edit.timer = undefined
		void saveEdit(edit)
	}, 5000)
}

async function versionHeaders(path: {task: number, commentid: number}, original: string) {
	const headers = await commentWriteHeaders({}, original)
	// Web Crypto is unavailable on some non-local HTTP origins.
	if (!headers['X-TaskTrace-Comment-SHA256']) {
		const {data} = await withTaskSaveDeadline(signal => taskCommentsRead({path, signal}))
		if (data.comment !== original) throw Object.assign(new Error(), {status: 409})
	}
	return headers
}

async function saveEdit(edit: CommentEdit) {
	if (undoInProgress.value) return
	if (edit.writing) {
		edit.queued = true
		return
	}
	const {row, task, original} = edit
	const id = row.id
	const current = () => !disposed && task === props.taskId && edits.get(id) === edit
	const submitted = row.comment
	if (!submitted || submitted === original) {
		if (current()) {
			edits.delete(id)
			failures.delete(id)
		}
		return
	}
	// Rich-text editors can drop HTML comments. Keep this record's shared
	// identity, never a marker pasted from another comment.
	const marker = readTeamCommentMarker(original)
	const comment = stripTeamCommentMarkers(submitted) + (marker ? serializeTeamCommentMarker(marker) : '')
	const path = {task, commentid: id}
	edit.writing = true
	if (current()) saving.add(id)
	try {
		const headers = await versionHeaders(path, original)
		const {data} = await withTaskSaveDeadline(signal => taskCommentsUpdate({path, headers, body: {comment}, signal}))
		edit.original = data.comment ?? comment
		invalidateTaskHistory(task)
		if (current()) {
			savedComments.set(id, edit.original)
			failures.delete(id)
			if (row.comment === submitted) {
				row.comment = edit.original
				if (data.updated) row.updated = new Date(data.updated)
				saved.value = id
				setTimeout(() => { if (saved.value === id) saved.value = null }, 2000)
			}
		}
	} catch (cause) {
		clearTimeout(edit.timer)
		edit.timer = undefined
		edit.queued = false
		if (current()) failures.set(id, taskSaveStatus(cause) === 404
			? '评论已删除或无法访问。当前输入已保留，请先复制需要的内容。'
			: taskSaveFailureMessage(cause))
		return
	} finally {
		edit.writing = false
		if (current()) saving.delete(id)
	}
	if (edit.queued) {
		edit.queued = false
		await saveEdit(edit)
	} else if (current() && edit.timer === undefined) edits.delete(id)
}

function forgetComment(id: number) {
	const index = comments.value.findIndex(row => row.id === id)
	if (index >= 0) comments.value.splice(index, 1)
	savedComments.delete(id)
	edits.delete(id)
	failures.delete(id)
	if (linkedComment.value?.id === id) linkedComment.value = null
}

async function reloadComment(row: ITaskComment) {
	const edit = edits.get(row.id)
	if (!edit || edit.writing || edit.timer !== undefined) return
	const draft = row.comment
	const current = () => edits.get(row.id) === edit && row.comment === draft && !edit.writing && edit.timer === undefined
	try {
		const path = {task: edit.task, commentid: row.id}
		const {data} = await withTaskSaveDeadline(signal => taskCommentsRead({path, signal}))
		if (!current()) return
		row.comment = data.comment ?? ''
		savedComments.set(row.id, row.comment)
		edits.delete(row.id)
		failures.delete(row.id)
	} catch (cause) {
		if (!current()) return
		if (taskSaveStatus(cause) === 404) forgetComment(row.id)
		else failures.set(row.id, taskSaveFailureMessage(cause))
	}
}

async function deleteComment() {
	const target = commentToDelete.value
	if (!target || deleting.value || undoInProgress.value) return
	const {task, commentid, original} = target
	const path = {task, commentid}
	const active = () => !disposed && task === props.taskId && commentToDelete.value === target
	deleting.value = true
	try {
		const headers = await versionHeaders(path, original)
		await withTaskSaveDeadline(signal => taskCommentsDelete({path, headers, signal}))
		invalidateTaskHistory(task)
		if (!active()) return
		forgetComment(commentid)
		commentRefreshWarning.value = ''
		success({message: t('task.comment.deleteSuccess')})
	} catch (cause) {
		if (!active()) return
		if (taskSaveStatus(cause) === 404) {
			forgetComment(commentid)
			commentRefreshWarning.value = '这条评论已删除或无法访问。'
		} else if (taskSaveStatus(cause) === 409) {
			commentRefreshWarning.value = '评论已被修改，本次没有删除。请核对最新内容后再操作。'
			if (savedComments.get(commentid) === original) {
				await loadComments(task, true).catch(() => undefined)
			}
		} else {
			commentRefreshWarning.value = '未能删除评论。' + taskSaveFailureMessage(cause)
		}
	} finally {
		if (active()) {
			commentToDelete.value = null
			deleting.value = false
		}
	}
}

let viewVersion = 0
watch(
	[() => props.taskId, () => props.initialComments],
	([task], [previous]) => {
		if (previous && previous !== task) {
			flushEdits()
			viewVersion++
			sourceRequest++
			comments.value = []
			savedComments.clear()
			commentToDelete.value = null
			deleting.value = false
			creating.value = false
			saved.value = null
			newCommentText.value = ''
			linkedComment.value = null
			commentRefreshWarning.value = ''
			sourceMessage.value = ''
		}
		if (hasEdits()) return
		currentPage.value = 1
		void loadComments(task)
	},
	{immediate: true},
)

watch(() => route.hash, revealSourceComment)

function getCommentUrl(commentId: string) {
	const baseUrl = frontendUrl.value.endsWith('/') ? frontendUrl.value.slice(0, -1) : frontendUrl.value
	const url = new URL(location.pathname + location.search, baseUrl)
	url.hash = `comment-${commentId}`
	return url.toString()
}
</script>

<style lang="scss" scoped>
.reference-comment-actions {
	display: flex;
	flex-wrap: wrap;
	gap: .5rem;
	margin-block-start: .5rem;
}

.media {
	align-items: flex-start;
	display: flex;
	text-align: inherit;
	padding-block-start: .5rem;

	& + .media {
		margin-block-start: .5rem;
	}
}

.media-left {
	flex-basis: auto;
	flex-grow: 0;
	flex-shrink: 0;
	margin: 0 .5rem !important;
}

.comment-info {
	display: flex;
	align-items: center;
	gap: .5rem;

	img {
		@media screen and (max-width: $tablet) {
			display: block;
			inline-size: 20px;
			block-size: 20px;
			padding-inline-end: 0;
			margin-inline-end: .5rem;
		}

		@media screen and (min-width: $tablet) {
			display: none;
		}
	}


	span,
	.comment-permalink {
		font-size: .75rem;
		line-height: 1;
	}

	.comment-permalink {
		font-size: 1rem;
		border: 1px solid transparent;
		padding: 0.25rem;
		border-radius: 1rem;
		color: var(--grey, hsl(0, 0%, 48%));
	}
	.comment-permalink:hover {
		color: var(--grey-dark, hsl(0, 0%, 29%));
		border-color: var(--grey-dark, hsl(0, 0%, 29%));
	}
}

.image.is-avatar {
	border-radius: 100%;
}

.media-content {
	flex-basis: auto;
	flex-grow: 1;
	flex-shrink: 1;
	text-align: inherit;
	inline-size: calc(100% - 48px - 2rem);
}

.comments-heading {
	display: flex;
	align-items: center;
	justify-content: flex-start;
	gap: .75rem;
	flex-wrap: wrap;

	> :first-child {
		margin-inline-end: auto;
	}
}

.comment-progress-editor-label {
	color: var(--grey-600);
	font-size: .75rem;
}

.comment-author-filter {
	display: inline-flex;
	align-items: center;
	gap: .4rem;
	font-size: .75rem;
	font-weight: 400;

	.input {
		min-inline-size: 8rem;
		block-size: 2rem;
	}
}

.comment-sort-button {
	font-size: .75rem;
	font-weight: normal;
	color: var(--grey-500);
	display: inline-flex;
	align-items: center;
	gap: .25rem;

	&:hover {
		color: var(--grey-700);
	}
}

.comments {
	display: flex;
	flex-direction: column;
}

.new-comment-top {
	order: -1;
}

.comments-container {
	scroll-margin-block-start: 4rem;
}

.media.comment {
	scroll-margin-block-start: 4rem;
	transition: background-color .3s ease-out;
	border-radius: $radius;
}

.media.comment.comment-highlight {
	background-color: hsla(var(--primary-hsl), 0.18);
	transition: background-color .15s ease-in;
}
</style>
