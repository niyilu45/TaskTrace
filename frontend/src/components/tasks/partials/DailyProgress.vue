<template>
	<section class="daily-progress">
		<h3 class="task-section-title">
			记录每日进展
		</h3>
		<AutoSaveSettings />
		<button
			v-if="restoring"
			type="button"
			class="button"
			:disabled="saving || referenceLoading || importingMedia"
			@click="switchDate(date, true)"
		>
			重新读取当天进展
		</button>
		<label :for="`progress-date-${taskId}`">记录日期</label>
		<ProgressDatePicker
			:id="`progress-date-${taskId}`"
			:model-value="date"
			:marked-dates="progressDates"
			:disabled="saving || referenceLoading || importingMedia || busyMembers.size > 0"
			@update:modelValue="switchDate"
		/>
		<section
			class="daily-progress-editors"
			aria-label="当天各成员进展"
		>
			<div class="daily-progress__heading-row">
				<div>
					<label :for="`progress-text-${taskId}`">我的进展</label>
					<p>我的编辑框始终保留。图片直接插入正文，选中后可按退格或 Delete 删除。</p>
				</div>
				<button
					class="button is-primary"
					type="button"
					:disabled="saving || referenceLoading || restoring || sharedBusy || importingMedia || !canSave"
					@click="save"
				>
					{{ saving ? '正在保存…' : importingMedia ? '正在插入图片或文件…' : '保存进展' }}
				</button>
			</div>
			<div
				:id="`progress-text-${taskId}`"
				class="daily-progress__editor"
				tabindex="-1"
			>
				<Editor
					v-model="progress"
					:always-editing="true"
					:is-edit-enabled="!restoring"
					:allow-base64-images="true"
					:upload-callback="stageProgressImages"
					placeholder="今天完成了什么？可直接粘贴图片。"
					@save="save"
					@uploading="importingMedia = $event"
				/>
			</div>
			<p class="progress-image-count">
				正文内有 {{ imageCount }} 张图片。自动保存只缓存到 .cache；点击“保存进展”后才会正式提交。
			</p>

			<DailyProgressConflict
				v-if="conflict"
				:source="conflict.preview"
				:disabled="saving || restoring || importingMedia || referenceLoading"
				@accept="acceptLatestBase"
			/>
			<section
				v-if="otherAuthorsForDate.length"
				class="member-progress-list"
				aria-label="其他成员当天进展"
			>
				<h4>其他成员在当天提交的进展</h4>
				<DailyProgressMemberEditor
					v-for="author in otherAuthorsForDate"
					:key="`${date}:${teamMemberKey(author)}`"
					:task-id="taskId"
					:date="date"
					:author="author"
					:editor="currentUsername"
					:history="referenceHistory"
					:data-progress-author-key="teamMemberKey(author)"
					@busy="setMemberBusy(author, $event)"
					@dirty="setMemberDirty(author, $event)"
					@saved="memberSaved"
				/>
			</section>
		</section>

		<div class="reference-picker">
			<label>引用历史进展</label>
			<button
				type="button"
				class="button"
				:disabled="saving || restoring || referenceLoading || referenceDates.length === 0"
				@click="openReferencePicker"
			>
				{{ referenceLoading ? '正在读取…' : '引用历史进展' }}
			</button>
			<p class="reference-hint">
				在表格中勾选一个或多个更早日期。引用保留当时内容，原记录不变。
			</p>
		</div>
		<section
			v-if="references.length"
			aria-label="已引用的历史进展"
			class="progress-references"
		>
			<button
				type="button"
				class="reference-toggle"
				:aria-expanded="referencesExpanded"
				@click="referencesExpanded = !referencesExpanded"
			>
				{{ referencesExpanded ? '收起引用的历史进展' : `展开引用的历史进展（${references.length}）` }}
			</button>
			<template v-if="referencesExpanded">
				<article
					v-for="reference in references"
					:key="reference.id"
					class="progress-reference"
					:data-reference-date="reference.date"
				>
					<div class="reference-heading">
						<strong>引用 {{ reference.date }} 的进展</strong>
						<span v-if="reference.sourceMissing">原记录已不可用</span>
						<a
							v-else
							:href="`/tasks/${reference.taskId}#comment-${Math.max(...reference.commentIds)}`"
							target="_blank"
							rel="noopener noreferrer"
						>查看原记录</a>
						<button
							type="button"
							class="button is-small"
							:aria-label="`移除 ${reference.date} 的引用`"
							:disabled="saving || restoring || referenceLoading"
							@click="references = references.filter(item => item.id !== reference.id)"
						>
							移除引用
						</button>
					</div>
					<ReadonlyRichText :html="reference.html" />
				</article>
			</template>
		</section>
		<Modal
			:enabled="showReferencePicker"
			aria-label="引用历史进展"
			wide
			@close="cancelReferencePicker"
		>
			<section
				class="reference-dialog"
				aria-labelledby="reference-dialog-title"
			>
				<h2 id="reference-dialog-title">
					引用历史进展
				</h2>
				<p>勾选需要引用的历史进展，可同时选择多个日期。</p>
				<div class="reference-table-wrap">
					<table class="reference-table">
						<thead>
							<tr>
								<th scope="col">
									选择
								</th><th scope="col">
									日期
								</th><th scope="col">
									历史进展信息
								</th>
							</tr>
						</thead>
						<tbody>
							<tr
								v-for="candidate in referenceCandidates"
								:key="candidate.date"
							>
								<td>
									<input
										v-model="selectedReferenceDates"
										type="checkbox"
										:value="candidate.date"
										:aria-label="`引用 ${candidate.date} 的进展`"
									>
								</td>
								<th scope="row">
									{{ candidate.date }}
								</th>
								<td><ReadonlyRichText :html="candidate.html" /></td>
							</tr>
						</tbody>
					</table>
				</div>
				<div class="reference-dialog__actions">
					<button
						type="button"
						class="button"
						@click="cancelReferencePicker"
					>
						取消
					</button>
					<button
						type="button"
						class="button is-primary"
						:disabled="selectedReferenceDates.length === 0 || referenceLoading"
						@click="confirmReferences"
					>
						{{ referenceLoading ? '正在添加…' : '确定' }}
					</button>
				</div>
			</section>
		</Modal>

		<SharedOutstanding
			:task-id="taskId"
			:disabled="saving || referenceLoading"
			@saved="emit('saved')"
			@busy="sharedBusy = $event"
		/>

		<div class="daily-progress-actions">
			<span role="status">{{ message || 'Ctrl + Enter 快速保存，历史记录保留在下方。' }}</span>
		</div>
	</section>
</template>

<script setup lang="ts">
import {computed, onBeforeUnmount, onMounted, reactive, ref, watch} from 'vue'
import {progressBase, readProgressHistoryForSave, saveProgressComment, pendingProgressReceipt, prepareProgressWrite, type PendingProgressCreate, type ProgressBase} from '@/helpers/saveProgressComment'
import DailyProgressConflict from './DailyProgressConflict.vue'
import {commentWriteHeaders, taskSaveFailureMessage, taskSaveStatus} from '@/helpers/taskSave'
import Editor from '@/components/input/AsyncEditor'
import AutoSaveSettings from './AutoSaveSettings.vue'
import DailyProgressMemberEditor from './DailyProgressMemberEditor.vue'
import ProgressDatePicker from './ProgressDatePicker.vue'
import SharedOutstanding from './SharedOutstanding.vue'
import ReadonlyRichText from './ReadonlyRichText.vue'
import {readTaskHistory, sharedOutstanding, changeOutstanding} from '@/helpers/sharedOutstanding'
import {finalProgressNotes, mergedDay, sortProgressNotes} from '@/helpers/progressNotes'
import {createProgressReference, normalizeProgressReferences, serializeProgressReferences, type ProgressReference} from '@/helpers/progressReferences'
import {autoSaveSettings, useAutoSave} from '@/helpers/autoSave'
import {useAuthStore} from '@/stores/auth'
import {useTasktraceTeamStore} from '@/stores/tasktraceTeam'
import {stripTeamCommentMarkers} from '@/helpers/tasktraceTeam'
import {teamMemberKey} from '@/helpers/tasktraceTeamMembers'
import {isLocalBuild} from '@/helpers/tasktraceLocal'
import {deleteTaskTraceDraft, forgetRememberedTaskTraceDraft, readTaskTraceDraft, rememberTaskTraceDraft, writeTaskTraceDraft} from '@/helpers/tasktraceDraftCache'
import {countProgressImages, persistProgressImages, stageProgressImages} from '@/helpers/progressEditorImages'
import {isEditorContentEmpty} from '@/helpers/editorContentEmpty'
import {editorContentSignature} from '@/helpers/editorContentSignature'
import {useTasktraceUndoGuard, undoGroupHeaders, undoInProgress} from '@/helpers/tasktraceUndo'

const props = defineProps<{taskId: number}>()
const emit = defineEmits<{saved: []}>()
const authStore = useAuthStore()
const teamStore = useTasktraceTeamStore()
const date = ref('')
const progress = ref('')
const currentUsername = computed(() => authStore.info?.username || teamStore.status.username || '')
const binding = computed(() => teamStore.bindingForTask(props.taskId))
const collaborative = computed(() => !!binding.value)
const mergedIds = ref<number[]>([])
const mergedTeamIds = ref<string[]>([])
const autoCommentId = ref<number>()
const autoTeamId = ref('')
const saving = ref(false)
const importingMedia = ref(false)
const sharedBusy = ref(false)
const busyMembers = reactive(new Set<string>())
const dirtyMembers = reactive(new Map<string, string>())
const references = ref<ProgressReference[]>([])
const showReferencePicker = ref(false)
const selectedReferenceDates = ref<string[]>([])
const referencesExpanded = ref(false)
const referenceLoading = ref(false)
const referenceHistory = ref<Awaited<ReturnType<typeof readTaskHistory>>>([])
const restoring = ref(true)
const message = ref('')
const lastSaved = ref('')
let version = 0
let historyRefreshVersion = 0
let appliedRefreshVersion = 0
let deferredEditorRefresh = false

const imageCount = computed(() => countProgressImages(progress.value))
const canSave = computed(() => !!autoCommentId.value || references.value.length > 0 || imageCount.value > 0 || !isEditorContentEmpty(progress.value))
// A dirty editor can still reference a deleted revision. Only live history
// marks a date, including a save just added to referenceHistory below.
const progressDates = computed(() => [...new Set(sortProgressNotes(referenceHistory.value).filter(note => note.daily).map(note => note.date))])
const otherAuthorsForDate = computed(() => {
	const current = teamMemberKey(currentUsername.value)
	const result: string[] = []
	for (const note of finalProgressNotes(referenceHistory.value)) {
		if (!note.daily || note.date !== date.value || !note.author || teamMemberKey(note.author) === current) continue
		if (!result.some(author => teamMemberKey(author) === teamMemberKey(note.author))) result.push(note.author.trim())
	}
	// A remote deletion must not unmount an editor containing unsaved work.
	for (const [key, author] of dirtyMembers) {
		if (!result.some(value => teamMemberKey(value) === key)) result.push(author)
	}
	return result
})
const referenceDates = computed(() => [...new Set(sortProgressNotes(referenceHistory.value)
	.filter(note => note.daily && note.date < date.value && !references.value.some(reference => reference.date === note.date))
	.map(note => note.date))].sort().reverse())
const referenceCandidates = computed(() => referenceDates.value.map(day => ({date: day, html: mergedDay(referenceHistory.value, day).html})))

type ProgressDraft = {html: string, references: ProgressReference[], source?: string}
type CachedProgressDraft = {progress?: string, references?: ProgressReference[], source?: string}
const conflict = ref<ProgressBase | null>(null)
let originalVersion = ''

function applyBase({selected, version: baseVersion}: ProgressBase, keepInput = false) {
	autoCommentId.value = selected.id
	autoTeamId.value = selected.teamId
	mergedIds.value = selected.mergedIds
	mergedTeamIds.value = selected.mergedTeamIds
	deferredEditorRefresh = false
	originalVersion = baseVersion
	const refs = normalizeProgressReferences(selected.references)
	lastSaved.value = snapshot(selected.html, refs)
	if (!keepInput) {
		progress.value = selected.html
		references.value = refs
	}
	conflict.value = null
}

function loadedProgressMessage() {
	return autoCommentId.value ? '已载入我在当天的最终进展；保存后评论区会保留修改记录。' : '我在此日期尚无进展。'
}

function acceptLatestBase() {
	if (!conflict.value) return
	applyBase(conflict.value, true)
	stash()
	rememberCurrentDraft()
	message.value = '已保留当前输入，请合并需要的改动后再保存。'
}

const drafts = reactive(new Map<string, ProgressDraft>())
const cachedSnapshots = new Map<string, string>()
const pendingCreates = new Map<string, PendingProgressCreate>()
const snapshot = (html = progress.value, refs = references.value) => JSON.stringify([date.value, editorContentSignature(html), refs])
const draftKey = (taskId = props.taskId, day = date.value) => `${taskId}:${day}`

useTasktraceUndoGuard(() => saving.value || importingMedia.value || referenceLoading.value || sharedBusy.value || drafts.size > 0 || (!restoring.value && snapshot() !== lastSaved.value), '请先保存每日进展及其他日期的草稿。')

function stash() {
	if (undoInProgress.value || restoring.value || !date.value) return
	const key = draftKey()
	if (snapshot() === lastSaved.value) {
		// A date switch can reload this key before the next autosave tick.
		if (drafts.delete(key) && cachedSnapshots.delete(key)) {
			void deleteTaskTraceDraft('progress', props.taskId, date.value).catch(() => {
				if (!cachedSnapshots.has(key)) cachedSnapshots.set(key, '')
			})
		}
		return
	}
	drafts.set(key, {html: progress.value, source: originalVersion, references: normalizeProgressReferences(references.value)})
}

function rememberCurrentDraft() {
	if (restoring.value || !date.value) return
	if (snapshot() === lastSaved.value) {
		forgetRememberedTaskTraceDraft('progress', props.taskId, date.value)
		return
	}
	rememberTaskTraceDraft('progress', props.taskId, date.value, {progress: progress.value, source: originalVersion, references: normalizeProgressReferences(references.value), images: []})
}

function handleBeforeUnload(event: BeforeUnloadEvent) {
	rememberCurrentDraft()
	if (drafts.size === 0 && (restoring.value || snapshot() === lastSaved.value)) return
	event.preventDefault()
	event.returnValue = ''
}

async function cacheChangedDrafts() {
	let changed = false
	const prefix = `${props.taskId}:`
	for (const key of [...cachedSnapshots.keys()]) {
		if (!key.startsWith(prefix) || drafts.has(key)) continue
		await deleteTaskTraceDraft('progress', props.taskId, key.slice(prefix.length))
		if (!drafts.has(key)) cachedSnapshots.delete(key)
		changed = true
	}
	for (const [key, draft] of drafts) {
		if (!key.startsWith(prefix)) continue
		const signature = JSON.stringify(draft)
		if (cachedSnapshots.get(key) === signature) continue
		cachedSnapshots.set(key, signature)
		try {
			await writeTaskTraceDraft('progress', props.taskId, key.slice(prefix.length), {progress: draft.html, source: draft.source, references: draft.references, images: []})
		} catch (error) {
			if (cachedSnapshots.get(key) === signature) cachedSnapshots.set(key, '')
			throw error
		}
		if (cachedSnapshots.get(key) === signature) changed = true
	}
	if (changed && !restoring.value && !saving.value && snapshot() !== lastSaved.value) message.value = '草稿已自动缓存到 .cache，内容尚未保存；点击“保存进展”后才会正式提交。'
}

async function switchDate(value: string, initial = false) {
	if (importingMedia.value || busyMembers.size > 0) return false
	if (saving.value || referenceLoading.value) {
		message.value = '正在保存或读取引用，请完成后再切换日期。'
		return false
	}
	if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false
	if (!initial) stash()
	if (date.value !== value) dirtyMembers.clear()
	++historyRefreshVersion
	const request = ++version
	const taskId = props.taskId
	restoring.value = true
	date.value = value
	message.value = ''
	let loaded = false
	try {
		const history = await readTaskHistory(taskId)
		if (request !== version || taskId !== props.taskId) return false
		referenceHistory.value = history
		showReferencePicker.value = false
		selectedReferenceDates.value = []
		const base = progressBase(history, value, currentUsername.value)
		applyBase(base)
		const key = draftKey(taskId, value)
		let draft = drafts.get(key)
		if (!draft) {
			try {
				const cached = await readTaskTraceDraft<CachedProgressDraft>('progress', taskId, value)
				if (request !== version || taskId !== props.taskId) return false
				const legacy = JSON.parse(localStorage.getItem(`tasktrace-progress-draft-${taskId}`) || 'null')
				const saved = cached || (legacy?.date === value ? legacy : null)
				if (saved?.progress !== undefined) {
					draft = {html: stripTeamCommentMarkers(saved.progress), source: typeof saved.source === 'string' ? saved.source : undefined, references: normalizeProgressReferences(saved.references)}
					cachedSnapshots.set(key, JSON.stringify(draft))
				}
			} catch {
				message.value = '草稿恢复失败，已保留服务器内容。'
			}
		}
		if (request !== version || taskId !== props.taskId) return false
		if (draft && snapshot(draft.html, draft.references) === lastSaved.value) {
			draft = undefined
			drafts.delete(key)
		}
		if (draft) {
			// A background refresh or date switch must not silently rebase a draft
			// onto a newer server version that the editor never displayed.
			originalVersion = draft.source ?? base.source
			progress.value = draft.html
			references.value = normalizeProgressReferences(draft.references)
		}
		loaded = true
		message.value = draft
			? '已恢复 .cache 中的草稿，内容尚未保存；点击“保存进展”后才会正式提交。'
			: loadedProgressMessage()
	} catch {
		message.value = '历史读取失败，已暂停保存，请重新选择日期重试。'
		return false
	} finally {
		if (request === version) restoring.value = !loaded
	}
	return loaded
}

function setMemberBusy(author: string, busy: boolean) {
	if (busy) busyMembers.add(teamMemberKey(author))
	else busyMembers.delete(teamMemberKey(author))
}

function setMemberDirty(author: string, dirty: boolean) {
	if (dirty) dirtyMembers.set(teamMemberKey(author), author)
	else dirtyMembers.delete(teamMemberKey(author))
}

async function memberSaved() {
	emit('saved')
	await refreshHistory()
}

function applySynchronizedProgress() {
	const base = progressBase(referenceHistory.value, date.value, currentUsername.value)
	const changed = base.version !== originalVersion || base.selected.id !== autoCommentId.value
	applyBase(base)
	if (changed) message.value = loadedProgressMessage()
}

async function refreshHistory(fresh = false) {
	if (restoring.value) return false
	const before = snapshot()
	const day = date.value
	const pristine = !saving.value && !importingMedia.value && before === lastSaved.value
	const request = ++historyRefreshVersion
	const taskId = props.taskId
	try {
		const history = await readTaskHistory(taskId, {fresh})
		if (request !== historyRefreshVersion || taskId !== props.taskId || busyMembers.size > 0) return false
		appliedRefreshVersion = request
		referenceHistory.value = history
		if (pristine && day === date.value && !restoring.value && !saving.value && !importingMedia.value && snapshot() === before && before === lastSaved.value) {
			applySynchronizedProgress()
		} else if (!saving.value && snapshot() !== lastSaved.value) {
			deferredEditorRefresh = true
		}
		return true
	} catch {
		return false
	}
}

watch(() => props.taskId, async () => {
	if (isLocalBuild && !teamStore.loaded) {
		try { await teamStore.refresh() } catch { /* Personal progress remains available while collaboration status is unavailable. */ }
	}
	const now = new Date()
	const today = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
	await switchDate(today, true)
}, {immediate: true})

watch([progress, references], () => {
	stash()
	rememberCurrentDraft()
	if (!restoring.value && snapshot() !== lastSaved.value) message.value = '内容尚未保存；自动保存只会缓存到 .cache，点击“保存进展”后才会正式提交。'
	else if (deferredEditorRefresh && !restoring.value && !saving.value && !importingMedia.value) applySynchronizedProgress()
}, {deep: true})

async function loadReferenceHistory() {
	const taskId = props.taskId, request = version
	const before = appliedRefreshVersion
	const history = await readTaskHistory(taskId)
	if (request !== version || taskId !== props.taskId) return false
	// Sync may have replaced the entire list while the picker was reading.
	if (appliedRefreshVersion === before) referenceHistory.value = history
	return true
}

async function openReferencePicker() {
	if (saving.value || restoring.value || referenceLoading.value) return
	referenceLoading.value = true
	try {
		if (!await loadReferenceHistory()) return
		selectedReferenceDates.value = []
		showReferencePicker.value = true
	} catch {
		message.value = '历史进展读取失败，请重试。'
	} finally {
		referenceLoading.value = false
	}
}

function cancelReferencePicker() {
	showReferencePicker.value = false
	selectedReferenceDates.value = []
}

async function confirmReferences() {
	if (saving.value || restoring.value || referenceLoading.value || selectedReferenceDates.value.length === 0) return
	const taskId = props.taskId
	const selectedDates = [...selectedReferenceDates.value]
	referenceLoading.value = true
	try {
		if (!await loadReferenceHistory()) return
		let added = 0
		for (const sourceDate of selectedDates) {
			if (references.value.some(item => item.date === sourceDate)) continue
			const reference = createProgressReference(taskId, sourceDate, date.value, mergedDay(referenceHistory.value, sourceDate))
			if (reference) {
				references.value.push(reference)
				added++
			}
		}
		showReferencePicker.value = false
		selectedReferenceDates.value = []
		if (added) {
			referencesExpanded.value = true
			message.value = `已添加 ${added} 条引用，请在今日进展中填写更正说明。`
		} else {
			message.value = '所选日期已无可引用的进展，请重新选择。'
		}
	} catch {
		message.value = '引用读取失败，现有内容已保留，请重试。'
	} finally {
		referenceLoading.value = false
	}
}

async function save() {
	if (importingMedia.value) return
	if (undoInProgress.value || restoring.value || saving.value || referenceLoading.value || sharedBusy.value || !canSave.value) return
	if (snapshot() === lastSaved.value) {
		message.value = '没有需要保存的修改。'
		return
	}
	const taskId = props.taskId, day = date.value, request = version
	const headers = undoGroupHeaders()
	const author = currentUsername.value, shared = collaborative.value
	const submittedReferences = normalizeProgressReferences(references.value)
	const submittedIds = [...mergedIds.value], submittedTeamIds = [...mergedTeamIds.value]
	const previousId = autoCommentId.value, previousTeamId = autoTeamId.value, original = originalVersion
	const key = draftKey(taskId, day)
	let prepared = progress.value
	let visibleSignature = editorContentSignature(prepared)
	const current = () => taskId === props.taskId && day === date.value && request === version
	const applyUploaded = (html: string) => {
		prepared = html
		if (current() && editorContentSignature(progress.value) === visibleSignature) {
			progress.value = html
			visibleSignature = editorContentSignature(html)
		}
	}
	const historyAtStart = appliedRefreshVersion
	let verifyHistory = false
	saving.value = true
	++historyRefreshVersion
	try {
		const latestHistory = await readProgressHistoryForSave(taskId)
		const latest = progressBase(latestHistory, day, author)
		const latestSelected = latest.selected
		const appendRevision = shared || latestSelected.siblings.length > 0
		const compareBeforeWrite = appendRevision || previousId !== latestSelected.id || !globalThis.crypto?.subtle
		const pending = pendingCreates.get(key)
		const receipt = pendingProgressReceipt(latest, pending)
		if (compareBeforeWrite && original !== latest.version && !receipt) {
			if (current()) {
				conflict.value = latest
				message.value = taskSaveFailureMessage({status: 409})
			}
			return
		}
		const outstanding = sharedOutstanding(latestHistory)
		if (!outstanding.id && outstanding.items.length > 0) await changeOutstanding(taskId, items => items, headers)
		const body = await persistProgressImages(prepared, taskId, applyUploaded)
		const absorbedIds = [...new Set([...submittedIds, ...latestSelected.mergedIds, previousId, latestSelected.id].filter((id): id is number => !!id))]
		const absorbedTeamIds = [...new Set([...submittedTeamIds, ...latestSelected.mergedTeamIds, previousTeamId, latestSelected.teamId].filter(Boolean))]
		const numericAttribute = absorbedIds.length ? ` data-tasktrace-merged="${absorbedIds.join(',')}"` : ''
		const teamAttribute = absorbedTeamIds.length ? ` data-tasktrace-team-merged="${absorbedTeamIds.join(',')}"` : ''
		const commentId = appendRevision ? undefined : previousId
		const write = prepareProgressWrite(pending, receipt, {
			taskId, day, author,
			heading: `<h3${numericAttribute}${teamAttribute}>每日进展 · ${day}</h3>`,
			content: body + serializeProgressReferences(submittedReferences),
			headers: await commentWriteHeaders(headers, appendRevision ? latest.source : original),
			local: isLocalBuild && !appendRevision,
			updateId: commentId ? previousTeamId : undefined,
		})
		if (!commentId) pendingCreates.set(key, write)
		const saved = write.receipt ?? await saveProgressComment(taskId, write.comment, commentId, write.headers)
		pendingCreates.delete(key)
		if (!current()) return
		if (editorContentSignature(progress.value) === visibleSignature) progress.value = body
		originalVersion = saved.comment || write.comment
		conflict.value = null
		autoCommentId.value = saved.id
		autoTeamId.value = write.id
		mergedIds.value = []
		mergedTeamIds.value = []
		lastSaved.value = JSON.stringify([day, editorContentSignature(body), submittedReferences])
		++historyRefreshVersion
		const dirty = snapshot() !== lastSaved.value
		const synchronized = appliedRefreshVersion !== historyAtStart
		if (!synchronized) {
			referenceHistory.value = [...latestHistory.filter(note => note.id !== saved.id), {...saved, comment: originalVersion}]
		} else {
			// An intervening read that saw the new id already includes our write,
			// possibly with a later correction or archive. Otherwise it could
			// predate the write or follow a deletion. Resolve that with a fresh read.
			verifyHistory = !!commentId || !referenceHistory.value.some(note => note.id === saved.id)
		}
		deferredEditorRefresh = synchronized && !verifyHistory && dirty
		if (dirty) {
			stash()
			rememberCurrentDraft()
		} else {
			drafts.delete(key)
			cachedSnapshots.delete(key)
			forgetRememberedTaskTraceDraft('progress', taskId, day)
			void deleteTaskTraceDraft('progress', taskId, day).catch(() => {})
			try {
				localStorage.removeItem(`tasktrace-progress-draft-${taskId}`)
				localStorage.removeItem(`tasktrace-day-draft-${taskId}-${day}`)
			} catch { /* Remove legacy browser drafts. */ }
		}
		message.value = dirty ? '提交的进展已正式保存；仍有新修改尚未保存。' : '当天进展已正式保存，可继续修改。'
		if (synchronized && !verifyHistory && !dirty && !importingMedia.value) applySynchronizedProgress()
		emit('saved')
	} catch (cause) {
		if (current()) message.value = taskSaveFailureMessage(cause)
		if (current() && (taskSaveStatus(cause) === 409 || (previousId && taskSaveStatus(cause) === 404))) {
			try {
				const history = await readTaskHistory(taskId, {fresh: true})
				if (current()) conflict.value = progressBase(history, day, author)
			} catch { /* Keep the failed write and the user's draft visible. */ }
		}
	} finally {
		saving.value = false
		if (verifyHistory && current()) void refreshHistory(true)
	}
}

defineExpose({switchDate, refreshHistory})
useAutoSave(async () => {
	if (!restoring.value && !saving.value && !sharedBusy.value) await cacheChangedDrafts()
})
onMounted(() => window.addEventListener('beforeunload', handleBeforeUnload))
onBeforeUnmount(() => {
	++version
	++historyRefreshVersion
	stash()
	if (autoSaveSettings.enabled) void cacheChangedDrafts().catch(() => {})
	window.removeEventListener('beforeunload', handleBeforeUnload)
})
</script>

<style scoped lang="scss">
.daily-progress {
	display: grid;
	gap: .65rem;
	margin-block-end: 1.5rem;
	padding-block-end: 1.5rem;
	border-block-end: 1px solid var(--grey-200);

	input { max-inline-size: 12rem; }
	label { font-weight: 600; }
}

.daily-progress__heading-row {
	display: flex;
	align-items: start;
	justify-content: space-between;
	flex-wrap: wrap;
	gap: .65rem;

	p {
		margin: .2rem 0 0;
		color: var(--grey-600);
		font-size: .8125rem;
	}
}

.daily-progress__editor {
	min-inline-size: 0;
}

.daily-progress-editors {
	display: grid;
	gap: .65rem;
	min-inline-size: 0;
}

.progress-image-count,
.reference-hint {
	margin: 0;
	color: var(--grey-600);
	font-size: .875rem;
}

.member-progress-list {
	display: grid;
	gap: .75rem;

	h4 { margin: .25rem 0 0; }
}

.reference-heading {
	display: flex;
	flex-wrap: wrap;
	align-items: center;
	gap: .65rem;
	font-size: .875rem;
}

.reference-picker label {
	display: block;
	margin-block-end: .5rem;
}

.progress-references {
	display: grid;
	gap: .75rem;
	min-inline-size: 0;
}

.progress-reference {
	border-inline-start: 3px solid var(--grey-300);
	padding: .5rem .75rem;
	background: var(--grey-50);
}

.reference-toggle {
	justify-self: start;
	border: 0;
	padding: 0;
	background: transparent;
	color: var(--primary);
	font: inherit;
	cursor: pointer;
	text-decoration: underline;
	text-underline-offset: .15em;
}

.reference-table-wrap {
	max-block-size: min(55vh, 30rem);
	overflow: auto;
	border: 1px solid var(--grey-200);
	border-radius: $radius;
}

.reference-table {
	inline-size: 100%;
	border-collapse: collapse;
	background: var(--white);
	color: var(--text);

	th,
	td {
		padding: .65rem;
		border-block-end: 1px solid var(--grey-200);
		text-align: start;
		vertical-align: top;
	}

	thead th {
		position: sticky;
		inset-block-start: 0;
		z-index: 1;
		background: var(--grey-50);
	}

	tbody tr:last-child > * { border-block-end: 0; }
	tbody th { white-space: nowrap; }

	input {
		inline-size: 1rem;
		block-size: 1rem;
	}
}

.reference-dialog {
	inline-size: min(60rem, calc(100vw - 3rem));
	max-block-size: calc(100vh - 4rem);
	padding: 1.25rem;
	border-radius: $radius;
	background: var(--white);
	color: var(--text);
	overflow: auto;

	h2 {
		margin-block: 0 .5rem;
		color: var(--text-strong);
	}
}

.reference-dialog__actions {
	display: flex;
	justify-content: flex-end;
	gap: .65rem;
	margin-block-start: 1rem;
}

.daily-progress-actions {
	display: flex;
	align-items: center;
	flex-wrap: wrap;
	gap: .75rem;

	span { font-size: .875rem; }
}
</style>
