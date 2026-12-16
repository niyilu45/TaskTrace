<template>
	<div class="heading">
		<div class="tw:flex tw:items-center md:tw:items-stretch tw:flex-col tw:gap-1 task-properties">
			<div class="tw:flex tw:items-center tw:gap-2">
				<ColorBubble
					v-if="task.hexColor !== ''"
					:color="getHexColor(task.hexColor)"
				/>
				<BaseButton @click="copyUrl">
					<span class="title task-id">
						{{ textIdentifier }}
					</span>
				</BaseButton>
			</div>
			<Done
				:is-done="task.done"
			/>
			<BaseButton
				v-if="hasClose"
				:aria-label="$t('task.detail.closeTaskDetail')"
				class="close d-print-none"
				@click="$emit('close')"
			>
				<Icon icon="times" />
			</BaseButton>
		</div>
		<h1
			:key="task.id"
			ref="titleElement"
			class="title input"
			:class="{'disabled': !canWrite}"
			:contenteditable="canWrite && !saving ? true : undefined"
			:tabindex="canWrite ? 0 : undefined"
			:aria-label="canWrite ? $t('task.attributes.title') : undefined"
			:spellcheck="false"
			@input="handleTitleInput"
			@blur="save()"
			@keydown.enter.prevent.stop="!$event.isComposing && ($event.target as HTMLInputElement).blur()"
			@keydown.esc.prevent.stop="!$event.isComposing && cancel()"
		>
			{{ baseline }}
		</h1>
		<CustomTransition name="fade">
			<span
				v-if="saving"
				class="is-inline-flex is-align-items-center"
			>
				<span class="loader is-inline-block mie-2" />
				{{ $t('misc.saving') }}
			</span>
			<span
				v-else-if="showSavedMessage"
				class="has-text-success is-inline-flex is-align-content-center"
			>
				<Icon
					icon="check"
					class="mie-2"
				/>
				{{ $t('misc.saved') }}
			</span>
		</CustomTransition>
		<div
			v-if="conflict !== null || saveError"
			role="alert"
			class="notification is-warning is-light title-notice"
		>
			<p v-if="conflict !== null">
				任务名称已在其他地方修改。最新名称为「{{ conflict }}」。
			</p>
			<p v-if="saveError">
				{{ saveError }}
			</p>
			<button
				type="button"
				class="button is-small"
				:disabled="saving"
				@click="cancel()"
			>
				{{ conflict !== null ? '使用最新名称' : '取消修改' }}
			</button>
			<button
				v-if="canWrite"
				type="button"
				class="button is-small is-primary"
				:disabled="saving"
				@click="save(true)"
			>
				{{ conflict !== null ? '保存我的名称' : '重试' }}
			</button>
		</div>
	</div>
</template>

<script setup lang="ts">
import {ref, computed, onMounted, onBeforeUnmount, watch} from 'vue'
import {useRouter} from 'vue-router'
import {useI18n} from 'vue-i18n'

import {error} from '@/message'
import BaseButton from '@/components/base/BaseButton.vue'
import CustomTransition from '@/components/misc/CustomTransition.vue'
import ColorBubble from '@/components/misc/ColorBubble.vue'
import Done from '@/components/misc/Done.vue'

import {useCopyToClipboard} from '@/composables/useCopyToClipboard'
import {useTasktraceUndoGuard} from '@/helpers/tasktraceUndo'
import {saveTaskText} from '@/helpers/saveTaskText'
import {taskSaveFailureMessage} from '@/helpers/taskSave'

import type {ITask} from '@/modelTypes/ITask'
import {getHexColor, getTaskIdentifier} from '@/models/task'

const props = defineProps<{
	task: ITask,
	canWrite: boolean,
	hasClose: boolean,
}>()

const emit = defineEmits<{
	'update:task': [task: Pick<ITask, 'title'>],
	'close': [],
}>()

const router = useRouter()
const copy = useCopyToClipboard()
const {t} = useI18n({useScope: 'global'})

async function copyUrl() {
	const route = router.resolve({name: 'task.detail', query: {taskId: props.task.id}})
	const absoluteURL = new URL(route.href, window.location.href).href

	await copy(absoluteURL)
}

const textIdentifier = computed(() => getTaskIdentifier(props.task))

const titleElement = ref<HTMLElement>()
const baseline = ref('')
const conflict = ref<string | null>(null)
const saveError = ref('')
let revision = 0
let savedTimer: ReturnType<typeof setTimeout> | undefined
const saving = ref(false)

const showSavedMessage = ref(false)

// Track if title has unsaved changes
const titleHasChanges = ref(false)
useTasktraceUndoGuard(() => titleHasChanges.value || saving.value, '请先保存或取消任务名称的修改。')

function handleBeforeUnload(e: BeforeUnloadEvent) {
	if (titleHasChanges.value) {
		e.preventDefault()
		// Modern browsers ignore custom messages but this is still required
		e.returnValue = ''
		return ''
	}
}

onMounted(() => {
	window.addEventListener('beforeunload', handleBeforeUnload)
})

onBeforeUnmount(() => {
	revision++
	clearTimeout(savedTimer)
	window.removeEventListener('beforeunload', handleBeforeUnload)
})

watch(() => props.task.id, () => {
	revision++
	saving.value = false
	setTitle(props.task.title)
})
watch(() => props.task.title, title => {
	if (!titleHasChanges.value && !saving.value) baseline.value = title
}, {immediate: true})

function setTitle(title: string) {
	baseline.value = title
	if (titleElement.value) titleElement.value.textContent = title
	titleHasChanges.value = false
	conflict.value = null
	saveError.value = ''
	showSavedMessage.value = false
}

function handleTitleInput(event: Event) {
	const target = event.target as HTMLElement
	titleHasChanges.value = conflict.value !== null || target.textContent?.trim() !== baseline.value
	showSavedMessage.value = false
}

async function save(confirmed = false) {
	if (!props.canWrite || saving.value || !titleElement.value) return
	if (!confirmed && (!titleHasChanges.value || conflict.value !== null || saveError.value)) return
	const title = titleElement.value.textContent?.trim() || ''
	if (!title) {
		if (conflict.value === null) setTitle(props.task.title)
		error({message: t('task.detail.titleRequired')})
		return
	}
	const original = conflict.value ?? baseline.value
	if (title === original) {
		cancel()
		return
	}

	const request = revision
	saving.value = true
	titleHasChanges.value = true
	saveError.value = ''
	try {
		const result = await saveTaskText(props.task, 'title', original, title)
		if (request !== revision) return
		if (result.conflict) {
			conflict.value = result.value
			return
		}
		setTitle(result.value)
		emit('update:task', {title: result.value})
		showSavedMessage.value = true
		clearTimeout(savedTimer)
		savedTimer = setTimeout(() => { showSavedMessage.value = false }, 2000)
	} catch (cause) {
		if (request === revision) saveError.value = taskSaveFailureMessage(cause)
	} finally {
		if (request === revision) saving.value = false
	}
}

function cancel() {
	if (saving.value) return
	const title = conflict.value ?? props.task.title
	setTitle(title)
	if (title !== props.task.title) emit('update:task', {title})
	titleElement.value?.blur()
}
</script>

<style lang="scss" scoped>
.heading {
	display: flex;
	justify-content: flex-start;
	text-transform: none;
	align-items: center;

	&:has(.title-notice) {
		flex-wrap: wrap;
	}

	@media screen and (max-width: $tablet) {
		flex-direction: column;
		align-items: start;
	}
}

.title-notice {
	flex-basis: 100%;
	overflow-wrap: anywhere;
	margin-block-start: .5rem;
}

.title {
	margin-block-end: 0;
}

.title.input {
	// 1.8rem is the font-size, 1.125 is the line-height, .3rem padding everywhere, 1px border around the whole thing.
	min-block-size: calc(1.8rem * 1.125 + .6rem + 2px);
	margin-inline-end: 0;

	@media screen and (max-width: $tablet) {
		margin: 0 -.3rem .5rem; // the title has 0.3rem padding - this make the text inside of it align with the rest
	}
}

.title.task-id {
	color: var(--grey-400);
	white-space: nowrap;
}

.color-bubble {
	block-size: .75rem;
	inline-size: .75rem;
}

// Modal renders its own fixed close button from $tablet up
.close {
	display: none;
	font-size: 2rem;
	line-height: 1;
	position: absolute;
	inset-inline-end: 1.25rem;
	inset-block-start: 1.1rem;

	@media screen and (max-width: $tablet) {
		display: block;
	}
}

.task-properties {
	@media screen and (max-width: $tablet) {
		flex-direction: row;
	}
}
</style>
