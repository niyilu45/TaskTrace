<template>
	<div
		:class="{'d-print-none': isEmpty}"
	>
		<h2 class="task-section-title">
			<span class="icon is-grey">
				<Icon icon="align-left" />
			</span>
			{{ $t('task.attributes.description') }}
			<CustomTransition name="fade">
				<span
					v-if="saveState === 'saving'"
					class="is-small is-inline-flex"
					aria-hidden="true"
				>
					<span class="loader is-inline-block mie-2" />
					{{ $t('misc.saving') }}
				</span>
				<span
					v-else-if="saveState === 'saved'"
					class="is-small has-text-success"
					aria-hidden="true"
				>
					<Icon icon="check" />
					{{ $t('misc.saved') }}
				</span>
			</CustomTransition>
		</h2>
		<!-- Outside the h2 so the heading keeps a stable accessible name -->
		<span
			class="is-sr-only"
			role="status"
			aria-live="polite"
		>{{ saveStateAnnouncement }}</span>
		<Editor
			:key="modelValue.id"
			v-model="description"
			class="tiptap__task-description"
			:is-edit-enabled="canWrite"
			:upload-callback="uploadCallback"
			:placeholder="$t('task.description.placeholder')"
			:show-save="true"
			:show-discard="true"
			:start-in-edit-when-empty="false"
			edit-shortcut="KeyE"
			:enable-discard-shortcut="true"
			:enable-mentions="true"
			:project-id="modelValue.projectId"
			:storage-key="descriptionStorageKey"
			@update:modelValue="markChanged"
			@save="save()"
			@discard="discard"
		/>
		<div
			v-if="conflict !== null || saveError"
			role="alert"
			class="notification is-warning is-light"
		>
			<template v-if="conflict !== null">
				<strong>描述已在其他地方修改。你的输入保留在上方，以下是最新描述。</strong>
				<p v-if="isEditorContentEmpty(conflict)">
					（描述已清空）
				</p>
				<Editor
					v-else
					:model-value="conflict"
					:is-edit-enabled="false"
					:start-in-edit-when-empty="false"
				/>
			</template>
			<p v-if="saveError">
				{{ saveError }}
			</p>
			<button
				type="button"
				class="button is-small"
				:disabled="saving"
				@click="discard()"
			>
				{{ conflict !== null ? '使用最新描述' : '取消修改' }}
			</button>
			<button
				v-if="canWrite"
				type="button"
				class="button is-small is-primary"
				:disabled="saving"
				@click="save(true)"
			>
				{{ conflict !== null ? '保存我的描述' : '重试' }}
			</button>
		</div>
	</div>
</template>

<script setup lang="ts">
import {ref, computed, watch, onBeforeUnmount} from 'vue'
import {useTasktraceUndoGuard, undoInProgress} from '@/helpers/tasktraceUndo'
import {useI18n} from 'vue-i18n'

import CustomTransition from '@/components/misc/CustomTransition.vue'
import Editor from '@/components/input/AsyncEditor'

import {clearEditorDraft, saveEditorDraft} from '@/helpers/editorDraftStorage'
import {saveTaskText} from '@/helpers/saveTaskText'
import {taskSaveFailureMessage} from '@/helpers/taskSave'
import { isEditorContentEmpty } from '@/helpers/editorContentEmpty'
import {editorContentSignature} from '@/helpers/editorContentSignature'
import { uploadFilesForEditor } from '@/helpers/attachments'
import type { ITask } from '@/modelTypes/ITask'

export type AttachmentUploadFunction = (file: File, onSuccess: (attachmentUrl: string) => void) => Promise<string>

const props = defineProps<{
	modelValue: ITask,
	attachmentUpload: AttachmentUploadFunction,
	canWrite: boolean,

}>()

const emit = defineEmits<{
	'update:modelValue': [value: Pick<ITask, 'description'>]
}>()

const description = ref('')
const baseline = ref('')
const saveError = ref('')
const conflict = ref<string | null>(null)
const hasChanges = ref(false)
let revision = 0

const saved = ref(false)
const saving = ref(false)
const uploading = ref(0)
useTasktraceUndoGuard(() => hasChanges.value || saving.value || uploading.value > 0, '请先保存或取消事项描述的修改。')

watch(() => props.modelValue.description, value => {
	if (!hasChanges.value && !saving.value) baseline.value = description.value = value
}, {immediate: true})
watch(() => props.modelValue.id, () => {
	revision++
	baseline.value = description.value = props.modelValue.description
	hasChanges.value = saving.value = saved.value = dwelling.value = false
	conflict.value = null
	saveError.value = ''
})

const {t} = useI18n({useScope: 'global'})

const savedTimeout = ref<ReturnType<typeof setTimeout> | null>(null)
const dwellTimeout = ref<ReturnType<typeof setTimeout> | null>(null)

// Saves resolve faster than "Saving…" can be read, and aria-live coalesces it away, so hold it a floor.
const MIN_SAVING_DWELL = 500
const dwelling = ref(false)

watch(saving, isSaving => {
	if (!isSaving) {
		return
	}

	dwelling.value = true
	if (dwellTimeout.value !== null) {
		clearTimeout(dwellTimeout.value)
	}
	dwellTimeout.value = setTimeout(() => {
		dwelling.value = false
	}, MIN_SAVING_DWELL)
})

const saveState = computed(() => {
	if (saving.value || dwelling.value) {
		return 'saving'
	}

	if (saved.value) {
		return 'saved'
	}

	return ''
})

// Runs from when "Saved!" reaches the screen, not from the response the floor may have delayed.
watch(saveState, state => {
	if (savedTimeout.value !== null) {
		clearTimeout(savedTimeout.value)
	}

	if (state !== 'saved') {
		return
	}

	savedTimeout.value = setTimeout(() => {
		saved.value = false
	}, 2000)
})

const saveStateAnnouncement = computed(() => {
	if (saveState.value === 'saving') {
		return t('misc.saving')
	}

	if (saveState.value === 'saved') {
		return t('misc.saved')
	}

	return ''
})

const descriptionStorageKey = computed(() => `task-description-${props.modelValue.id}`)

const isEmpty = computed(() => isEditorContentEmpty(description.value))

function markChanged() {
	hasChanges.value = conflict.value !== null || editorContentSignature(description.value) !== editorContentSignature(baseline.value)
	saved.value = false
}

function discard() {
	const latest = conflict.value ?? props.modelValue.description
	baseline.value = description.value = latest
	hasChanges.value = false
	saveError.value = ''
	conflict.value = null
	clearEditorDraft(descriptionStorageKey.value)
	if (latest !== props.modelValue.description) emit('update:modelValue', {description: latest})
}

onBeforeUnmount(() => {
	revision++
	if (savedTimeout.value !== null) {
		clearTimeout(savedTimeout.value)
	}
	if (dwellTimeout.value !== null) {
		clearTimeout(dwellTimeout.value)
	}
})

async function save(confirmed = false) {
	if (undoInProgress.value || !hasChanges.value || saving.value || !props.canWrite) return
	if (conflict.value !== null && !confirmed) {
		saveEditorDraft(descriptionStorageKey.value, description.value)
		return
	}

	const request = revision
	const submitted = description.value
	const original = conflict.value ?? baseline.value
	// The shared editor clears its draft as soon as it emits save.
	// Keep a copy until the conditional write is actually confirmed.
	saveEditorDraft(descriptionStorageKey.value, submitted)
	saved.value = false
	saving.value = true
	saveError.value = ''
	try {
		const result = await saveTaskText(props.modelValue, 'description', original, submitted)
		if (request !== revision) return
		if (result.conflict) {
			conflict.value = result.value
			return
		}
		conflict.value = null
		const editedAgain = description.value !== submitted
		// If typing continued during a merge, the draft never saw the other
		// writer's paragraphs. Compare it to what this editor actually submitted.
		baseline.value = editedAgain ? submitted : result.value
		hasChanges.value = editedAgain
		if (editedAgain) saveEditorDraft(descriptionStorageKey.value, description.value)
		else {
			description.value = result.value
			clearEditorDraft(descriptionStorageKey.value)
			saved.value = true
		}
		emit('update:modelValue', {description: result.value})
	} catch (cause) {
		if (request !== revision) return
		hasChanges.value = true
		saveError.value = taskSaveFailureMessage(cause)
	} finally {
		if (request === revision) saving.value = false
	}
}

async function uploadCallback(files: File[] | FileList): Promise<string[]> {
	uploading.value++
	try { return await uploadFilesForEditor(props.attachmentUpload, files) } finally { uploading.value-- }
}
</script>

<style lang="scss" scoped>
.tiptap__task-description {
	// The exact amount of pixels we need to make the description icon align with the buttons and the form inside the editor.
	// The icon is not exactly the same length on all sides so we need to hack our way around it.
	margin-inline-start: 4px;
}
</style>
