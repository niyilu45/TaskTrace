<template>
	<div
		:class="{ 'is-loading': saving }"
		class="defer-task loading-container"
		@click.stop
		@mousedown.stop
		@pointerdown.stop
		@touchstart.stop
	>
		<label class="label">{{ $t('task.deferDueDate.title') }}</label>
		<div class="defer-days">
			<XButton
				:shadow="false"
				variant="secondary"
				@click.prevent.stop="() => deferDays(1)"
			>
				{{ $t('task.deferDueDate.1day') }}
			</XButton>
			<XButton
				:shadow="false"
				variant="secondary"
				@click.prevent.stop="() => deferDays(3)"
			>
				{{ $t('task.deferDueDate.3days') }}
			</XButton>
			<XButton
				:shadow="false"
				variant="secondary"
				@click.prevent.stop="() => deferDays(7)"
			>
				{{ $t('task.deferDueDate.1week') }}
			</XButton>
		</div>
		<DatepickerInline
			v-model="dueDate"
			:show-shortcuts="false"
			@update:modelValue="onPickerUpdate"
		/>
	</div>
</template>

<script setup lang="ts">
import {ref, watch, onBeforeUnmount} from 'vue'
import {useDebounceFn} from '@vueuse/core'

import DatepickerInline from '@/components/input/DatepickerInline.vue'

import {saveTaskFields} from '@/helpers/saveTaskFields'
import {parseDateOrNull} from '@/helpers/parseDateOrNull'
import {error} from '@/message'
import type {ITask} from '@/modelTypes/ITask'

const props = defineProps<{
	modelValue: ITask,
}>()

const emit = defineEmits<{
	'update:modelValue': [value: ITask]
}>()

const saving = ref(false)
const dueDate = ref<Date | null>(null)
const lastValue = ref<Date | null>(null)
const pending = ref(false)
let session = 0

watch(
	() => props.modelValue,
	(value, previous) => {
		if (value.id !== previous?.id) {
			session++
			saving.value = pending.value = false
		} else if (saving.value || pending.value) return
		dueDate.value = lastValue.value = value.dueDate
	},
	{immediate: true},
)

function deferDays(days: number) {
	debouncedUpdateDueDate.cancel()
	const deferred = new Date(dueDate.value ?? new Date())
	deferred.setDate(deferred.getDate() + days)
	dueDate.value = deferred
	void updateDueDate(session)
}

const debouncedUpdateDueDate = useDebounceFn(updateDueDate, 500)

function onPickerUpdate() {
	pending.value = true
	debouncedUpdateDueDate(session)
}

onBeforeUnmount(() => debouncedUpdateDueDate.flush())

async function updateDueDate(revision: number) {
	if (revision !== session) return
	pending.value = true
	if (saving.value) return
	const id = props.modelValue.id
	saving.value = true
	try {
		while (revision === session && pending.value) {
			pending.value = false
			const before = lastValue.value?.toISOString() ?? null
			const selected = dueDate.value?.toISOString() ?? null
			if (before === selected) continue
			const {data, conflict} = await saveTaskFields(id, {due_date: before}, {due_date: selected})
			if (revision !== session || props.modelValue.id !== id) return
			lastValue.value = parseDateOrNull(data.due_date)
			if (conflict) {
				pending.value = false
				error({message: '截止日期已被修改，已显示最新值，请核对后再延期。'})
			}
			if (!pending.value) dueDate.value = lastValue.value
			emit('update:modelValue', {...props.modelValue, dueDate: lastValue.value})
		}
	} catch (cause) {
		if (revision !== session) return
		pending.value = false
		dueDate.value = lastValue.value
		error(cause)
	} finally {
		if (revision === session) saving.value = false
	}
}
</script>

<style lang="scss" scoped>
// 100px is roughly the size the pane is pulled to the right
$defer-task-max-width: 350px + 100px;

.defer-task {
	inline-size: 100%;
	max-inline-size: $defer-task-max-width;

	.bottom-sheet & {
		max-inline-size: none;
		padding: 0 1rem 1rem;

		> .label {
			display: none;
		}
	}
}

.defer-days {
	justify-content: space-between;
	display: flex;
	gap: .5rem;
	margin: .5rem 0;

	.bottom-sheet & {
		margin-block-start: 0;

		> * {
			flex: 1;
		}
	}
}
</style>
