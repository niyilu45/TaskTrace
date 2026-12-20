<template>
	<form
		class="member-progress-editor"
		@submit.prevent="save"
	>
		<div class="member-progress-editor__heading">
			<div>
				<strong>{{ author }} 的进展</strong>
				<span>该成员在 {{ date }} 已提交进展，可共同修改；保存后保留修改记录。</span>
			</div>
			<button
				type="submit"
				class="button is-primary"
				:disabled="saving || restoring || importingMedia || unchanged"
			>
				{{ saving ? '正在保存…' : importingMedia ? '正在插入图片或文件…' : '保存此成员进展' }}
			</button>
		</div>
		<Editor
			v-model="progress"
			:always-editing="true"
			:is-edit-enabled="!restoring"
			:allow-base64-images="true"
			:upload-callback="stageProgressImages"
			:placeholder="`修改 ${author} 在 ${date} 的进展`"
			@save="save"
			@uploading="importingMedia = $event"
		/>
		<DailyProgressConflict
			v-if="conflict"
			:source="conflict.preview"
			:disabled="saving || restoring || importingMedia"
			@accept="acceptLatestBase"
		/>
		<p
			class="member-progress-editor__status"
			role="status"
		>
			{{ message || `正文内有 ${imageCount} 张图片；选中图片后可按退格或 Delete 删除。` }}
		</p>
	</form>
</template>

<script setup lang="ts">
import {computed, onBeforeUnmount, onMounted, ref, watch} from 'vue'
import type {TaskComment} from '@/client/generated'
import {progressBase, readProgressHistoryForSave, saveProgressComment, pendingProgressReceipt, prepareProgressWrite, type PendingProgressCreate, type ProgressBase} from '@/helpers/saveProgressComment'
import DailyProgressConflict from './DailyProgressConflict.vue'
import {commentWriteHeaders, taskSaveFailureMessage, taskSaveStatus} from '@/helpers/taskSave'
import Editor from '@/components/input/AsyncEditor'
import {teamMemberKey} from '@/helpers/tasktraceTeamMembers'
import {stripTeamCommentMarkers} from '@/helpers/tasktraceTeam'
import {serializeProgressReferences, normalizeProgressReferences, type ProgressReference} from '@/helpers/progressReferences'
import {countProgressImages, persistProgressImages, stageProgressImages} from '@/helpers/progressEditorImages'
import {deleteTaskTraceDraft, forgetRememberedTaskTraceDraft, readTaskTraceDraft, rememberTaskTraceDraft, writeTaskTraceDraft} from '@/helpers/tasktraceDraftCache'
import {autoSaveSettings, useAutoSave} from '@/helpers/autoSave'
import {undoGroupHeaders, undoInProgress, useTasktraceUndoGuard} from '@/helpers/tasktraceUndo'
import {editorContentSignature} from '@/helpers/editorContentSignature'

const props = defineProps<{
	taskId: number,
	date: string,
	author: string,
	editor: string,
	history: TaskComment[],
}>()
const emit = defineEmits<{saved: [], busy: [value: boolean], dirty: [value: boolean]}>()

const progress = ref('')
const references = ref<ProgressReference[]>([])
const restoring = ref(true)
const saving = ref(false)
const importingMedia = ref(false)
watch(() => saving.value || importingMedia.value, busy => emit('busy', busy), {flush: 'sync'})
const message = ref('')
const loadedId = ref<number>()
const loadedTeamId = ref('')
const mergedIds = ref<number[]>([])
const mergedTeamIds = ref<string[]>([])
let pendingCreate: PendingProgressCreate | undefined
let version = 0
let loadedIdentity = ''

const imageCount = computed(() => countProgressImages(progress.value))
const snapshot = computed(() => JSON.stringify([editorContentSignature(progress.value), references.value]))
const savedSnapshot = ref('')
const unchanged = computed(() => snapshot.value === savedSnapshot.value)
watch(() => !restoring.value && !unchanged.value, dirty => emit('dirty', dirty), {flush: 'sync'})
const memberKey = computed(() => teamMemberKey(props.author) || 'member')
const cacheDay = computed(() => {
	// Draft file names allow only ASCII letters, digits, dots, dashes and
	// underscores. A percent-encoded domain account or email fails validation.
	const key = memberKey.value
	if (/^[a-z0-9._-]+$/i.test(key)) return props.date + '--' + key
	const bytes = new TextEncoder().encode(key)
	const encoded = btoa(Array.from(bytes, byte => String.fromCharCode(byte)).join(''))
	return props.date + '..' + encoded.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
})
type CachedDraft = {progress?: string, references?: ProgressReference[], source?: string}
const conflict = ref<ProgressBase | null>(null)
let originalVersion = ''
let hasCachedDraft = false
let deferredRefresh = false

function currentDraft() {
	return {progress: progress.value, references: normalizeProgressReferences(references.value), images: [], source: originalVersion}
}

function applyBase({selected, version: baseVersion}: ProgressBase, keepInput = false) {
	deferredRefresh = false
	originalVersion = baseVersion
	if (!keepInput) progress.value = selected.html
	references.value = normalizeProgressReferences(selected.references)
	loadedId.value = selected.id
	loadedTeamId.value = selected.teamId
	mergedIds.value = selected.mergedIds
	mergedTeamIds.value = selected.mergedTeamIds
	savedSnapshot.value = JSON.stringify([editorContentSignature(selected.html), references.value])
	conflict.value = null
}

function acceptLatestBase() {
	if (!conflict.value) return
	applyBase(conflict.value, true)
	if (!unchanged.value) rememberTaskTraceDraft('progress', props.taskId, cacheDay.value, currentDraft())
	message.value = '已保留当前输入，请合并需要的改动后再保存。'
}

useTasktraceUndoGuard(() => saving.value || importingMedia.value || restoring.value || !unchanged.value, '请先保存协作成员的每日进展草稿。')

async function load() {
	const identity = JSON.stringify([props.taskId, props.date, memberKey.value])
	// A synchronization refresh may update other members while this editor
	// contains a draft. Reload pristine editors, but keep an active edit intact.
	if (identity === loadedIdentity && (saving.value || importingMedia.value || (!restoring.value && !unchanged.value))) {
		if (!saving.value && !unchanged.value) deferredRefresh = true
		return
	}
	loadedIdentity = identity
	hasCachedDraft = false
	const request = ++version
	restoring.value = true
	message.value = ''
	applyBase(progressBase(props.history, props.date, props.author))
	try {
		const draft = await readTaskTraceDraft<CachedDraft>('progress', props.taskId, cacheDay.value)
		if (request !== version) return
		if (draft?.progress !== undefined) {
			progress.value = stripTeamCommentMarkers(draft.progress)
			references.value = normalizeProgressReferences(draft.references)
			if (!unchanged.value) {
				hasCachedDraft = true
				if (typeof draft.source === 'string') originalVersion = draft.source
				message.value = '已恢复 .cache 中的草稿，内容尚未保存。'
			}
		}
	} catch {
		if (request === version) message.value = '草稿恢复失败，已保留服务器内容。'
	}
	if (request === version) restoring.value = false
}

watch(() => [props.taskId, props.date, props.author, props.history] as const, load, {immediate: true, deep: true})
watch(snapshot, () => {
	if (!restoring.value) {
		if (!unchanged.value) rememberTaskTraceDraft('progress', props.taskId, cacheDay.value, currentDraft())
		else if (hasCachedDraft) {
			hasCachedDraft = false
			message.value = ''
			void deleteTaskTraceDraft('progress', props.taskId, cacheDay.value).catch(() => {})
		} else forgetRememberedTaskTraceDraft('progress', props.taskId, cacheDay.value)
		// Reverting the last local edit releases the original version. Show
		// changes that arrived while typing without restoring a stale draft.
		if (deferredRefresh && unchanged.value && !saving.value && !importingMedia.value) {
			applyBase(progressBase(props.history, props.date, props.author))
			message.value = ''
		}
	}
	if (!restoring.value && !unchanged.value) message.value = '内容尚未保存；自动保存只缓存到 .cache，点击保存后才会正式提交。'
})

function handleBeforeUnload(event: BeforeUnloadEvent) {
	if (restoring.value || unchanged.value) return
	rememberTaskTraceDraft('progress', props.taskId, cacheDay.value, currentDraft())
	event.preventDefault()
	event.returnValue = ''
}

async function cacheDraft() {
	if (restoring.value || unchanged.value) return
	const request = version, before = snapshot.value
	hasCachedDraft = true
	await writeTaskTraceDraft('progress', props.taskId, cacheDay.value, currentDraft())
	if (request === version && !saving.value && before === snapshot.value && !unchanged.value) message.value = '草稿已自动缓存到 .cache，内容尚未保存；点击保存后才会正式提交。'
}

async function save() {
	if (undoInProgress.value || saving.value || importingMedia.value || restoring.value || unchanged.value) return
	const taskId = props.taskId, day = props.date, author = props.author, editor = props.editor
	const request = version, cache = cacheDay.value
	const submittedReferences = normalizeProgressReferences(references.value)
	const previousId = loadedId.value, previousTeamId = loadedTeamId.value, original = originalVersion
	const submittedIds = [...mergedIds.value], submittedTeamIds = [...mergedTeamIds.value]
	let prepared = progress.value
	let visibleSignature = editorContentSignature(prepared)
	const current = () => taskId === props.taskId && day === props.date && teamMemberKey(author) === memberKey.value && request === version
	const applyUploaded = (html: string) => {
		prepared = html
		if (current() && editorContentSignature(progress.value) === visibleSignature) {
			progress.value = html
			visibleSignature = editorContentSignature(html)
		}
	}
	saving.value = true
	try {
		const latest = await readProgressHistoryForSave(taskId)
		const base = progressBase(latest, day, author)
		const receipt = pendingProgressReceipt(base, pendingCreate)
		if (original !== base.version && !receipt) {
			if (current()) {
				conflict.value = base
				message.value = taskSaveFailureMessage({status: 409})
			}
			return
		}
		const selected = base.selected
		const body = await persistProgressImages(prepared, taskId, applyUploaded)
		const absorbedIds = [...new Set([...submittedIds, ...selected.mergedIds, previousId, selected.id].filter((id): id is number => !!id))]
		const absorbedTeamIds = [...new Set([...submittedTeamIds, ...selected.mergedTeamIds, previousTeamId, selected.teamId].filter(Boolean))]
		const numericAttribute = absorbedIds.length ? ` data-tasktrace-merged="${absorbedIds.join(',')}"` : ''
		const teamAttribute = absorbedTeamIds.length ? ` data-tasktrace-team-merged="${absorbedTeamIds.join(',')}"` : ''
		const write = prepareProgressWrite(pendingCreate, receipt, {
			taskId, day, author, editor,
			heading: `<h3${numericAttribute}${teamAttribute}>每日进展 · ${day}</h3>`,
			content: body + serializeProgressReferences(submittedReferences),
			headers: await commentWriteHeaders(undoGroupHeaders(), base.source),
		})
		pendingCreate = write
		const saved = write.receipt ?? await saveProgressComment(taskId, write.comment, undefined, write.headers)
		pendingCreate = undefined
		if (!current()) return
		if (editorContentSignature(progress.value) === visibleSignature) progress.value = body
		deferredRefresh = false
		originalVersion = saved.comment || write.comment
		conflict.value = null
		loadedId.value = saved.id
		loadedTeamId.value = write.id
		mergedIds.value = absorbedIds
		mergedTeamIds.value = absorbedTeamIds
		savedSnapshot.value = JSON.stringify([editorContentSignature(body), submittedReferences])
		if (unchanged.value) {
			hasCachedDraft = false
			forgetRememberedTaskTraceDraft('progress', taskId, cache)
			void deleteTaskTraceDraft('progress', taskId, cache).catch(() => {})
		} else rememberTaskTraceDraft('progress', taskId, cache, currentDraft())
		message.value = unchanged.value ? `${author} 的当天进展已保存；其他成员的进展未改动。` : '提交的进展已保存；仍有新修改尚未保存。'
		emit('saved')
	} catch (cause) {
		if (current()) message.value = taskSaveFailureMessage(cause)
		if (current() && taskSaveStatus(cause) === 409) {
			try {
				const history = await readProgressHistoryForSave(taskId)
				if (current()) conflict.value = progressBase(history, day, author)
			} catch { /* Keep the submitted draft and conflict message. */ }
		}
	} finally {
		saving.value = false
	}
}

useAutoSave(async () => {
	if (autoSaveSettings.enabled && !saving.value) await cacheDraft()
})
onMounted(() => window.addEventListener('beforeunload', handleBeforeUnload))
onBeforeUnmount(() => {
	if (saving.value || importingMedia.value) emit('busy', false)
	++version
	if (autoSaveSettings.enabled) void cacheDraft().catch(() => {})
	window.removeEventListener('beforeunload', handleBeforeUnload)
})
</script>

<style scoped lang="scss">
.member-progress-editor {
	display: grid;
	gap: .6rem;
	padding: .8rem;
	border: 1px solid var(--grey-200);
	border-radius: $radius;
	background: var(--grey-50);
}

.member-progress-editor__heading {
	display: flex;
	align-items: start;
	justify-content: space-between;
	gap: .75rem;

	div {
		display: grid;
		gap: .2rem;
	}

	span {
		color: var(--grey-600);
		font-size: .8125rem;
	}
}

.member-progress-editor__status {
	margin: 0;
	color: var(--grey-600);
	font-size: .8125rem;
}

@media (width <= 48rem) {
	.member-progress-editor__heading {
		align-items: stretch;
		flex-direction: column;
	}
}
</style>
