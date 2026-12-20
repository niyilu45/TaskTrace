<template>
	<Modal
		:enabled="true"
		:wide="true"
		aria-label="逐项处理协作冲突"
		@close="$emit('close')"
	>
		<section class="conflict-dialog">
			<header class="conflict-header">
				<div>
					<h2>处理协作冲突</h2>
					<p>对比各个版本，每次只保存当前这一项。其余冲突可稍后继续处理。</p>
				</div>
				<XButton
					variant="secondary"
					:wrap="false"
					@click="$emit('close')"
				>
					关闭
				</XButton>
			</header>
			<div
				v-if="conflicts.length"
				class="conflict-layout"
			>
				<nav
					class="conflict-list"
					aria-label="待处理冲突"
				>
					<h3>待处理 {{ conflicts.length }} 项</h3>
					<button
						v-for="(item, index) in conflicts"
						:key="item.id"
						type="button"
						:aria-current="item.id === activeId ? 'true' : undefined"
						:disabled="saving"
						@click="selectConflict(item.id)"
					>
						<span>{{ index + 1 }}. {{ item.task_title || '未命名任务' }}</span>
						<small>{{ conflictFieldLabel(item.field) }}</small>
					</button>
				</nav>
				<div
					v-if="active"
					class="conflict-review"
				>
					<div class="conflict-context">
						<h3>{{ active.task_title }} · {{ conflictFieldLabel(active.field) }}</h3>
						<p v-if="byField">
							{{ byLine ? '逐行选择要保留的内容，其他行会自动保留。' : '请为每个有差异的字段选择要保留的版本。' }}
							已选 {{ selectedCount }} / {{ choices.groups.length }} 项
						</p>
						<p v-else>
							高亮处与上次同步不同。选择一个完整版本，然后保存这一项。
						</p>
					</div>
					<details
						v-if="choices.retained.length"
						class="preserved"
					>
						<summary>自动保留 · {{ choices.retained.map(detail => detail.label).join('、') }}</summary>
						<dl>
							<div
								v-for="detail in choices.retained"
								:key="detail.key"
								class="version-field"
							>
								<dt>{{ detail.label }}</dt>
								<dd class="version-images">
									<ReadonlyRichText
										v-if="detail.images"
										:html="detail.images"
										:deduplicate-images="false"
									/>
									<template v-else>
										{{ detail.text }}
									</template>
								</dd>
							</div>
						</dl>
					</details>
					<fieldset
						v-for="group in choices.groups"
						:key="`${active.id}-${group.field}`"
						:data-field="group.field"
						class="conflict-versions"
						:class="{'by-field': byField}"
						:disabled="saving"
					>
						<legend :class="byField ? 'field-heading' : 'is-sr-only'">
							{{ group.label }}
							<small v-if="byField">{{ selected[group.field] === undefined ? '待选择' : '已选择' }}</small>
						</legend>
						<section
							v-for="version in group.versions"
							:key="`${active.id}-${version.key}`"
							class="conflict-version"
							:class="{'is-selected': selected[group.field] === version.index}"
						>
							<label class="version-heading">
								<input
									v-model="selected[group.field]"
									type="radio"
									:name="`conflict-${active.id}-${group.field}`"
									:value="version.index"
								>
								<span>
									<strong>{{ byField && version.author ? displayAuthors(version.author) : version.label }}</strong>
									<span v-if="!byField && version.author">{{ displayAuthors(version.author) }}</span>
								</span>
							</label>
							<dl class="version-details">
								<div
									v-for="detail in version.details"
									:key="detail.key"
									class="version-field"
									:class="{'is-changed': isChanged(version.key, detail)}"
								>
									<dt :class="{'is-sr-only': byField && version.details.length === 1}">
										{{ detail.label }}
										<span v-if="isChanged(version.key, detail)">有差异</span>
									</dt>
									<dd v-if="!detail.images">
										<template
											v-for="(part, index) in segments(version.key, detail)"
											:key="index"
										>
											<mark v-if="part.changed">{{ part.text }}</mark><span v-else>{{ part.text }}</span>
										</template>
									</dd>
									<dd
										v-else
										class="version-images"
									>
										<ReadonlyRichText
											:html="detail.images"
											:deduplicate-images="false"
										/>
									</dd>
								</div>
							</dl>
						</section>
					</fieldset>
					<p
						v-if="!byField && resolution?.value === '' && active.field?.startsWith('outstanding')"
						class="conflict-delete-hint"
					>
						所选版本不保留此遗留事项，保存后该条目将被移除。
					</p>
					<p
						v-if="saveError"
						class="conflict-error"
						role="alert"
					>
						{{ saveError }}
					</p>
					<footer class="conflict-footer">
						<span role="status">{{ resultMessage || '尚未保存当前选择' }}</span>
						<XButton
							variant="secondary"
							:disabled="saving || conflicts.length < 2"
							@click="skip"
						>
							稍后处理此项
						</XButton>
						<XButton
							variant="primary"
							:disabled="saving || !resolution"
							@click="save"
						>
							{{ saving ? '正在保存…' : '保存此项并继续' }}
						</XButton>
					</footer>
				</div>
			</div>
			<div
				v-else
				class="conflict-empty"
				role="status"
			>
				<h3>{{ resolvedCount ? '当前冲突已全部处理' : '当前没有待处理的冲突' }}</h3>
				<p v-if="resultMessage">
					{{ resultMessage }}
				</p>
				<p v-if="resolvedCount">
					本次已处理 {{ resolvedCount }} 项，结果已保存到团队仓库。
				</p>
				<p v-else-if="!resultMessage">
					成员更新通知可在顶部通知铃铛中查看。
				</p>
			</div>
		</section>
	</Modal>
</template>

<script setup lang="ts">
import {computed, nextTick, ref, watch} from 'vue'
import equal from 'fast-deep-equal'
import Modal from '@/components/misc/Modal.vue'
import XButton from '@/components/input/Button.vue'
import ReadonlyRichText from '@/components/tasks/partials/ReadonlyRichText.vue'
import {useTasktraceTeamStore} from '@/stores/tasktraceTeam'
import {getErrorText} from '@/message'
import {taskSaveStatus} from '@/helpers/taskSave'
import type {TaskTraceTeamConflict} from '@/client/generated'
import {changedText, conflictFieldLabel, conflictChoices, conflictReview, type ConflictDetail} from '@/helpers/teamConflictDiff'

defineEmits<{close: []}>()
const teamStore = useTasktraceTeamStore()
const conflicts = computed(() => teamStore.status.conflicts || [])
const activeId = ref('')
const active = computed(() => conflicts.value.find(item => item.id === activeId.value))
const choices = computed(() => conflictChoices(active.value))
const versions = computed(() => choices.value.versions)
const byField = computed(() => choices.value.groups.length > 1)
const byLine = computed(() => choices.value.groups.some(group => group.field.includes(':')))
const selected = ref<Record<string, number>>({})
const selectedCount = computed(() => choices.value.groups.filter(group =>
	group.versions.some(version => version.index === selected.value[group.field]),
).length)
const resolution = computed(() => {
	const {groups} = choices.value
	if (selectedCount.value !== groups.length) return
	if (!byField.value) return {value: versions.value[selected.value.whole].value}
	return {value: '', item_choices: Object.fromEntries(groups.map(group => [group.field, selected.value[group.field]]))}
})
const saving = ref(false)
const saveError = ref('')
const resultMessage = ref('')
const resolvedCount = ref(0)

// A conflict ID includes the options and can change on every edit. Track the
// same field across refreshes, even for whole versions that must be reselected.
function targetKey(item: TaskTraceTeamConflict) {
	if (!item.share_id || !item.node_id || !item.task_id || !item.field) return
	return JSON.stringify([item.share_id, item.node_id, item.task_id, item.field])
}

watch(() => conflicts.value.map(item => ({id: item.id, key: targetKey(item)})), (items, previous) => {
	if (items.some(item => item.id === activeId.value)) return
	const index = Math.max(0, previous?.findIndex(item => item.id === activeId.value) ?? 0)
	const key = previous?.[index]?.key
	const matches = key && previous?.filter(item => item.key === key).length === 1 ? items.filter(item => item.key === key) : []
	activeId.value = (matches.length === 1 ? matches[0] : items[Math.min(index, items.length - 1)])?.id || ''
}, {immediate: true})

type Review = ReturnType<typeof conflictReview>
function unchangedChoices(previous: Review, current: Review, selections: Record<string, number>) {
	const {fields, values} = current
	const before = previous.values
	// Only a unique target with independent choices has canonical field values.
	// Keep an index only if its entire column, including the base and author
	// order, is unchanged. A 409 without a visible difference needs a fresh review.
	if (!current.key || current.key !== previous.key || !fields || !previous.fields || !values || !before ||
		!equal(current.authors, previous.authors) || !equal(current.paragraphs, previous.paragraphs)) return {}
	if (!equal(fields, previous.fields)) {
		// Independent insertions can shift only some line numbers. Match all
		// unique rows in order, including every author's unselected alternatives.
		const kind = (field: string) => field.replace(/:\d+$/, ':')
		if (!equal(fields.map(kind), previous.fields.map(kind)) || !equal(values, before)) return {}
	} else if (equal(values, before)) return {}

	const retained: Record<string, number> = {}
	for (const [fieldIndex, field] of fields.entries()) {
		const choice = selections[previous.fields[fieldIndex]]
		if (choice !== undefined && values.every((row, i) => equal(row?.[fieldIndex], before[i]?.[fieldIndex]))) {
			retained[field] = choice
		}
	}
	return retained
}

const review = computed(() => conflictReview(active.value, conflicts.value))
function selectConflict(id?: string, message = '') {
	if (id === activeId.value) return
	activeId.value = id || ''
	resultMessage.value = message
}
function reviewChangeMessage(previous: TaskTraceTeamConflict, hadChoice = true) {
	const current = active.value
	const key = targetKey(previous)
	const unsubmitted = hadChoice ? '未提交原选择。' : ''
	return current && (current.id === previous.id || (key && key === targetKey(current)))
		? `版本内容已变化。${unsubmitted}请重新核对并选择。`
		: `原冲突已处理或移除。${unsubmitted}`
}
watch([review, active], ([current, item], [previous, prior]) => {
	if (equal(current, previous)) return
	const retained = unchangedChoices(previous, current, selected.value)
	// A manual switch leaves the previous conflict in the list. Saves report their own outcome.
	if (!saving.value) {
		if (!prior) resultMessage.value = ''
		else if (prior.id === item?.id || !conflicts.value.some(other => other.id === prior.id)) {
			resultMessage.value = !equal(current.fields, previous.fields) && Object.keys(retained).length
				? '行号已更新，已保留核对过的选择。'
				: reviewChangeMessage(prior, Object.keys(selected.value).length > 0)
		}
	}
	selected.value = retained
	saveError.value = ''
})
function displayAuthors(names: string) {
	return names.split('、').map(teamStore.displayNameFor).join('、')
}
function isChanged(key: string, detail: ConflictDetail) {
	return key !== 'base' && versions.value[0]?.details.find(base => base.key === detail.key)?.comparison !== detail.comparison
}
function segments(key: string, detail: ConflictDetail) {
	const base = versions.value[0]?.details.find(item => item.key === detail.key)
	return key === 'base' ? [{text: detail.text, changed: false}] : changedText(base?.text || '', detail.text)
}
function skip() {
	const index = conflicts.value.findIndex(item => item.id === activeId.value)
	selectConflict(conflicts.value[(index + 1) % conflicts.value.length]?.id, '已跳过，未修改这一项')
}
async function save() {
	const conflict = active.value, version = resolution.value
	if (!conflict?.id || !conflict.share_id || !version || saving.value) return
	let reviewed = review.value
	let submitted = {...selected.value}
	saving.value = true
	saveError.value = ''
	resultMessage.value = ''
	try {
		await teamStore.refresh(true)
		const current = active.value, latest = resolution.value
		const verified = equal(reviewed, review.value)
			? equal(version, latest)
			: latest?.item_choices && equal(latest.item_choices, unchangedChoices(reviewed, review.value, submitted))
		if (!current?.id || !latest || !verified) {
			resultMessage.value = reviewChangeMessage(conflict)
			return
		}
		// A subsequent 409 belongs to the actual submitted row numbers.
		reviewed = review.value
		submitted = {...selected.value}
		await teamStore.resolve(conflict.share_id, [{conflict_id: current.id, ...latest}])
		if (conflicts.value.some(item => item.id === current.id)) throw new Error('此项仍未处理，请检查共享目录连接后重试。')
		resolvedCount.value++
		resultMessage.value = conflicts.value.length ? `已保存 ${resolvedCount.value} 项，请继续核对剩余冲突。` : ''
	} catch (cause) {
		if (taskSaveStatus(cause) !== 409) {
			saveError.value = getErrorText(cause)
			return
		}
		// Another device changed the available versions. Never repeat the
		// original choice after synchronizing a different set of options.
		selected.value = {}
		resultMessage.value = '其他成员已更新或处理此项，正在同步…'
		try {
			const latest = await teamStore.sync()
			const failure = latest.bindings?.find(binding => binding.share_id === conflict.share_id)?.last_error
			if (failure) {
				resultMessage.value = ''
				saveError.value = '未提交原选择，请重新同步。' + failure
			} else {
				await nextTick()
				selected.value = unchangedChoices(reviewed, review.value, submitted)
				resultMessage.value = reviewChangeMessage(conflict)
			}
		} catch (syncError) {
			resultMessage.value = ''
			saveError.value = '未提交原选择，请重新同步。' + getErrorText(syncError)
		}
	} finally { saving.value = false }
}
</script>

<style scoped lang="scss">
.conflict-dialog {
	background: var(--white);
	color: var(--text);
	text-align: start;
	border-radius: .75rem;
	overflow: hidden;
}
.conflict-header {
	display: flex;
	align-items: flex-start;
	justify-content: space-between;
	gap: 1rem;
	padding: 1.25rem;
	border-block-end: 1px solid var(--grey-200);
}
.conflict-header > .button {
	flex-shrink: 0;
}
.conflict-header h2 {
	font-size: 1.35rem;
	font-weight: 700;
	margin: 0 0 .35rem;
	color: var(--text-strong);
}
.conflict-header p, .conflict-context p {
	margin: 0;
	color: var(--grey-600);
	font-size: .875rem;
}
.conflict-layout {
	display: grid;
	grid-template-columns: 12rem minmax(0, 1fr);
}
.conflict-list {
	padding: 1rem .75rem;
	background: var(--grey-50);
	border-inline-end: 1px solid var(--grey-200);
	max-block-size: 65dvh;
	overflow-y: auto;
}
.conflict-list h3 {
	font-size: .875rem;
	margin: 0 0 .75rem;
}
.conflict-list button {
	display: grid;
	gap: .3rem;
	inline-size: 100%;
	padding: .7rem;
	margin-block-end: .3rem;
	border: 1px solid transparent;
	border-radius: .375rem;
	text-align: start;
	color: var(--text);
	background: transparent;
	font: inherit;
	cursor: pointer;
	overflow-wrap: anywhere;
}
.conflict-list button[aria-current] {
	border-color: var(--primary);
	background: var(--white);
}
.conflict-list button:hover {
	background: var(--grey-100);
}
.conflict-list small {
	color: var(--grey-600);
}
.conflict-review {
	padding: 1.25rem;
	min-inline-size: 0;
}
.conflict-context h3 {
	margin: 0 0 .4rem;
	font-size: 1.05rem;
	font-weight: 650;
	overflow-wrap: anywhere;
}
.preserved {
	margin-block-start: .75rem;
	border-radius: .375rem;
	background: var(--grey-50);
}
.preserved summary {
	padding: .6rem .75rem;
	font-size: .85rem;
	cursor: pointer;
}
.preserved dl {
	display: grid;
	grid-template-columns: repeat(auto-fit, minmax(min(100%, 12rem), 1fr));
	margin: 0;
}
.field-heading {
	font-size: .95rem;
	font-weight: 650;
	margin-block-end: .5rem;
}
.field-heading small {
	color: var(--grey-600);
	font-weight: 400;
	margin-inline-start: .5rem;
}
.by-field .version-heading {
	align-items: center;
	min-block-size: 0;
	padding: .5rem .7rem;
	overflow-wrap: anywhere;
	font-size: .85rem;
}
.by-field .version-heading input {
	margin-block-start: 0;
	flex-shrink: 0;
}
.by-field .version-field, .preserved .version-field {
	padding: .5rem .7rem;
}
.by-field .is-selected .version-heading {
	color: var(--primary);
}
.conflict-versions {
	min-inline-size: 0;
	display: grid;
	grid-template-columns: repeat(auto-fit, minmax(min(100%, 13rem), 1fr));
	gap: .75rem;
	padding: 0;
	margin: 1rem 0;
	border: 0;
}
.conflict-version {
	border: 1px solid var(--grey-300);
	border-radius: .5rem;
	overflow: hidden;
	min-inline-size: 0;
}
.conflict-version.is-selected {
	border-color: var(--primary);
}
.version-heading {
	min-block-size: 4.75rem;
	display: flex;
	gap: .65rem;
	align-items: flex-start;
	padding: .85rem;
	background: var(--grey-50);
	cursor: pointer;
}
.version-heading > span {
	display: grid;
	gap: .3rem;
	min-inline-size: 0;
	overflow-wrap: anywhere;
}
.version-heading input {
	margin-block-start: .25rem;
	accent-color: var(--primary);
}
.version-heading span span {
	font-size: .8rem;
	color: var(--grey-600);
}
.version-details {
	margin: 0;
}
.version-field {
	padding: .75rem .85rem;
	border-block-start: 1px solid var(--grey-200);
}
.version-field dt {
	display: flex;
	justify-content: space-between;
	gap: .5rem;
	font-size: .75rem;
	font-weight: 650;
	color: var(--grey-600);
	margin-block-end: .4rem;
}
.version-field dt span {
	color: var(--text-strong);
}
.version-field dd {
	margin: 0;
	white-space: pre-wrap;
	overflow-wrap: anywhere;
	font-size: .9rem;
	line-height: 1.65;
}
.version-field.is-changed {
	background: var(--grey-50);
}
.version-field mark {
	background: #fff0bd;
	color: #543600;
	border-radius: .15rem;
}
.version-images :deep(img) {
	max-block-size: 10rem;
	margin-block-start: .5rem;
}
.conflict-footer {
	display: flex;
	align-items: center;
	flex-wrap: wrap;
	gap: .65rem;
	padding-block-start: 1rem;
	border-block-start: 1px solid var(--grey-200);
}
.conflict-footer > span {
	flex: 1 1 100%;
	font-size: .8rem;
	color: var(--grey-600);
}
.conflict-error, .conflict-delete-hint {
	color: var(--danger);
	overflow-wrap: anywhere;
	margin: .75rem 0;
}
.conflict-empty {
	padding: 3rem 1.5rem;
	text-align: center;
}
.conflict-empty h3 {
	font-size: 1.2rem;
	margin-block-end: .5rem;
}
.conflict-empty p {
	color: var(--grey-600);
}
@media (width <= 700px) {
	.conflict-layout {
		grid-template-columns: minmax(0, 1fr);
	}
	.conflict-list {
		max-block-size: 12rem;
		border-inline-end: 0;
		border-block-end: 1px solid var(--grey-200);
	}
	.conflict-header, .conflict-review {
		padding: 1rem;
	}
}
</style>
