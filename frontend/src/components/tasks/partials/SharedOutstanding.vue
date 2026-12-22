<template>
	<section
		class="shared-outstanding"
		aria-label="共享遗留事项"
		@paste="pasteImages"
		@keydown.ctrl.enter.stop.prevent="save"
	>
		<h4>遗留事项（所有日期共享）</h4>
		<p
			v-if="loading"
			role="status"
		>
			正在读取…
		</p>
		<p
			v-if="!loading && !visibleItems.length"
			class="outstanding-empty"
		>
			{{ completedItems.length ? '暂无未完成遗留事项' : '暂无遗留事项' }}
		</p>
		<ol
			v-if="visibleItems.length"
			class="outstanding-list"
		>
			<li
				v-for="entry in visibleItems"
				:key="entry.item.id"
				:value="entry.number"
				:class="{'is-completed': entry.item.done}"
			>
				<div class="outstanding-content">
					<input
						type="checkbox"
						:checked="entry.item.done"
						:disabled="blocked"
						:aria-label="`${entry.item.done ? '恢复' : '完成'}第 ${entry.number} 条遗留事项`"
						@change="toggleDone(entry.item, eventChecked($event))"
					>
					<div class="outstanding-body">
						<span class="outstanding-priority">
							<select
								v-if="isLocalBuild"
								:value="entry.item.priority ?? TASKTRACE_DEFAULT_PRIORITY"
								:disabled="personalPriorityBlocked"
								:aria-label="`第 ${entry.number} 条遗留事项的个人优先级`"
								title="个人优先级，仅影响本机"
								@change="setItemPriority(entry.item, $event)"
							>
								<option
									v-for="value in 10"
									:key="value - 1"
									:value="value - 1"
								>P{{ value - 1 }}</option>
							</select>
							<template v-else>P{{ entry.item.priority ?? TASKTRACE_DEFAULT_PRIORITY }}</template>
							· {{ effectiveCompletion(entry.item.completion, entry.item.done) }}%
						</span>
						<div class="outstanding-item-text">
							<ReadonlyRichText :html="outstandingDisplayHtml(entry.item)" />
							<OutstandingNote :html="entry.item.note" />
						</div>
					</div>
				</div>
				<div class="outstanding-actions">
					<ReminderDetail
						:key="outstandingScheduleKey(entry.item)"
						:model-value="itemReminder(entry.item)"
						:default-relative-to="null"
						:disabled="blocked"
						@update:open="trackReminder(entry.item, $event)"
						@update:modelValue="setItemReminder(entry.item, $event)"
					/>
					<button
						v-if="entry.item.reminderAt"
						class="button is-small"
						type="button"
						:disabled="blocked"
						@click="setItemReminder(entry.item, undefined)"
					>
						移除提醒
					</button>
					<label>填写完成度
						<select
							:value="manualCompletion(entry.item.completion)"
							:disabled="blocked"
							:aria-label="`第 ${entry.number} 条遗留事项的填写完成度`"
							title="勾选完成时显示 100%，取消勾选后恢复填写值"
							@change="setCompletion(entry.item, Number(($event.target as HTMLSelectElement).value))"
						>
							<option
								v-for="value in COMPLETION_OPTIONS"
								:key="value"
								:value="value"
							>{{ value }}%</option>
						</select>
					</label>
					<button
						type="button"
						class="button is-small"
						:disabled="blocked"
						@click="selectItem(entry.item.id)"
					>
						{{ activeId === entry.item.id ? '正在编辑' : '编辑' }}
					</button>
					<button
						type="button"
						class="button is-small"
						:aria-label="`移除第 ${entry.number} 条遗留事项`"
						:disabled="blocked"
						@click="remove(entry.item.id)"
					>
						移除
					</button>
				</div>
			</li>
		</ol>
		<button
			v-if="completedItems.length"
			type="button"
			class="completed-toggle"
			:aria-expanded="showCompleted"
			@click="showCompleted = !showCompleted"
		>
			{{ showCompleted ? '隐藏已完成的遗留事项' : `显示已完成的遗留事项（${completedItems.length}）` }}
		</button>
		<ol
			v-if="showCompleted && completedItems.length"
			class="outstanding-list completed-list"
		>
			<li
				v-for="entry in completedItems"
				:key="entry.item.id"
				:value="entry.number"
				class="is-completed"
			>
				<div class="outstanding-content">
					<input
						type="checkbox"
						checked
						:disabled="blocked"
						:aria-label="`恢复第 ${entry.number} 条遗留事项`"
						@change="toggleDone(entry.item, false)"
					>
					<div class="outstanding-body">
						<span class="outstanding-priority">
							<select
								v-if="isLocalBuild"
								:value="entry.item.priority ?? TASKTRACE_DEFAULT_PRIORITY"
								:disabled="personalPriorityBlocked"
								:aria-label="`第 ${entry.number} 条遗留事项的个人优先级`"
								title="个人优先级，仅影响本机"
								@change="setItemPriority(entry.item, $event)"
							>
								<option
									v-for="value in 10"
									:key="value - 1"
									:value="value - 1"
								>P{{ value - 1 }}</option>
							</select>
							<template v-else>P{{ entry.item.priority ?? TASKTRACE_DEFAULT_PRIORITY }}</template>
							· {{ effectiveCompletion(entry.item.completion, entry.item.done) }}%
						</span>
						<div class="outstanding-item-text">
							<ReadonlyRichText :html="outstandingDisplayHtml(entry.item)" />
							<OutstandingNote :html="entry.item.note" />
						</div>
					</div>
				</div>
				<div class="outstanding-actions">
					<ReminderDetail
						:key="outstandingScheduleKey(entry.item)"
						:model-value="itemReminder(entry.item)"
						:default-relative-to="null"
						:disabled="blocked"
						@update:open="trackReminder(entry.item, $event)"
						@update:modelValue="setItemReminder(entry.item, $event)"
					/>
					<button
						v-if="entry.item.reminderAt"
						class="button is-small"
						type="button"
						:disabled="blocked"
						@click="setItemReminder(entry.item, undefined)"
					>
						移除提醒
					</button>
					<label>填写完成度
						<select
							:value="manualCompletion(entry.item.completion)"
							:disabled="blocked"
							:aria-label="`第 ${entry.number} 条遗留事项的填写完成度`"
							title="勾选完成时显示 100%，取消勾选后恢复填写值"
							@change="setCompletion(entry.item, Number(($event.target as HTMLSelectElement).value))"
						>
							<option
								v-for="value in COMPLETION_OPTIONS"
								:key="value"
								:value="value"
							>{{ value }}%</option>
						</select>
					</label>
					<button
						type="button"
						class="button is-small"
						:disabled="blocked"
						@click="selectItem(entry.item.id)"
					>
						编辑
					</button>
					<button
						type="button"
						class="button is-small"
						:disabled="blocked"
						:aria-label="`移除第 ${entry.number} 条遗留事项`"
						@click="remove(entry.item.id)"
					>
						移除
					</button>
				</div>
			</li>
		</ol>
		<button
			v-if="!showComposer"
			type="button"
			class="button outstanding-add-button"
			:disabled="blocked"
			@click="selectItem('')"
		>
			新增遗留事项
		</button>
		<div
			v-if="showComposer"
			class="outstanding-composer"
			:aria-busy="busy"
		>
			<div
				v-if="activeId && activeIndex >= 0 && needsReview(draft)"
				role="alert"
			>
				这份旧草稿缺少编辑前的记录。请对照上方清单核对修改，或另存为新遗留事项。
				<button
					type="button"
					class="button is-small"
					:disabled="blocked"
					@click="draft.unverified = undefined"
				>
					已核对，允许保存
				</button>
			</div>
			<div class="outstanding-composer-header">
				<label :for="`outstanding-text-${taskId}`">{{ activeId ? activeIndex >= 0 ? `编辑第 ${activeIndex + 1} 条遗留事项` : '原遗留事项已移除或移动' : '新增遗留事项' }}</label>
				<select
					:id="`outstanding-priority-${taskId}`"
					v-model.number="draft.priority"
					class="select outstanding-priority-select"
					aria-label="遗留事项优先级（0 最高，9 最低）"
					title="优先级（0 最高，9 最低）"
					:disabled="blocked"
				>
					<option
						v-for="value in 10"
						:key="value - 1"
						:value="value - 1"
					>
						P{{ value - 1 }}
					</option>
				</select>
				<button
					type="button"
					class="button is-primary is-small"
					:disabled="blocked || !canSave"
					@click="save"
				>
					{{ busy ? '正在保存…' : activeId ? '保存修改' : '添加遗留事项' }}
				</button>
			</div>
			<div
				v-if="activeId"
				class="outstanding-actions"
			>
				<button
					v-if="activeId && (activeIndex < 0 || needsReview(draft)) && !loading"
					type="button"
					class="button is-small"
					:disabled="blocked"
					@click="recoverDraft"
				>
					另存为新遗留事项
				</button>
				<button
					type="button"
					class="button is-small"
					:disabled="blocked"
					@click="selectItem('')"
				>
					返回新增事项
				</button>
			</div>
			<textarea
				:id="`outstanding-text-${taskId}`"
				ref="textInput"
				v-model="draft.text"
				class="textarea"
				rows="2"
				:placeholder="activeId ? '修改遗留事项内容，也可以添加或移除图片' : '输入一条遗留事项，也可以只添加图片'"
				:aria-describedby="`outstanding-hint-${taskId}`"
				:disabled="blocked"
			/>
			<p
				:id="`outstanding-hint-${taskId}`"
				class="outstanding-hint"
			>
				可按 Ctrl+V 粘贴图片；保存后所有日期共享。
			</p>
			<div
				v-if="draft.images.length"
				class="outstanding-images"
			>
				<figure
					v-for="(picture, index) in draft.images"
					:key="picture.source || picture.preview || picture.attachmentId"
				>
					<a
						v-if="picture.preview"
						:href="picture.preview"
						target="_blank"
						rel="noopener noreferrer"
						:aria-label="`查看遗留事项图片 ${index + 1} 大图`"
					><img
						:src="picture.preview"
						:alt="`遗留事项图片 ${index + 1}`"
					></a>
					<span v-else>图片 {{ index + 1 }} 暂时无法预览，已保留原图引用。</span>
					<button
						type="button"
						class="button is-small"
						:disabled="blocked"
						@click="removeImage(index)"
					>
						移除图片 {{ index + 1 }}
					</button>
				</figure>
			</div>
			<button
				type="button"
				class="button is-small outstanding-note-toggle"
				:aria-expanded="noteExpanded"
				:aria-controls="`outstanding-note-panel-${taskId}`"
				:disabled="blocked"
				@click="noteExpanded = !noteExpanded"
			>
				{{ noteExpanded ? '收起遗留事项备注' : isEditorContentEmpty(draft.note) ? '添加遗留事项备注' : '查看/编辑遗留事项备注' }}
			</button>
			<div
				v-if="noteExpanded"
				:id="`outstanding-note-panel-${taskId}`"
				class="outstanding-note-editor"
			>
				<label :for="`outstanding-note-${taskId}`">遗留事项备注</label>
				<p>备注不会出现在悬浮窗事项列表中。可直接粘贴图片，图片会嵌入备注正文。</p>
				<div :id="`outstanding-note-${taskId}`">
					<Editor
						v-model="draft.note"
						:always-editing="true"
						:allow-base64-images="true"
						:is-edit-enabled="!blocked"
						:upload-callback="stageProgressImages"
						placeholder="补充背景、处理说明或截图…"
						@save="save"
						@uploading="noteUploading = $event"
					/>
				</div>
				<p class="outstanding-hint">
					备注内有 {{ noteImageCount }} 张图片。自动保存只缓存到 .cache，点击保存后才会正式提交。
				</p>
			</div>
		</div>
		<p
			v-if="message"
			aria-live="polite"
		>
			{{ message }}
		</p>
		<p
			v-if="error"
			role="alert"
		>
			{{ error }}
			<button
				type="button"
				class="button is-small"
				:disabled="blocked"
				@click="load"
			>
				重新读取
			</button>
		</p>
	</section>
</template>

<script setup lang="ts">
import {COMPLETION_OPTIONS, effectiveCompletion, manualCompletion} from '@/helpers/tasktraceCompletion'
import {computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch} from 'vue'
import {useTasktraceTaskChanges} from '@/composables/useTasktraceTaskChanges'
import {useTasktraceUndoGuard, undoInProgress, undoGroupHeaders} from '@/helpers/tasktraceUndo'
import {tasksRead, patchTasksRead, tasksPersonalPriorityUpdate} from '@/client/generated'
import {sharedOutstanding, readTaskHistory, changeOutstanding, invalidateTaskHistory, uncertainOutstandingResponse, verifyOutstandingWrite, matchesOutstandingAppend, sameOutstandingItem, outstandingScheduleKey, numberOutstandingItems, outstandingDisplayHtml, type OutstandingItem} from '@/helpers/sharedOutstanding'
import {fetchAttachmentBlobUrl} from '@/helpers/attachments'
import {sameInstant} from '@/helpers/time/outstandingTime'
import {autoSaveSettings, useAutoSave} from '@/helpers/autoSave'
import {dataUrlAsFile, deleteTaskTraceDraft, fileAsDataUrl, readTaskTraceDraft, writeTaskTraceDraft} from '@/helpers/tasktraceDraftCache'
import {attachmentImageKey, deduplicateHtmlImages} from '@/helpers/tasktraceImages'
import {persistOutstandingImage, type OutstandingImageDraft as ImageDraft} from '@/helpers/sharedOutstandingImages'
import {countProgressImages, persistProgressImages, stageProgressImages} from '@/helpers/progressEditorImages'
import {isEditorContentEmpty} from '@/helpers/editorContentEmpty'
import {taskSaveProblem, TaskSaveTimeoutError, withTaskSaveDeadline} from '@/helpers/taskSave'
import {editorContentSignature} from '@/helpers/editorContentSignature'
import {mergeOutstandingNote, mergeOutstandingPictures} from '@/helpers/mergeOutstandingNote'
import Editor from '@/components/input/AsyncEditor'
import ReminderDetail from './ReminderDetail.vue'
import TaskReminderModel from '@/models/taskReminder'
import type {ITaskReminder} from '@/modelTypes/ITaskReminder'
import ReadonlyRichText from './ReadonlyRichText.vue'
import OutstandingNote from './OutstandingNote.vue'
import {TASKTRACE_DEFAULT_PRIORITY} from '@/helpers/tasktracePriority'
import {isLocalBuild} from '@/helpers/tasktraceLocal'
import {getErrorText} from '@/message'


type DraftBase = {text: string, note: string, imageKeys: string[], priority: number}
type Draft = {text: string, note: string, images: ImageDraft[], itemId: string, priority: number, original: string, base: DraftBase, unverified?: string}
type CachedDraft = {text: string, note?: string, base?: DraftBase, images: Array<{attachmentId?: number, source?: string, data?: string, name?: string, type?: string, uploadId?: string}>, itemId: string, priority?: number}
const props = defineProps<{taskId: number, disabled?: boolean}>()
const emit = defineEmits<{saved: [], busy: [value: boolean]}>()

const items = ref<OutstandingItem[]>([])
const drafts = reactive(new Map<string, Draft>())
const retiredDrafts = new WeakSet<Draft>()
const activeId = ref('')
const showComposer = ref(false)
const noteExpanded = ref(false)
const textInput = ref<HTMLTextAreaElement>()
const busy = ref(false)
const noteUploading = ref(false)
watch(busy, value => emit('busy', value), {flush: 'sync'})
const loading = ref(false)
const error = ref('')
const message = ref('')
const showCompleted = ref(false)
const pendingCompletionIds = ref(new Set<string>())
const completionTimers = new Map<string, ReturnType<typeof setTimeout>>()
const cachedSignatures = new Map<string, string>()
const blocked = computed(() => props.disabled || busy.value || loading.value || noteUploading.value || undoInProgress.value)
const personalPriorityBlocked = computed(() => busy.value || loading.value || noteUploading.value || undoInProgress.value)
const activeIndex = computed(() => items.value.findIndex(item => item.id === activeId.value))
const numberedItems = computed(() => numberOutstandingItems(items.value))
const visibleItems = computed(() => numberedItems.value.filter(entry => !entry.item.done || pendingCompletionIds.value.has(entry.item.id)))
const completedItems = computed(() => numberedItems.value.filter(entry => entry.item.done && !pendingCompletionIds.value.has(entry.item.id)))
const draft = computed(() => {
	const key = `${props.taskId}:${activeId.value}`
	if (!drafts.has(key)) {
		const fresh = {text: '', note: '', images: [], itemId: crypto.randomUUID(), priority: TASKTRACE_DEFAULT_PRIORITY, original: '', base: emptyDraftBase()}
		fresh.original = draftSignature(fresh)
		drafts.set(key, fresh)
	}
	return drafts.get(key)!
})
const canSave = computed(() => !needsReview(draft.value) && (draft.value.images.length > 0 || !!draft.value.text.trim()))
const noteImageCount = computed(() => countProgressImages(draft.value.note))
let openReminder: OutstandingItem | undefined
let loadVersion = 0
let selectionVersion = 0
let mounted = true
let cacheTimer: ReturnType<typeof setTimeout> | undefined
useTasktraceUndoGuard(() => busy.value || [...drafts].some(([key, value]) => draftChanged(key, value)), '请先保存或清空遗留事项的输入和待保存图片。')

function hasUnsavedDrafts() {
	return [...drafts].some(([key, value]) => draftChanged(key, value))
}

function queueDraftCache() {
	if (!autoSaveSettings.enabled) return
	if (cacheTimer) clearTimeout(cacheTimer)
	cacheTimer = setTimeout(() => { void cacheChangedDrafts().catch(() => {}) }, 750)
}

function handleBeforeUnload(event: BeforeUnloadEvent) {
	if (!hasUnsavedDrafts()) return
	void cacheChangedDrafts().catch(() => {})
	event.preventDefault()
	event.returnValue = ''
}

async function load() {
	const taskId = props.taskId
	const version = ++loadVersion
	loading.value = true
	error.value = ''
	try {
		const history = await readTaskHistory(taskId)
		if (version === loadVersion && mounted) {
			const latestItems = sharedOutstanding(history).items
			for (const [key, value] of drafts) {
				if (!key.startsWith(`${taskId}:`) || key === `${taskId}:`) continue
				const item = latestItems.find(item => key === `${taskId}:${item.id}`)
				if (item) {
					const updated = await draftFromItem(item)
					if (version !== loadVersion || !mounted) return
					if (drafts.get(key) === value) refreshDraftFields(value, updated)
				} else if (!draftChanged(key, value)) {
					drafts.delete(key)
					if (key === `${taskId}:${activeId.value}`) showComposer.value = false
				}
			}
			if (openReminder) {
				const latest = latestItems.find(item => item.id === openReminder?.id)
				if (!latest || !sameSchedule(openReminder, latest)) {
					error.value = latest ? '这条遗留事项的提醒已在其他窗口修改，请核对最新提醒后再设置。' : '正在编辑提醒的遗留事项已被移动或删除。'
					openReminder = undefined
				}
			}
			items.value = latestItems
			if (showComposer.value && !drafts.has(`${taskId}:${activeId.value}`)) await restoreDraft(activeId.value)
		}
	} catch {
		if (version === loadVersion && mounted) error.value = '读取失败，请重试。输入和待保存图片已保留。'
		return false
	} finally {
		if (version === loadVersion && mounted) loading.value = false
	}
}

useTasktraceTaskChanges(load, change => change.task_id === props.taskId, () => busy.value || loading.value || noteUploading.value)

async function selectItem(id: string) {
	error.value = ''
	message.value = ''
	const request = ++selectionVersion
	if (!drafts.has(`${props.taskId}:${id}`)) await restoreDraft(id)
	if (!mounted || request !== selectionVersion) return
	activeId.value = id
	showComposer.value = true
	noteExpanded.value = false
	await nextTick()
	textInput.value?.focus()
}

async function storedImage(source: string): Promise<ImageDraft> {
	// Keep the original reference independent of preview availability and the
	// current task. Older clients may have embedded or linked another task's image.
	const match = source.match(/\/tasks\/(\d+)\/attachments\/(\d+)(?:$|[?#])/)
	if (!match) return {source, preview: /^data:image\/(?:png|gif|jpe?g|webp);base64,/i.test(source) ? source : ''}
	const attachmentId = Number(match[2])
	const taskId = Number(match[1]) || props.taskId
	const preview = await fetchAttachmentBlobUrl({taskId, id: attachmentId}).catch(() => '')
	return {attachmentId, source, preview}
}

function itemDraftBase(item: OutstandingItem, state = outstandingItemState(item)): DraftBase {
	return {text: state.text, note: item.note || '', imageKeys: state.imageKeys, priority: item.priority ?? TASKTRACE_DEFAULT_PRIORITY}
}

async function draftFromItem(item: OutstandingItem): Promise<Draft> {
	const state = outstandingItemState(item)
	const images = await Promise.all(state.imageSources.map(storedImage))
	const result = {text: state.text, note: item.note || '', images, itemId: item.id, priority: item.priority ?? TASKTRACE_DEFAULT_PRIORITY, original: '', base: itemDraftBase(item, state)}
	result.original = draftSignature(result)
	return result
}

function cacheKey(id: string) { return id || 'new' }

async function restoreDraft(id: string) {
	const taskId = props.taskId, request = selectionVersion
	const current = () => mounted && request === selectionVersion && taskId === props.taskId
	const key = `${props.taskId}:${id}`
	const item = id ? items.value.find(candidate => candidate.id === id) : undefined
	const latest = item ? await draftFromItem(item) : {text: '', note: '', images: [], itemId: crypto.randomUUID(), priority: TASKTRACE_DEFAULT_PRIORITY, original: '', base: emptyDraftBase()}
	const base: Draft = {...latest, original: draftSignature(latest)}
	try {
		if (!current()) return
		const cached = await readTaskTraceDraft<CachedDraft>('outstanding', taskId, cacheKey(id))
		if (!current()) return
		if (cached) {
			const pictures: ImageDraft[] = []
			for (const picture of cached.images || []) {
				if (picture.source || picture.attachmentId) pictures.push(await storedImage(picture.source || `/api/v1/tasks/${taskId}/attachments/${picture.attachmentId}`))
				else if (picture.data) {
					const file = await dataUrlAsFile(picture.data, picture.name, picture.type)
					pictures.push({file, preview: URL.createObjectURL(file), uploadId: picture.uploadId, checkUpload: !!picture.uploadId})
				}
			}
			if (!current()) {
				for (const picture of pictures) if (picture.file) URL.revokeObjectURL(picture.preview)
				return
			}
			base.text = typeof cached.text === 'string' ? cached.text : base.text
			base.note = typeof cached.note === 'string' ? cached.note : base.note
			base.images = pictures
			base.itemId = cached.itemId || base.itemId
			base.priority = Math.max(0, Math.min(9, Number.isFinite(cached.priority) ? Number(cached.priority) : base.priority))
			cachedSignatures.set(key, draftSignature(base))
			if (item && cached.base && Array.isArray(cached.base.imageKeys)) {
				// Older caches used just the attachment number for local images.
				base.base = {...cached.base, imageKeys: cached.base.imageKeys.map(key => /^\d+$/.test(key) ? `${taskId}:${key}` : key)}
				refreshDraftFields(base, latest)
			} else if (item) {
				base.unverified = draftSignature(base)
			}
			if (!id && !draftHasContent(base)) {
				base.priority = TASKTRACE_DEFAULT_PRIORITY
				base.itemId = crypto.randomUUID()
				base.original = draftSignature(base)
				cachedSignatures.delete(key)
				void deleteTaskTraceDraft('outstanding', props.taskId, cacheKey(id)).catch(() => {})
			} else if (draftSignature(base) !== base.original) {
				message.value = needsReview(base) ? '' : '已恢复 .cache 中的草稿，内容尚未保存；点击保存后才会正式提交。'
			}
		}
	} catch {
		if (!current()) return
		error.value = '草稿缓存读取失败，已载入正式保存的内容。'
	}
	drafts.set(key, base)
}

function draftSignature(value: Pick<Draft, 'text' | 'note' | 'images' | 'priority'>) {
	return JSON.stringify([value.text.replace(/\r\n?/g, '\n'), editorContentSignature(value.note), value.priority, value.images.map(pictureKey)])
}

// A legacy cache has no pre-edit snapshot. Never treat the latest team
// version as proof that these old values were intentional edits. A field
// explicitly changed after reopening no longer relies on that assumption.
function needsReview(value: Draft) {
	if (!value.unverified) return false
	const cached = JSON.parse(value.unverified) as unknown[]
	const original = JSON.parse(value.original) as unknown[]
	return (JSON.parse(draftSignature(value)) as unknown[]).some((field, i) =>
		JSON.stringify(field) === JSON.stringify(cached[i]) && JSON.stringify(field) !== JSON.stringify(original[i]))
}

function emptyDraftBase(): DraftBase {
	return {text: '', note: '', imageKeys: [], priority: TASKTRACE_DEFAULT_PRIORITY}
}

function pictureKey(image: ImageDraft) {
	return image.source ? attachmentImageKey(image.source) : image.preview
}

function outstandingImageSource(image: HTMLImageElement) {
	return image.getAttribute('data-tasktrace-src') || image.getAttribute('data-src') || image.getAttribute('src') || ''
}

// The image controls only remove or append. Surviving pictures keep their
// position and attributes, even when the title came from another editor.
function editOutstandingImages(html: string, images: string[]) {
	const doc = new DOMParser().parseFromString(html, 'text/html')
	const additions = new Set(images)
	for (const image of doc.body.querySelectorAll('img')) {
		if (additions.delete(outstandingImageSource(image))) continue
		const parent = image.parentElement
		image.remove()
		if (parent?.tagName === 'P' && !parent.childNodes.length) parent.remove()
	}
	return doc.body.innerHTML + [...additions].map(imageHtml).join('')
}

function outstandingItemState(item: OutstandingItem) {
	const doc = new DOMParser().parseFromString(deduplicateHtmlImages(item.html || ''), 'text/html')
	const imageSources = Array.from(doc.querySelectorAll('img'), outstandingImageSource)
	doc.querySelectorAll('img').forEach(image => image.remove())
	doc.querySelectorAll('br').forEach(line => line.replaceWith('\n'))
	const blocks = Array.from(doc.body.querySelectorAll('p, div, li')).map(block => block.textContent?.trim() || '').filter(Boolean)
	return {
		text: blocks.length ? blocks.join('\n') : doc.body.textContent?.trim() || '',
		imageSources,
		imageKeys: imageSources.map(attachmentImageKey),
	}
}

function sameValues(left: string[], right: string[]) {
	return left.length === right.length && left.every((value, index) => value === right[index])
}

// A write can succeed even if its reply is lost. Its exact combined result
// may no longer have an anchor in the original (e.g. rename the only line
// while a peer appends an image). Accept only that same draft and receipt.
const pendingNotes = new WeakMap<Draft, {base: string, mine: string, result: string}>()
function mergeDraftNote(value: Draft, mine: string, live: string, base = value.base.note) {
	const previous = pendingNotes.get(value)
	if (previous && previous.base === base && previous.mine === mine && previous.result === live) return live
	return mergeOutstandingNote(base, mine, live)
}

// Advance only untouched or already-converged fields. A disputed edit must
// still be compared to the version the writer actually started editing.
function refreshDraftFields(local: Draft, latest: Draft) {
	const baseline = {...latest.base}
	if (local.text === local.base.text || local.text === latest.text) local.text = latest.text
	else baseline.text = local.base.text
	if (local.priority === local.base.priority || local.priority === latest.priority) local.priority = latest.priority
	else baseline.priority = local.base.priority
	const note = editorContentSignature(local.note)
	if (note === editorContentSignature(local.base.note) || note === editorContentSignature(latest.note)) local.note = latest.note
	else {
		const merged = local.unverified ? undefined : mergeDraftNote(local, local.note, latest.note)
		if (merged === undefined) baseline.note = local.base.note
		else local.note = merged
	}
	const images = local.images.map(pictureKey)
	if (sameValues(images, local.base.imageKeys) || sameValues(images, latest.base.imageKeys)) {
		for (const image of local.images) if (image.file) URL.revokeObjectURL(image.preview)
		local.images = latest.images
	} else if (!sameValues(local.base.imageKeys, latest.base.imageKeys)) {
		const merged = local.unverified ? undefined : mergeOutstandingPictures(local.base.imageKeys, local.images, latest.images, pictureKey)
		if (merged) {
			const retained = new Set(merged)
			for (const image of local.images) if (image.file && !retained.has(image)) URL.revokeObjectURL(image.preview)
			local.images = merged
		} else baseline.imageKeys = local.base.imageKeys
	}
	local.base = baseline
	local.original = latest.original
}

function draftHasContent(value: Pick<Draft, 'text' | 'note' | 'images'>) {
	return !!value.text.trim() || value.images.length > 0 || !isEditorContentEmpty(value.note)
}

function draftChanged(key: string, value: Draft) {
	const itemId = key.slice(key.indexOf(':') + 1)
	if (!itemId && !draftHasContent(value)) return false
	return draftSignature(value) !== value.original
}

async function cacheDraft(key: string, value: Draft) {
	const taskId = Number(key.slice(0, key.indexOf(':')))
	const itemKey = cacheKey(key.slice(key.indexOf(':') + 1))
	if (retiredDrafts.has(value)) return
	const signature = draftSignature(value)
	if (!draftChanged(key, value)) {
		if (cachedSignatures.has(key)) {
			await deleteTaskTraceDraft('outstanding', taskId, itemKey)
			if (!draftChanged(key, value)) cachedSignatures.delete(key)
		}
		return
	}
	if (cachedSignatures.get(key) === signature) return
	const images = await Promise.all(value.images.map(async picture => picture.source || picture.attachmentId
		? {source: picture.source, attachmentId: picture.attachmentId}
		: {data: picture.file ? await fileAsDataUrl(picture.file) : picture.preview, name: picture.file?.name, type: picture.file?.type, uploadId: picture.uploadId}))
	if (retiredDrafts.has(value) || draftSignature(value) !== signature) return
	// Queue a later undo/delete behind the PUT even if its reply is pending.
	cachedSignatures.set(key, signature)
	try {
		await writeTaskTraceDraft('outstanding', taskId, itemKey, {text: value.text, note: value.note, images, itemId: value.itemId, priority: value.priority, base: needsReview(value) ? undefined : value.base})
	} catch (error) {
		if (cachedSignatures.get(key) === signature) {
			cachedSignatures.set(key, '')
			if (mounted && !retiredDrafts.has(value) && draftSignature(value) === signature && key === `${props.taskId}:${activeId.value}`) {
				message.value = taskSaveProblem(error).status === 412
					? '其他窗口已改动草稿，本次输入仍在当前窗口。请核对后再保存。'
					: '草稿缓存失败，输入仍在当前窗口。请在离开前保存。'
			}
		}
		throw error
	}
	if (!mounted || retiredDrafts.has(value) || draftSignature(value) !== signature) return
	if (key === `${props.taskId}:${activeId.value}`) message.value = '草稿已自动缓存到 .cache，内容尚未保存；点击保存后才会正式提交。'
}

async function cacheChangedDrafts() {
	// Unmount clears the live map synchronously. Start every draft write now,
	// including those after a pending image conversion or failed request.
	await Promise.all(Array.from(drafts, ([key, value]) => cacheDraft(key, value)))
}

function recoverDraft() {
	if (blocked.value || !activeId.value) return
	const key = `${props.taskId}:${activeId.value}`
	const recovered = draft.value
	// The team may have moved or tombstoned this ID. Save-as must never
	// address the original item or be interpreted as replaying an old edit.
	const newKey = `${props.taskId}:`
	const pending = drafts.get(newKey)
	if (pending) {
		pending.text = [pending.text, recovered.text].filter(Boolean).join('\n')
		pending.note = [pending.note, recovered.note].filter(Boolean).join('<hr>')
		pending.images.push(...recovered.images)
	} else {
		drafts.set(newKey, {
			...recovered,
			itemId: crypto.randomUUID(),
			original: draftSignature({text: '', note: '', images: [], priority: TASKTRACE_DEFAULT_PRIORITY}),
			base: emptyDraftBase(),
			unverified: undefined,
		})
	}
	retiredDrafts.add(recovered)
	drafts.delete(key)
	cachedSignatures.delete(key)
	void selectItem('')
}

function eventChecked(event: Event) {
	return (event.target as HTMLInputElement).checked
}

function addImages(files: File[]) {
	if (blocked.value) return
	const images = files.filter(file => file.type.startsWith('image/'))
	for (const file of images) draft.value.images.push({file, preview: URL.createObjectURL(file), uploadId: crypto.randomUUID()})
	message.value = images.length ? `已添加 ${images.length} 张图片，内容尚未保存；点击“${activeId.value ? '保存修改' : '添加遗留事项'}”正式保存。` : '请选择图片文件。'
}

function pasteImages(event: ClipboardEvent) {
	if (event.target instanceof Element && event.target.closest('.outstanding-note-editor')) return
	const files = Array.from(event.clipboardData?.items || [])
		.filter(item => item.kind === 'file' && item.type.startsWith('image/'))
		.map(item => item.getAsFile()).filter((file): file is File => !!file)
	if (!files.length) return
	event.preventDefault()
	event.stopPropagation()
	addImages(files)
}

function removeImage(index: number) {
	const [picture] = draft.value.images.splice(index, 1)
	if (picture?.file) URL.revokeObjectURL(picture.preview)
}

function clearDraft(key: string, keepCache = false) {
	const saved = drafts.get(key)
	if (saved && !keepCache) retiredDrafts.add(saved)
	saved?.images.filter(picture => picture.file).forEach(picture => URL.revokeObjectURL(picture.preview))
	drafts.delete(key)
	cachedSignatures.delete(key)
}

function clearCompletionTimer(id: string) {
	const timer = completionTimers.get(id)
	if (timer) clearTimeout(timer)
	completionTimers.delete(id)
	if (pendingCompletionIds.value.has(id)) {
		const pending = new Set(pendingCompletionIds.value)
		pending.delete(id)
		pendingCompletionIds.value = pending
	}
}

function delayCompletedItem(id: string) {
	clearCompletionTimer(id)
	pendingCompletionIds.value = new Set([...pendingCompletionIds.value, id])
	completionTimers.set(id, setTimeout(() => {
		completionTimers.delete(id)
		const pending = new Set(pendingCompletionIds.value)
		pending.delete(id)
		pendingCompletionIds.value = pending
	}, 5000))
}

function trackReminder(item: OutstandingItem, open: boolean) {
	if (open) openReminder = item
	else if (openReminder?.id === item.id) openReminder = undefined
}

function itemReminder(item: OutstandingItem) {
	return new TaskReminderModel({reminder: item.reminderAt, repeatRule: item.repeatRule})
}

function sameSchedule(a: OutstandingItem, b: OutstandingItem) {
	return outstandingScheduleKey(a) === outstandingScheduleKey(b)
}

class OutstandingActionConflict extends Error {
	constructor(public latest: OutstandingItem[], field: string) {
		super(`其他成员或窗口已修改这条遗留事项的${field}，已显示最新内容，请确认后再操作。`)
	}
}

function currentItem(items: OutstandingItem[], id: string) {
	const item = items.find(candidate => candidate.id === id)
	if (!item) throw new Error('这条遗留事项已被移动或删除。')
	return item
}

async function setItemReminder(item: OutstandingItem, reminder: ITaskReminder | undefined) {
	if (blocked.value) return
	const at = reminder?.reminder
	const reminderAt = at && item.reminderAt && at.getTime() === Date.parse(item.reminderAt) ? item.reminderAt : at?.toISOString()
	const desired = {...item, reminderAt, repeatRule: reminder?.repeatRule || undefined}
	if (sameSchedule(item, desired)) return
	const taskId = props.taskId
	busy.value = true
	error.value = ''
	message.value = ''
	try {
		// Old installations also stored a copy on the parent. Take its snapshot
		// before writing, but never remove it until the checklist edit succeeds.
		const previous = item.reminderAt
			? await withTaskSaveDeadline(signal => tasksRead({path: {task: taskId}, signal})).then(task => task.data.reminders || [], () => null)
			: []
		let submitted = false
		const result = await changeOutstanding(taskId, (existing, pendingWrite) => {
			const current = currentItem(existing, item.id)
			if (sameSchedule(current, desired)) {
				// A rejected version never owned this change. A lost reply still may have.
				submitted = pendingWrite
				return existing
			}
			if (!sameSchedule(current, item)) throw new OutstandingActionConflict(existing, '提醒')
			submitted = true
			return existing.map(candidate => candidate === current ? {...current, reminderAt: desired.reminderAt, repeatRule: desired.repeatRule} : candidate)
		})
		let cleanupFailed = false
		if (submitted && item.reminderAt && !result.some(other => other.id !== item.id && sameSchedule(other, item))) {
			if (!previous) cleanupFailed = true
			else {
				const index = previous.findIndex(value => !value.relative_to && !value.relative_period &&
					outstandingScheduleKey({reminderAt: value.reminder, repeatRule: value.repeat_rule}) === outstandingScheduleKey(item))
				if (index >= 0) {
					const reminders = previous.filter((_, i) => i !== index)
					try {
						await withTaskSaveDeadline(signal => patchTasksRead({path: {task: taskId}, signal, body: [
							{op: 'test', path: '/reminders', value: previous},
							{op: 'replace', path: '/reminders', value: reminders},
						]}))
					} catch { cleanupFailed = true }
				}
			}
		}
		if (taskId !== props.taskId || !mounted) return
		items.value = result
		if (cleanupFailed) error.value = '遗留事项提醒已保存，未能清理任务中的旧提醒，请检查任务提醒。'
		else message.value = '提醒已保存，并同步到悬浮窗。'
		emit('saved')
	} catch (cause) {
		if (taskId !== props.taskId || !mounted) return
		if (cause instanceof OutstandingActionConflict) items.value = cause.latest
		error.value = `提醒保存失败：${getErrorText(cause)}`
	} finally { busy.value = false }
}

async function setCompletion(item: OutstandingItem, value: number) {
	if (blocked.value || manualCompletion(item.completion) === value) return
	message.value = ''
	const taskId = props.taskId
	busy.value = true
	error.value = ''
	try {
		const result = await changeOutstanding(taskId, existing => {
			const current = currentItem(existing, item.id)
			if (manualCompletion(current.completion) === value) return existing
			if (manualCompletion(current.completion) !== manualCompletion(item.completion)) throw new OutstandingActionConflict(existing, '填写完成度')
			return existing.map(candidate => candidate === current ? {...current, completion: manualCompletion(value)} : candidate)
		})
		if (taskId !== props.taskId || !mounted) return
		items.value = result
		message.value = item.done ? '填写完成度已保存；当前已勾选完成，显示为 100%。' : '完成度已保存。'
		emit('saved')
	} catch (cause) {
		if (taskId !== props.taskId || !mounted) return
		if (cause instanceof OutstandingActionConflict) items.value = cause.latest
		error.value = `完成度保存失败：${getErrorText(cause)}`
	} finally { busy.value = false }
}

async function toggleDone(item: OutstandingItem, done: boolean) {
	if (blocked.value || item.done === done) return
	const taskId = props.taskId
	const previous = items.value
	const completedAt = done ? new Date().toISOString() : undefined
	items.value = items.value.map(candidate => candidate.id === item.id ? {...candidate, done, completedAt} : candidate)
	if (done) delayCompletedItem(item.id)
	else clearCompletionTimer(item.id)
	busy.value = true
	error.value = ''
	message.value = ''
	try {
		const result = await changeOutstanding(taskId, existing => {
			const current = currentItem(existing, item.id)
			if (!!current.done === done) return existing
			if (!done && !sameInstant(current.completedAt, item.completedAt)) throw new OutstandingActionConflict(existing, '完成状态')
			return existing.map(candidate => candidate === current ? {...current, done, completedAt} : candidate)
		})
		if (taskId !== props.taskId || !mounted) return
		items.value = result
		message.value = done ? '已标记完成，5 秒后移入已完成遗留事项。' : '已恢复为未完成遗留事项。'
		emit('saved')
	} catch (cause) {
		if (taskId !== props.taskId || !mounted) return
		items.value = cause instanceof OutstandingActionConflict ? cause.latest : previous
		clearCompletionTimer(item.id)
		error.value = `完成状态保存失败：${getErrorText(cause)}`
	} finally {
		busy.value = false
	}
}

function textHtml(value: string) {
	const paragraph = document.createElement('p')
	paragraph.textContent = value.trim()
	return value.trim() ? paragraph.outerHTML.replace(/\r?\n/g, '<br>') : ''
}

function imageHtml(source: string) {
	const paragraph = document.createElement('p')
	const image = document.createElement('img')
	image.setAttribute('src', source)
	image.alt = '遗留事项图片'
	paragraph.append(image)
	return paragraph.outerHTML
}

async function savePersonalPriority(taskId: number, outstandingId: string, priority: number) {
	try {
		const {data} = await withTaskSaveDeadline(signal => tasksPersonalPriorityUpdate({path: {task: taskId}, body: {outstanding_id: outstandingId, priority}, headers: undoGroupHeaders(), signal}))
		if (data?.priority !== priority || data.task_id !== taskId || data.outstanding_id !== outstandingId) {
			throw Object.assign(new Error('优先级保存回复不完整。'), {status: 502})
		}
		invalidateTaskHistory(taskId)
	} catch (cause) {
		await verifyOutstandingWrite(taskId, cause, result =>
			!!result.id && result.items.some(row => row.id === outstandingId && row.priority === priority))
	}
	return priority
}

async function setItemPriority(item: OutstandingItem, event: Event) {
	if (personalPriorityBlocked.value) return
	const selection = event.target as HTMLSelectElement
	const priority = Number(selection.value)
	const taskId = props.taskId
	busy.value = true
	error.value = ''
	try {
		const saved = await savePersonalPriority(taskId, item.id, priority)
		if (taskId !== props.taskId || !mounted) return
		items.value = items.value.map(candidate => candidate.id === item.id ? {...candidate, priority: saved} : candidate)
		const existingDraft = drafts.get(`${taskId}:${item.id}`)
		if (existingDraft) {
			existingDraft.priority = saved
			existingDraft.base.priority = saved
			const signature = JSON.parse(existingDraft.original)
			signature[2] = saved
			existingDraft.original = JSON.stringify(signature)
		}
		message.value = '个人优先级已保存，仅影响本机。'
		emit('saved')
	} catch (cause) {
		if (taskId !== props.taskId || !mounted) return
		selection.value = String(item.priority ?? TASKTRACE_DEFAULT_PRIORITY)
		error.value = `个人优先级保存失败：${getErrorText(cause)}`
	} finally { busy.value = false }
}

function onlyPriorityChanged(value: Draft) {
	const original = JSON.parse(value.original)
	const current = JSON.parse(draftSignature(value))
	if (original[2] === current[2]) return false
	original[2] = current[2]
	return JSON.stringify(original) === JSON.stringify(current)
}

function mergeItemEdit(current: OutstandingItem, value: Draft, savedNote: string, images: string[], pending?: OutstandingItem) {
	const base = pending ? itemDraftBase(pending) : value.base
	const latest = outstandingItemState(current)
	const textChanged = (pending ? value.text.trim() : value.text) !== base.text
	const noteChanged = editorContentSignature(savedNote) !== editorContentSignature(base.note)
	const priorityChanged = value.priority !== base.priority
	const currentPriority = current.priority ?? TASKTRACE_DEFAULT_PRIORITY
	if (textChanged && latest.text !== base.text && latest.text !== value.text) throw new Error('Outstanding edit conflict')
	if (priorityChanged && currentPriority !== base.priority && currentPriority !== value.priority) throw new Error('Outstanding edit conflict')

	const desiredKeys = images.map(attachmentImageKey)
	const imagesChanged = !sameValues(desiredKeys, base.imageKeys)
	// A matching ID alone is not a receipt. Previously submitted content
	// must still be present unless this retry explicitly changes that field.
	if (pending && ((!textChanged && base.text && latest.text !== base.text) ||
		(!noteChanged && base.note && editorContentSignature(current.note || '') !== editorContentSignature(base.note)) ||
		(!imagesChanged && base.imageKeys.some((key, i) => latest.imageKeys[i] !== key)))) {
		throw new Error('Outstanding edit conflict')
	}
	let mergedImages = imagesChanged ? images : latest.imageSources
	if (imagesChanged && !sameValues(latest.imageKeys, base.imageKeys) && !sameValues(latest.imageKeys, desiredKeys)) {
		const merged = mergeOutstandingPictures(base.imageKeys, images, latest.imageSources, attachmentImageKey)
		if (!merged) throw new Error('Outstanding edit conflict')
		mergedImages = merged
	}
	// Both edits can be valid on their own and still leave a blank row when
	// one editor removed the title and the other removed the last picture.
	const text = textChanged ? value.text : latest.text
	if (!text.trim() && !mergedImages.length) throw new Error('Outstanding empty conflict')
	const html = textChanged ? textHtml(text) + mergedImages.map(imageHtml).join('')
		: imagesChanged ? editOutstandingImages(current.html, mergedImages) : current.html

	let note = current.note || ''
	if (noteChanged) {
		const merged = mergeDraftNote(value, savedNote, note, base.note)
		if (merged === undefined) throw new Error('Outstanding edit conflict')
		if (merged !== savedNote && merged !== note) pendingNotes.set(value, {base: base.note, mine: savedNote, result: merged})
		note = merged
	}
	return {...current, html, note, priority: priorityChanged ? value.priority : currentPriority}
}

const pendingAdds = new WeakMap<Draft, OutstandingItem>()

async function save() {
	if (blocked.value || !canSave.value) return
	const taskId = props.taskId
	const targetId = activeId.value
	const key = `${taskId}:${targetId}`
	const savedDraft = draft.value
	let submittedAdd: OutstandingItem | undefined
	busy.value = true
	error.value = ''
	message.value = ''
	try {
		const unchanged = targetId && !draftChanged(key, savedDraft)
		if (unchanged || (isLocalBuild && targetId && onlyPriorityChanged(savedDraft))) {
			const priority = unchanged ? undefined : await savePersonalPriority(taskId, targetId, savedDraft.priority)
			clearDraft(key)
			void deleteTaskTraceDraft('outstanding', taskId, cacheKey(targetId)).catch(() => {})
			if (taskId !== props.taskId || !mounted) return
			activeId.value = ''
			showComposer.value = false
			if (priority === undefined) {
				message.value = '没有需要保存的修改。'
			} else {
				items.value = items.value.map(item => item.id === targetId ? {...item, priority} : item)
				message.value = '个人优先级已保存，仅影响本机。'
				emit('saved')
			}
			return
		}
		const noteChanged = !targetId || editorContentSignature(savedDraft.note) !== editorContentSignature(savedDraft.base.note)
		const savedNote = noteChanged ? await persistProgressImages(savedDraft.note, taskId, html => { savedDraft.note = html }) : savedDraft.note
		for (const picture of savedDraft.images) await persistOutstandingImage(taskId, picture)
		const images = savedDraft.images.map(picture => picture.source || (picture.attachmentId ? `/api/v1/tasks/${taskId}/attachments/${picture.attachmentId}` : picture.preview))
		const result = await changeOutstanding(taskId, (existing, pendingWrite) => {
			const current = existing.find(item => item.id === (targetId || savedDraft.itemId))
			if (targetId && !current) throw new Error('Outstanding item no longer exists')
			// After a lost create reply the row may already have been edited.
			// Rebase just the changes since that submission. An unrelated cached
			// draft with the same ID still requires an exact match.
			const pending = targetId ? undefined : pendingAdds.get(savedDraft) ?? (pendingWrite ? submittedAdd : undefined)
			if (!current || (!targetId && !pending)) {
				const html = textHtml(savedDraft.text) + images.map(imageHtml).join('')
				const added = {id: savedDraft.itemId, html, note: savedNote, done: false, priority: savedDraft.priority}
				if (current && matchesOutstandingAppend(current, added)) return existing
				if (current) throw new Error('Outstanding edit conflict')
				submittedAdd = added
				return [...existing, added]
			}
			const edited = mergeItemEdit(current, savedDraft, savedNote, images, pending)
			return existing.map(item => item === current ? edited : item)
		})
		// The content write already includes the local priority. A second
		// preference request could race team sync and report a saved item as failed.
		clearDraft(key)
		void deleteTaskTraceDraft('outstanding', taskId, cacheKey(targetId)).catch(() => {})
		if (taskId !== props.taskId || !mounted) return
		items.value = result
		activeId.value = ''
		showComposer.value = false
		message.value = targetId ? '遗留事项修改已保存。' : '遗留事项已保存。'
		emit('saved')
	} catch (cause) {
		if (taskId !== props.taskId || !mounted) return
		if (submittedAdd && uncertainOutstandingResponse(cause)) pendingAdds.set(savedDraft, submittedAdd)
		const {status, code, detail} = taskSaveProblem(cause)
		if (code === 5033 || code === 4036) {
			const retained = savedDraft.images.length || countProgressImages(savedDraft.note) ? '输入和图片已保留。' : '输入已保留。'
			error.value = (detail || '无法确认此遗留事项的写权限。') + ' ' + retained
			return
		}
		if (cause instanceof TaskSaveTimeoutError || cause instanceof SyntaxError) {
			error.value = (cause instanceof TaskSaveTimeoutError ? '等待服务响应超时。' : '服务返回的内容不完整。') + '暂时无法确认保存结果，输入和图片已保留，请重新读取后核对。'
			return
		}
		if (cause instanceof Error && cause.message === 'Outstanding empty conflict') {
			error.value = '其他窗口已移除这条事项的文字或图片，合并后正文会为空。输入已保留，请补充文字或图片后再保存。'
			return
		}
		error.value = status === 403
			? `当前协作读写权限不足：${getErrorText(cause)}。输入和图片已保留，所属人开放写权限后可直接再次保存。`
			: cause instanceof Error && cause.message === 'Outstanding item no longer exists'
				? '这条遗留事项已被移除或移动。输入和图片已保留，请重新读取。'
				: cause instanceof Error && cause.message === 'Outstanding edit conflict'
					? '这条遗留事项的同一内容已在其他窗口修改。输入和图片已保留，请重新读取后合并。'
					: status && status >= 500 && code !== 5032
						? `遗留事项保存结果尚未确认（服务错误 ${status}）。输入和图片已保留，请稍后重试；若持续失败，请查看程序数据目录 server.log 中同一时间的错误记录。`
						: `保存失败：${getErrorText(cause)}。输入和图片已保留，请重试。`
	} finally {
		busy.value = false
	}
}

async function remove(id: string) {
	if (blocked.value) return
	const taskId = props.taskId
	busy.value = true
	error.value = ''
	try {
		const selected = items.value.find(item => item.id === id)
		if (!selected) return
		const result = await changeOutstanding(taskId, existing => {
			const latest = existing.find(item => item.id === id)
			if (latest && !sameOutstandingItem(selected, latest)) throw new Error('这条遗留事项已被修改，请重新读取后确认是否移除。')
			return existing.filter(item => item.id !== id)
		})
		clearCompletionTimer(id)
		clearDraft(`${taskId}:${id}`)
		void deleteTaskTraceDraft('outstanding', taskId, cacheKey(id)).catch(() => {})
		if (taskId !== props.taskId || !mounted) return
		items.value = result
		if (activeId.value === id) {
			activeId.value = ''
			showComposer.value = false
		}
		emit('saved')
	} catch (cause) {
		if (taskId === props.taskId && mounted) error.value = `移除失败：${getErrorText(cause)}`
	} finally {
		busy.value = false
	}
}

watch(() => props.taskId, () => {
	openReminder = undefined
	++selectionVersion
	for (const id of completionTimers.keys()) clearCompletionTimer(id)
	activeId.value = ''
	showComposer.value = false
	items.value = []
	showCompleted.value = false
	message.value = ''
	void load()
}, {immediate: true})
watch(() => showComposer.value ? draft.value : undefined, value => {
	if (value && draftChanged(`${props.taskId}:${activeId.value}`, value)) {
		message.value = '内容尚未保存；自动保存只会缓存到 .cache，点击保存后才会正式提交。'
		queueDraftCache()
	}
}, {deep: true})
useAutoSave(cacheChangedDrafts)
onMounted(() => window.addEventListener('beforeunload', handleBeforeUnload))
onBeforeUnmount(() => {
	if (cacheTimer) clearTimeout(cacheTimer)
	if (autoSaveSettings.enabled) void cacheChangedDrafts().catch(() => {})
	window.removeEventListener('beforeunload', handleBeforeUnload)
	mounted = false
	emit('busy', false)
	++loadVersion
	for (const id of completionTimers.keys()) clearCompletionTimer(id)
	for (const key of drafts.keys()) clearDraft(key, true)
})
</script>

<style scoped lang="scss">
.shared-outstanding {
	display: grid;
	gap: .65rem;
	min-inline-size: 0;
}

.outstanding-list {
	margin: 0;
	padding-inline-start: 1.75rem;
	list-style: decimal;

	li { padding-block-end: .75rem; }
	li::marker { font-weight: 600; }

	.readonly-rich-text {
		display: inline-block;
		inline-size: 100%;
		vertical-align: top;
	}
}

.outstanding-content {
	display: grid;
	grid-template-columns: auto minmax(0, 1fr);
	align-items: start;
	gap: .55rem;

	input { margin-block-start: .3rem; }
}

.outstanding-body {
	display: flex;
	align-items: flex-start;
	gap: .45rem;
	min-inline-size: 0;

	.outstanding-item-text {
		flex: 1;
		min-inline-size: 0;
	}
}

.outstanding-priority {
	flex: 0 0 auto;
	color: var(--grey-600);
	font-size: .8rem;
	font-weight: 600;
	line-height: 1.6;
}

.outstanding-composer-header {
	display: flex;
	align-items: center;
	gap: .5rem;
	min-inline-size: 0;

	label {
		min-inline-size: 0;
		margin: 0;
	}

	.outstanding-priority-select {
		flex: 0 0 auto;
		inline-size: 4rem;
	}

	.button { flex: 0 0 auto; }
}

.is-completed .readonly-rich-text {
	color: var(--grey-600);
	text-decoration: line-through;
}

.completed-toggle {
	justify-self: start;
	border: 0;
	padding: 0;
	background: transparent;
	color: var(--grey-600);
	font-size: .875rem;
	cursor: pointer;
	text-decoration: underline;
	text-underline-offset: .15em;

	&:hover { color: var(--primary); }

	&:focus-visible {
		outline: 2px solid var(--primary);
		outline-offset: 2px;
	}
}

.completed-list { margin-block-start: -.2rem; }
.outstanding-empty {
	margin: 0;
	color: var(--grey-600);
}

.outstanding-composer {
	display: grid;
	gap: .65rem;

	label { font-weight: 600; }
}

.outstanding-note-editor {
	display: grid;
	gap: .4rem;
	padding-block-start: .25rem;

	p { margin: 0; }
}

.outstanding-note-toggle { justify-self: start; }

.outstanding-actions {
	display: flex;
	align-items: center;
	flex-wrap: wrap;
	gap: .5rem;
}

.outstanding-hint { font-size: .875rem; }

.outstanding-images {
	display: flex;
	flex-wrap: wrap;
	gap: .75rem;

	figure {
		display: grid;
		gap: .4rem;
		margin: 0;
	}

	img {
		inline-size: 9rem;
		max-inline-size: 100%;
		block-size: 6rem;
		object-fit: contain;
	}
}
</style>
