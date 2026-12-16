<template>
	<div
		ref="taskViewContainer"
		class="loader-container task-view-container"
		:class="{
			'is-loading': taskService.loading || (!visible && !readFailed),
			'is-modal': isModal,
		}"
	>
		<p
			v-if="readFailed"
			role="alert"
		>
			任务读取失败，请检查连接。
			<button
				class="button is-small"
				type="button"
				@click="retryRead++"
			>
				重新读取
			</button>
		</p>
		<!-- Removing everything until the task is loaded to prevent empty initialization of other components -->
		<div
			v-if="visible"
			class="task-view"
		>
			<BaseButton
				v-if="!isModal"
				class="back-button mbs-2"
				@click="lastProject ? router.back() : router.push(projectRoute)"
			>
				<Icon icon="arrow-left" />
				{{ $t('task.detail.back') }}
			</BaseButton>
			<Heading
				ref="heading"
				:task="task"
				:can-write="canWrite"
				:has-close="isModal"
				@update:task="applyTaskText"
				@close="$emit('close')"
			/>
			<div
				v-if="canEdit && !teamCanWrite"
				class="notification is-warning is-light"
				role="status"
			>
				当前协作权限为只读。你可以编辑并保留草稿；保存时会重新检查权限，所属人开放写权限后无需关闭此窗口即可保存。
			</div>
			<nav
				v-if="project?.id"
				aria-label="Breadcrumb"
				class="subtitle"
			>
				<template
					v-for="p in projectStore.getAncestors(project)"
					:key="p.id"
				>
					<a
						v-if="router.options.history.state?.back?.includes('/projects/'+p.id+'/') || false"
						v-shortcut="p.id === project?.id ? SHORTCUTS.taskDetail.openProject : ''"
						@click="router.back()"
					>
						{{ getProjectTitle(p) }}
					</a>
					<RouterLink
						v-else
						v-shortcut="p.id === project?.id ? SHORTCUTS.taskDetail.openProject : ''"
						:to="{ name: 'project.index', params: { projectId: p.id } }"
					>
						{{ getProjectTitle(p) }}
					</RouterLink>
					<span
						v-if="p.id !== project?.id"
						class="has-text-grey-light"
					> &gt; </span>
				</template>
				<BucketSelect
					:task="task"
					:can-write="canWrite"
					@update:task="Object.assign(task, $event)"
				/>
			</nav>

			<ChecklistSummary :task="task" />

			<!-- Content and buttons -->
			<div class="columns mbs-2">
				<!-- Content -->
				<div
					:class="{'is-two-thirds': canWrite || canManageLocalPlacement}"
					class="column detail-content"
				>
					<div class="details task-core-fields">
						<div class="task-core-field task-status-field">
							<div class="detail-title">
								<Icon icon="tasks" />
								任务状态
							</div>
							<div class="select has-defaults">
								<select
									:value="task.status"
									class="task-status-select"
									:disabled="!canWrite || taskService.loading || !!savingCompletion"
									aria-label="任务状态"
									@change="setTaskStatus"
								>
									<option
										v-for="option in TASK_STATUS_OPTIONS"
										:key="option.value"
										:value="option.value"
									>
										{{ option.label }}
									</option>
								</select>
							</div>
						</div>
						<CustomTransition
							name="flash-background"
							appear
						>
							<div
								v-if="activeFields.priority"
								class="task-core-field task-priority-field"
							>
								<!-- Priority -->
								<div class="detail-title">
									<Icon icon="exclamation-circle" />
									{{ $t('task.attributes.priority') }}
								</div>
								<PrioritySelect
									:ref="e => setFieldRef('priority', e)"
									:model-value="task.priority"
									class="has-defaults"
									:disabled="!canSetPriority || savingPriority"
									@update:modelValue="setPriority"
								/>
							</div>
						</CustomTransition>
						<CustomTransition
							name="flash-background"
							appear
						>
							<div
								v-if="activeFields.percentDone"
								class="task-core-field task-completion-field"
							>
								<!-- Progress -->
								<div class="detail-title">
									<Icon icon="percent" />
									{{ $t('task.attributes.percentDone') }}
								</div>
								<PercentDoneSelect
									:ref="e => setFieldRef('percentDone', e)"
									:model-value="task.percentDone"
									:disabled="!canWrite || !!savingCompletion"
									:done="task.done"
									@update:modelValue="setPercentDone"
								/>
							</div>
						</CustomTransition>
					</div>
					<div class="columns details">
						<div
							v-if="activeFields.assignees"
							class="column assignees"
						>
							<!-- Assignees -->
							<div class="detail-title">
								<Icon icon="users" />
								{{ $t('task.attributes.assignees') }}
							</div>
							<EditAssignees
								v-if="canWrite"
								:ref="e => setFieldRef('assignees', e)"
								v-model="task.assignees"
								:project-id="task.projectId"
								:task-id="task.id"
							/>
							<AssigneeList
								v-else
								:assignees="task.assignees"
								class="mbs-2"
							/>
						</div>
						<CustomTransition
							name="flash-background"
							appear
						>
							<div
								v-if="activeFields.dueDate"
								class="column"
							>
								<!-- Due Date -->
								<div class="detail-title">
									<Icon icon="calendar" />
									{{ $t('task.attributes.dueDate') }}
								</div>
								<div class="date-input">
									<Datepicker
										ref="dueDatePicker"
										:model-value="dateDrafts.due_date ? dateDrafts.due_date.value : task.dueDate"
										:choose-date-label="$t('task.detail.chooseDueDate')"
										:title="$t('task.attributes.dueDate')"
										:disabled="taskService.loading || !canWrite || savingDetails.has(dateLabels.due_date)"
										@update:modelValue="stageDate('due_date', $event)"
										@closeOnChange="saveDate('due_date')"
									/>
									<BaseButton
										v-if="task.dueDate && canWrite"
										class="remove"
										:aria-label="$t('task.detail.removeDueDate')"
										:disabled="savingDetails.has(dateLabels.due_date)"
										@click="saveDate('due_date', true)"
									>
										<span class="icon is-small">
											<Icon icon="times" />
										</span>
									</BaseButton>
								</div>
							</div>
						</CustomTransition>
						<CustomTransition
							name="flash-background"
							appear
						>
							<div
								v-if="activeFields.startDate"
								class="column"
							>
								<!-- Start Date -->
								<div class="detail-title">
									<Icon icon="play" />
									{{ $t('task.attributes.startDate') }}
								</div>
								<div class="date-input">
									<Datepicker
										ref="startDatePicker"
										:model-value="dateDrafts.start_date ? dateDrafts.start_date.value : task.startDate"
										:choose-date-label="$t('task.detail.chooseStartDate')"
										:title="$t('task.attributes.startDate')"
										:disabled="taskService.loading || !canWrite || savingDetails.has(dateLabels.start_date)"
										@update:modelValue="stageDate('start_date', $event)"
										@closeOnChange="saveDate('start_date')"
									/>
									<BaseButton
										v-if="task.startDate && canWrite"
										class="remove"
										:aria-label="$t('task.detail.removeStartDate')"
										:disabled="savingDetails.has(dateLabels.start_date)"
										@click="saveDate('start_date', true)"
									>
										<span class="icon is-small">
											<Icon icon="times" />
										</span>
									</BaseButton>
								</div>
							</div>
						</CustomTransition>
						<CustomTransition
							name="flash-background"
							appear
						>
							<div
								v-if="activeFields.endDate"
								class="column"
							>
								<!-- End Date -->
								<div class="detail-title">
									<Icon icon="stop" />
									{{ $t('task.attributes.endDate') }}
								</div>
								<div class="date-input">
									<Datepicker
										ref="endDatePicker"
										:model-value="dateDrafts.end_date ? dateDrafts.end_date.value : task.endDate"
										:choose-date-label="$t('task.detail.chooseEndDate')"
										:title="$t('task.attributes.endDate')"
										:disabled="taskService.loading || !canWrite || savingDetails.has(dateLabels.end_date)"
										@update:modelValue="stageDate('end_date', $event)"
										@closeOnChange="saveDate('end_date')"
									/>
									<BaseButton
										v-if="task.endDate && canWrite"
										class="remove"
										:aria-label="$t('task.detail.removeEndDate')"
										:disabled="savingDetails.has(dateLabels.end_date)"
										@click="saveDate('end_date', true)"
									>
										<span class="icon is-small">
											<Icon icon="times" />
										</span>
									</BaseButton>
								</div>
							</div>
						</CustomTransition>
						<CustomTransition
							name="flash-background"
							appear
						>
							<div
								v-if="activeFields.reminders"
								class="column"
							>
								<!-- Reminders -->
								<div class="detail-title">
									<Icon :icon="['far', 'clock']" />
									{{ $t('task.attributes.reminders') }}
								</div>
								<Reminders
									:ref="e => setFieldRef('reminders', e)"
									:model-value="task.reminders"
									:default-relative-to="remindersDefaultRelativeTo"
									:disabled="!canWrite || savingReminders"
									:aria-busy="savingReminders"
									@update:modelValue="saveReminders"
								/>
								<p
									v-if="savingReminders"
									role="status"
								>
									正在保存提醒…
								</p>
								<p
									v-else-if="reminderError"
									role="alert"
									class="has-text-danger"
								>
									{{ reminderError }}
								</p>
							</div>
						</CustomTransition>
						<CustomTransition
							name="flash-background"
							appear
						>
							<div
								v-if="activeFields.repeatAfter"
								class="column"
							>
								<!-- Repeat after -->
								<div class="is-flex is-justify-content-space-between">
									<div class="detail-title">
										<Icon icon="history" />
										{{ $t('task.attributes.repeat') }}
									</div>
									<BaseButton
										v-if="canWrite"
										class="remove"
										:aria-label="$t('task.detail.removeRepeat')"
										@click="removeRepeatAfter"
									>
										<span class="icon is-small">
											<Icon icon="times" />
										</span>
									</BaseButton>
								</div>
								<RepeatAfter
									:ref="e => setFieldRef('repeatAfter', e)"
									:model-value="task"
									:disabled="!canWrite || savingDetails.has('重复规则')"
									@update:modelValue="saveRepeat"
								/>
							</div>
						</CustomTransition>
						<CustomTransition
							name="flash-background"
							appear
						>
							<div
								v-if="activeFields.color"
								class="column"
							>
								<!-- Color -->
								<div class="detail-title">
									<Icon icon="fill-drip" />
									{{ $t('task.attributes.color') }}
								</div>
								<ColorPicker
									:ref="e => setFieldRef('color', e)"
									v-model="taskColor"
									menu-position="bottom"
									@update:modelValue="saveColor"
								/>
							</div>
						</CustomTransition>
					</div>

					<!-- Labels -->
					<div
						v-if="activeFields.labels"
						class="labels-list details"
					>
						<div class="detail-title">
							<span class="icon is-grey">
								<Icon icon="tags" />
							</span>
							{{ $t('task.attributes.labels') }}
						</div>
						<EditLabels
							:ref="e => setFieldRef('labels', e)"
							v-model="task.labels"
							:disabled="!canWrite"
							:task-id="taskId"
							:creatable="!authStore.isLinkShareAuth"
							:creation-disabled-message="authStore.isLinkShareAuth ? $t('task.label.linkShareCannotCreate') : ''"
						/>
					</div>

					<!-- Description -->
					<div class="details content description">
						<Description
							:model-value="task"
							:can-write="canWrite"

							:attachment-upload="attachmentUpload"
							@update:modelValue="applyTaskText"
						/>
					</div>

					<TeamCollaboration
						:task-id="taskId"
						:can-write="canWrite"
					/>
					<!-- Reactions -->
					<Reactions
						v-model="task.reactions" 
						entity-kind="tasks"
						:entity-id="task.id"
						class="details d-print-none"
						:disabled="!canWrite"
					/>

					<!-- Attachments -->
					<div
						v-show="activeFields.attachments || hasAttachments"
						class="content attachments"
					>
						<Attachments
							:ref="e => { setFieldRef('attachments', e); attachmentsRef = e as any }"
							:edit-enabled="canWrite"
							:task="task"
							@taskChanged="({coverImageAttachmentId}) => task.coverImageAttachmentId = coverImageAttachmentId"
							@update:attachments="onAttachmentsUpdated"
						/>
					</div>

					<!-- Time Tracking -->
					<div
						v-if="timeTrackingEnabled && activeFields.timeTracking"
						:ref="e => setFieldRef('timeTracking', e)"
						class="content time-tracking"
					>
						<TaskTimeTracking :task-id="task.id" />
					</div>

					<!-- Related Tasks -->
					<div
						v-if="activeFields.relatedTasks || canWrite"
						class="content details mbe-0"
					>
						<h2 class="task-section-title">
							<span class="icon is-grey">
								<Icon icon="sitemap" />
							</span>
							{{ $t('task.attributes.relatedTasks') }}
						</h2>
						<RelatedTasks
							:ref="e => setFieldRef('relatedTasks', e)"
							:edit-enabled="canWrite && task.id === taskId"
							:initial-related-tasks="task.relatedTasks"
							:project-id="task.projectId"
							:show-no-relations-notice="true"
							:task-id="taskId"
							@subtaskCreated="markSubtaskCreated"
						/>
					</div>

					<!-- Move Task -->
					<div
						v-if="activeFields.moveProject"
						class="content details"
					>
						<h2 class="task-section-title">
							<span class="icon is-grey">
								<Icon icon="list" />
							</span>
							{{ $t('task.detail.move') }}
						</h2>
						<div class="field has-addons">
							<div class="control is-expanded">
								<ProjectSearch
									:ref="e => setFieldRef('moveProject', e)"
									:filter="candidate => candidate.id !== task.projectId && (!isImportedTask || (!candidate.isArchived && (candidate.maxPermission ?? 0) > PERMISSIONS.READ))"
									@update:modelValue="changeProject"
								/>
							</div>
						</div>
					</div>

					<!-- Comments -->
					<Comments
						:can-write="canWrite"
						:task-id="taskId"
						:project-id="task.projectId"
						:initial-comments="task.comments"
					/>

					<!-- Marker element for scroll-to-bottom button visibility -->
					<div
						ref="contentBottomMarker"
						class="content-bottom-marker"
					/>
				</div>
				<!-- Task Actions -->
				<div
					v-if="task.id"
					class="column is-one-third action-buttons d-print-none"
				>
					<TaskMarkdownExport
						v-if="!canWrite"
						:task-id="task.id"
						:title="task.title"
					/>
					<template v-if="canWrite">
						<XButton
							v-shortcut="SHORTCUTS.taskDetail.done"
							:class="{'is-pending': !task.done}"
							class="button--mark-done"
							:disabled="!!savingCompletion"
							icon="check-double"
							variant="secondary"
							@click="toggleTaskDone()"
						>
							{{ task.done ? $t('task.detail.undone') : $t('task.detail.done') }}
						</XButton>
						<TaskSubscription
							entity="task"
							:entity-id="task.id"
							:model-value="task.subscription"
							@update:modelValue="sub => task.subscription = sub"
						/>
						<XButton
							v-shortcut="SHORTCUTS.taskDetail.favorite"
							variant="secondary"
							:icon="task.isFavorite ? 'star' : ['far', 'star']"
							@click="toggleFavorite"
						>
							{{
								task.isFavorite ? $t('task.detail.actions.unfavorite') : $t('task.detail.actions.favorite')
							}}
						</XButton>
						<span class="action-heading">{{ $t('task.detail.organization') }}</span>
						<XButton
							v-shortcut="SHORTCUTS.taskDetail.labels"
							variant="secondary"
							icon="tags"
							@click="setFieldActive('labels')"
						>
							{{ $t('task.detail.actions.label') }}
						</XButton>
						<XButton
							v-shortcut="SHORTCUTS.taskDetail.priority"
							variant="secondary"
							icon="exclamation-circle"
							@click="setFieldActive('priority')"
						>
							{{ $t('task.detail.actions.priority') }}
						</XButton>
						<XButton
							variant="secondary"
							icon="percent"
							@click="setFieldActive('percentDone')"
						>
							{{ $t('task.detail.actions.percentDone') }}
						</XButton>
						<XButton
							v-shortcut="SHORTCUTS.taskDetail.color"
							variant="secondary"
							icon="fill-drip"
							:icon-color="color"
							@click="setFieldActive('color')"
						>
							{{ $t('task.detail.actions.color') }}
						</XButton>
						<span class="action-heading">{{ $t('task.detail.management') }}</span>

						<XButton
							v-shortcut="SHORTCUTS.taskDetail.assignees"
							v-cy="'taskDetail.assign'"
							variant="secondary"
							icon="users"
							@click="setFieldActive('assignees')"
						>
							{{ $t('task.detail.actions.assign') }}
						</XButton>
						<XButton
							v-shortcut="SHORTCUTS.taskDetail.attachments"
							variant="secondary"
							icon="paperclip"
							@click="openAttachments()"
						>
							{{ $t('task.detail.actions.attachments') }}
						</XButton>
						<XButton
							v-shortcut="SHORTCUTS.taskDetail.relatedTasks"
							variant="secondary"
							icon="sitemap"
							@click="setRelatedTasksActive()"
						>
							{{ $t('task.detail.actions.relatedTasks') }}
						</XButton>
						<XButton
							v-shortcut="SHORTCUTS.taskDetail.moveProject"
							variant="secondary"
							icon="list"
							@click="setFieldActive('moveProject')"
						>
							{{ $t('task.detail.actions.moveProject') }}
						</XButton>
						<XButton
							variant="secondary"
							icon="copy"
							@click="duplicateCurrentTask"
						>
							{{ $t('task.detail.actions.duplicate') }}
						</XButton>
						<TaskMarkdownExport
							:task-id="task.id"
							:title="task.title"
						/>

						<span class="action-heading">{{ $t('task.detail.dateAndTime') }}</span>

						<XButton
							v-if="timeTrackingEnabled"
							v-cy="'taskTrackTimeAction'"
							variant="secondary"
							:icon="['far', 'clock']"
							@click="setFieldActive('timeTracking')"
						>
							{{ $t('task.detail.actions.timeTracking') }}
						</XButton>

						<XButton
							v-shortcut="SHORTCUTS.taskDetail.dueDate"
							variant="secondary"
							icon="calendar"
							@click="setFieldActive('dueDate')"
						>
							{{ $t('task.detail.actions.dueDate') }}
						</XButton>
						<XButton
							variant="secondary"
							icon="play"
							@click="setFieldActive('startDate')"
						>
							{{ $t('task.detail.actions.startDate') }}
						</XButton>
						<XButton
							variant="secondary"
							icon="stop"
							@click="setFieldActive('endDate')"
						>
							{{ $t('task.detail.actions.endDate') }}
						</XButton>
						<XButton
							v-shortcut="SHORTCUTS.taskDetail.reminder"
							variant="secondary"
							:icon="['far', 'clock']"
							@click="setFieldActive('reminders')"
						>
							{{ $t('task.detail.actions.reminders') }}
						</XButton>
						<XButton
							variant="secondary"
							icon="history"
							@click="setFieldActive('repeatAfter')"
						>
							{{ $t('task.detail.actions.repeatAfter') }}
						</XButton>
					</template>
					<XButton
						v-if="!canWrite && canManageLocalPlacement"
						v-shortcut="SHORTCUTS.taskDetail.moveProject"
						variant="secondary"
						icon="list"
						@click="setFieldActive('moveProject')"
					>
						{{ $t('task.detail.actions.moveProject') }}
					</XButton>
					<XButton
						v-if="canWrite || canManageLocalPlacement"
						v-shortcut="SHORTCUTS.taskDetail.delete"
						icon="trash-alt"
						:shadow="false"
						class="is-danger is-outlined has-no-border"
						@click="showDeleteModal = true"
					>
						{{ isImportedTask ? '从本机移除' : $t('task.detail.actions.delete') }}
					</XButton>

					<!-- Created / Updated [by] -->
					<CreatedUpdated :task="task" />
				</div>
			</div>
			<!-- Created / Updated [by] -->
			<CreatedUpdated
				v-if="!canWrite && !isModal"
				:task="task"
			/>
		</div>

		<BaseButton
			v-if="showScrollToCommentsButton"
			v-tooltip="$t('task.detail.scrollToBottom')"
			class="scroll-to-comments-button d-print-none"
			:aria-label="$t('task.detail.scrollToBottom')"
			@click="scrollToBottom"
		>
			<Icon icon="chevron-down" />
		</BaseButton>

		<Modal
			:enabled="showDeleteModal"
			:submit-label="isImportedTask ? '从本机移除' : undefined"
			@close="showDeleteModal = false"
			@submit="deleteTask()"
		>
			<template #header>
				<span>{{ isImportedTask ? '从本机移除共享任务' : $t('task.detail.delete.header') }}</span>
			</template>

			<template #text>
				<p class="tw:text-balance">
					{{ isImportedTask ? '此任务和下级任务将从本机视图移除。已保存的修改和评论会继续同步，成功后清理本机的内容副本。' : $t('task.detail.delete.text1') }}
				</p>
				<p class="tw:text-balance">
					{{ isImportedTask ? '可以撤销移除。本机副本清理后，恢复时需要连接共享目录。' : isLocalBuild ? '删除后可使用“撤销”恢复。' : $t('task.detail.delete.text2') }}
				</p>
			</template>
		</Modal>
	</div>
</template>

<script lang="ts" setup>
import TaskMarkdownExport from '@/components/tasks/partials/TaskMarkdownExport.vue'
import {useTasktraceTaskChanges} from '@/composables/useTasktraceTaskChanges'
import {isLocalBuild} from '@/helpers/tasktraceLocal'
import {isProgressImageAttachment} from '@/helpers/progressEditorImages'
import {undoAffectedTaskIds, undoBlockReason, undoGroupHeaders} from '@/helpers/tasktraceUndo'
import {ref, reactive, shallowReactive, computed, watch, nextTick, onMounted, useTemplateRef} from 'vue'
import {useRouter, useRoute, type RouteLocation, onBeforeRouteLeave} from 'vue-router'
import {useI18n} from 'vue-i18n'
import {unrefElement, useDebounceFn, useElementSize, useIntersectionObserver, useMutationObserver} from '@vueuse/core'
import {colorFromHex} from '@/helpers/color/colorFromHex'
import {publishTasktraceTaskChanges} from '@/helpers/tasktraceTaskEvents'
import {repeatSeconds, saveTaskFields, type DateKey, type TaskFields} from '@/helpers/saveTaskFields'

import TaskService from '@/services/task'
import TaskModel, {parseRepeatAfter} from '@/models/task'
import {saveTaskReminders} from '@/helpers/saveTaskReminders'
import {invalidateCachedTask} from '@/helpers/taskCache'
import {taskSaveProblem, transientTaskSaveFailure, withTaskSaveDeadline} from '@/helpers/taskSave'
import {objectToCamelCase} from '@/helpers/case'
import {parseDateOrNull} from '@/helpers/parseDateOrNull'

import type {ITask} from '@/modelTypes/ITask'
import type {IAttachment} from '@/modelTypes/IAttachment'
import type {IProject} from '@/modelTypes/IProject'

import {PRIORITIES, type Priority} from '@/constants/priorities'
import {PERMISSIONS} from '@/constants/permissions'
import {PRO_FEATURE} from '@/constants/proFeatures'
import {SHORTCUTS} from '@/constants/shortcuts'

import BaseButton from '@/components/base/BaseButton.vue'

// partials
import Attachments from '@/components/tasks/partials/Attachments.vue'
import TaskTimeTracking from '@/components/time-tracking/TaskTimeTracking.vue'
import ChecklistSummary from '@/components/tasks/partials/ChecklistSummary.vue'
import ColorPicker from '@/components/input/ColorPicker.vue'
import Comments from '@/components/tasks/partials/Comments.vue'
import CreatedUpdated from '@/components/tasks/partials/CreatedUpdated.vue'
import Datepicker from '@/components/input/Datepicker.vue'
import Description from '@/components/tasks/partials/Description.vue'
import TeamCollaboration from '@/components/tasks/partials/TeamCollaboration.vue'
import EditAssignees from '@/components/tasks/partials/EditAssignees.vue'
import EditLabels from '@/components/tasks/partials/EditLabels.vue'
import Heading from '@/components/tasks/partials/Heading.vue'
import ProjectSearch from '@/components/tasks/partials/ProjectSearch.vue'
import PercentDoneSelect from '@/components/tasks/partials/PercentDoneSelect.vue'
import PrioritySelect from '@/components/tasks/partials/PrioritySelect.vue'
import RelatedTasks from '@/components/tasks/partials/RelatedTasks.vue'
import Reminders from '@/components/tasks/partials/Reminders.vue'
import RepeatAfter from '@/components/tasks/partials/RepeatAfter.vue'
import TaskSubscription from '@/components/misc/Subscription.vue'
import CustomTransition from '@/components/misc/CustomTransition.vue'
import AssigneeList from '@/components/tasks/partials/AssigneeList.vue'
import BucketSelect from '@/components/tasks/partials/BucketSelect.vue'
import Reactions from '@/components/input/Reactions.vue'

import {generateAttachmentUrl, uploadFile} from '@/helpers/attachments'
import {getProjectTitle} from '@/helpers/getProjectTitle'
import {scrollIntoView} from '@/helpers/scrollIntoView'
import {TASK_REPEAT_MODES} from '@/types/IRepeatMode'
import {TASK_STATUS_OPTIONS, TASK_STATUSES, isTaskStatus, type TaskStatus} from '@/types/ITaskStatus'
import {REMINDER_PERIOD_RELATIVE_TO_TYPES} from '@/types/IReminderPeriodRelativeTo'
import {playPopSound} from '@/helpers/playPop'

import {useTaskStore} from '@/stores/tasks'
import {useTasktraceTeamStore} from '@/stores/tasktraceTeam'
import {useKanbanStore} from '@/stores/kanban'
import {useProjectStore} from '@/stores/projects'
import {useAuthStore} from '@/stores/auth'
import {useBaseStore} from '@/stores/base'
import {useConfigStore} from '@/stores/config'

import {useTitle} from '@/composables/useTitle'
import {useTaskDetailShortcuts} from '@/composables/useTaskDetailShortcuts'

import {success, error} from '@/message'
import {patchTasksRead, tasksRead, tasksPersonalPriorityUpdate, tasksTasktraceMove, type JsonPatchOp, type Task as TaskResponse} from '@/client/generated'
import {tasktracePriorityNumber} from '@/helpers/tasktracePriority'
import type {Action as MessageAction} from '@/message'

const props = defineProps<{
	taskId: ITask['id'],
	backdropView?: RouteLocation['fullPath'],
}>()

const emit = defineEmits<{
	'close': [],
}>()

const router = useRouter()
const route = useRoute()
const {t} = useI18n({useScope: 'global'})

const projectStore = useProjectStore()
const taskStore = useTaskStore()
const teamStore = useTasktraceTeamStore()
const configStore = useConfigStore()
const timeTrackingEnabled = computed(() => configStore.isProFeatureEnabled(PRO_FEATURE.TIME_TRACKING))
const kanbanStore = useKanbanStore()
const authStore = useAuthStore()
const baseStore = useBaseStore()

const task = ref<ITask>(new TaskModel())
const hasAttachments = computed(() => (task.value.attachments ?? []).some(attachment => !isProgressImageAttachment(attachment)))
const remindersDefaultRelativeTo = computed(() => {
	if (task.value.dueDate) {
		return REMINDER_PERIOD_RELATIVE_TO_TYPES.DUEDATE
	}
	if (task.value.startDate) {
		return REMINDER_PERIOD_RELATIVE_TO_TYPES.STARTDATE
	}
	if (task.value.endDate) {
		return REMINDER_PERIOD_RELATIVE_TO_TYPES.ENDDATE
	}
	return null
})
const taskNotFound = ref(false)
const taskTitle = computed(() => task.value.title)
useTitle(taskTitle)

const lastProject = computed(() => {
	const backRoute = router.options.history.state?.back
	if (!backRoute || typeof backRoute !== 'string') {
		return null
	}

	const projectMatch = backRoute.match(/\/projects\/(-?\d+)/)
	if (!projectMatch || !projectMatch[1]) {
		return null
	}

	const id = parseInt(projectMatch[1])

	return projectStore.projects[id] ?? null
})

const lastProjectOrTaskProject = computed(() => lastProject.value ?? project.value)

onBeforeRouteLeave(async () => {
	if (taskNotFound.value) {
		return
	}

	if (!lastProjectOrTaskProject.value) {
		await new Promise<void>((resolve) => {
			const timeout = setTimeout(() => {
				stop()
				resolve()
			}, 5000) // 5 second timeout
			const stop = watch(lastProjectOrTaskProject, (p) => {
				if (p) {
					clearTimeout(timeout)
					stop()
					resolve()
				}
			})
		})
	}

	if (lastProjectOrTaskProject.value) {
		await baseStore.handleSetCurrentProjectIfNotSet(lastProjectOrTaskProject.value)
	}
})

// We doubled the task color property here because verte does not have a real change property, leading
// to the color property change being triggered when the # is removed from it, leading to an update,
// which leads in turn to a change... This creates an infinite loop in which the task is updated, changed,
// updated, changed, updated and so on.
// To prevent this, we put the task color property in a separate value which is set to the task color
// when it is saved and loaded.
const taskColor = ref<ITask['hexColor']>('')

// Used to avoid flashing of empty elements if the task content is not yet loaded.
const visible = ref(false)
const readFailed = ref(false)
const retryRead = ref(0)
const taskRevision = ref(0)
const savingReminders = ref(false)
const savingPriority = ref(false)
const reminderError = ref('')
const savingCompletion = ref('')
let fieldRevision = 0
const savingDetails = reactive(new Set<string>())
const dateDrafts = reactive<Partial<Record<DateKey, {before: string | null, value: Date | null}>>>({})
const editingDetails = computed(() => savingDetails.size > 0 || Object.keys(dateDrafts).length > 0)

const project = computed(() => projectStore.projects[task.value.projectId])

const projectRoute = computed(() => ({
	name: 'project.index',
	params: {projectId: task.value.projectId},
	hash: route.hash,
}))

const canEdit = computed(() => (
	task.value.maxPermission !== null &&
	task.value.maxPermission > PERMISSIONS.READ
))
const teamCanWrite = computed(() => teamStore.canWriteTask(task.value.id))
const canWrite = computed(() => canEdit.value)
const isImportedTask = computed(() => {
	if (!isLocalBuild) return false
	const binding = teamStore.bindingForTask(task.value.id)
	return !!binding && teamStore.memberKey(binding.owner) !== teamStore.memberKey(teamStore.status.username)
})
const canManageLocalPlacement = computed(() => isImportedTask.value
	&& !project.value?.isArchived && (project.value?.maxPermission ?? 0) > PERMISSIONS.READ)
// Shared-task priorities are personal even when the shared content is read-only.
const canSetPriority = computed(() => canWrite.value || (isLocalBuild && Boolean(teamStore.bindingForTask(task.value.id))))


const color = computed(() => {
	const color = task.value.getHexColor
		? task.value.getHexColor()
		: undefined

	return color
})

const isModal = computed(() => Boolean(props.backdropView))

const attachmentUpload = computed(() => {
	// Clipboard conversion can finish after the editor that started it was closed.
	const id = props.taskId, revision = taskRevision.value
	const current = () => id === props.taskId && id === task.value.id && revision === taskRevision.value
	return async (file: File, onSuccess?: (url: string) => void) => {
		if (!current()) throw new Error('任务已切换，已取消图片上传。')
		const uploaded = await uploadFile(id, file)
		if (!uploaded.length) throw new Error('图片上传失败，未收到附件。')
		if (current()) onAttachmentsUpdated([...(task.value.attachments ?? []), ...uploaded])
		const url = generateAttachmentUrl(id, uploaded[0].id)
		onSuccess?.(url)
		return url
	}
})

function onAttachmentsUpdated(attachments: IAttachment[]) {
	task.value.attachments = attachments
	kanbanStore.setTaskInBucket({
		...task.value,
		attachments,
	})
}

const heading = ref<HTMLElement | null>(null)

async function scrollToHeading() {
	scrollIntoView(unrefElement(heading))
}

const attachmentsRef = ref<InstanceType<typeof Attachments> | null>(null)

const taskViewContainer = ref<HTMLElement | null>(null)
const scrollContainer = ref<HTMLElement | null>(null)
const contentBottomMarker = ref<HTMLElement | null>(null)
const bottomMarkerVisible = ref(true)
const isScrollable = ref(false)

function resolveScrollContainer() {
	let el = taskViewContainer.value

	while (el) {
		const overflowY = getComputedStyle(el).overflowY
		if (['auto', 'scroll', 'overlay'].includes(overflowY)) {
			scrollContainer.value = el
			return
		}
		el = el.parentElement
	}

	scrollContainer.value = (document.scrollingElement as HTMLElement | null) ?? document.documentElement
}

function updateScrollable() {
	const scroller = scrollContainer.value
	if (!scroller) {
		isScrollable.value = false
		return
	}

	isScrollable.value = scroller.scrollHeight > scroller.clientHeight + 1
}

const showScrollToCommentsButton = computed(() => {
	return isScrollable.value && !bottomMarkerVisible.value
})

function scrollToBottom() {
	if (!contentBottomMarker.value) {
		return
	}

	contentBottomMarker.value.scrollIntoView({
		behavior: 'smooth',
		block: 'end',
		inline: 'nearest',
	})
}

useIntersectionObserver(
	contentBottomMarker,
	([entry]) => {
		bottomMarkerVisible.value = entry?.isIntersecting ?? true
	},
	{threshold: 0.1},
)

const debouncedMutationHandler = useDebounceFn(async () => {
	await nextTick()
	resolveScrollContainer()
	updateScrollable()
}, 100)

useMutationObserver(
	taskViewContainer,
	debouncedMutationHandler,
	{subtree: true, childList: true},
)

const {height: scrollContainerHeight} = useElementSize(scrollContainer)
watch(scrollContainerHeight, () => updateScrollable())

onMounted(async () => {
	await nextTick()
	resolveScrollContainer()
	updateScrollable()
})

const taskService = shallowReactive(new TaskService())

async function closeDeletedTask() {
	taskNotFound.value = true
	if (isModal.value) emit('close')
	else await router.replace({name: 'project.index', params: {projectId: task.value.projectId}})
}

let subtaskRevision = 0
function markSubtaskCreated(parentId: number) {
	if (parentId === task.value.id) subtaskRevision++
}

// Keep saved fields current without replacing comments or dirty editors.
useTasktraceTaskChanges(async changes => {
	const id = props.taskId
	const revision = subtaskRevision, session = taskRevision.value, field = fieldRevision
	if (changes?.some(change => change.task_id === id && change.deleted)) return closeDeletedTask()
	let loaded: ITask
	try {
		loaded = await taskService.get(new TaskModel({id}), {expand: ['reactions', 'buckets']})
	} catch (cause) {
		const failure = cause as {status?: number, response?: {status?: number}}
		if (session !== taskRevision.value || id !== props.taskId) return
		if ((failure.status ?? failure.response?.status) === 404) return closeDeletedTask()
		throw cause
	}
	if (session !== taskRevision.value || id !== props.taskId) return
	if (editingDetails.value || undoBlockReason.value || revision !== subtaskRevision || savingReminders.value || savingPriority.value || savingCompletion.value || field !== fieldRevision) return false
	Object.assign(task.value, loaded, {comments: task.value.comments})
	taskColor.value = task.value.hexColor
	setActiveFields()
}, change => change.task_id === props.taskId || change.related_task_id === props.taskId,
() => taskService.loading || editingDetails.value || savingPriority.value || savingReminders.value || !!savingCompletion.value || !!undoBlockReason.value)

// load task
watch(
	[() => props.taskId, retryRead],
	async ([id], _, onCleanup) => {
		const revision = taskRevision.value
		const current = () => id === props.taskId && revision === taskRevision.value
		onCleanup(() => { taskRevision.value++ })
		savingDetails.clear()
		savingPriority.value = false
		for (const key of Object.keys(dateDrafts) as DateKey[]) delete dateDrafts[key]
		savingReminders.value = false
		savingCompletion.value = ''
		reminderError.value = ''
		visible.value = false
		readFailed.value = false
		taskNotFound.value = false
		if (id === undefined) return
		let detailsLoaded = false

		try {
			const expand = ['reactions', 'comments', 'is_unread', 'buckets']
			if (timeTrackingEnabled.value) {
				// Only request the (server-computed) count when the feature is on.
				expand.push('time_entries_count')
			}
			const loaded = await taskService.get(new TaskModel({id}), {expand})
			if (!current()) return
			Object.assign(task.value, loaded)
			detailsLoaded = true
			taskColor.value = task.value.hexColor
			setActiveFields()

			if (task.value.isUnread) {
				await taskStore.markTaskAsRead(task.value.id)
				if (!current()) return
				task.value.isUnread = false
			}

			if (lastProject.value) {
				await baseStore.handleSetCurrentProjectIfNotSet(lastProject.value)
			}
		} catch (e) {
			if (!current()) return
			const status = (e as {response?: {status?: number}})?.response?.status
			// 403 means the task exists but is not visible to us; treat it like
			// a 404 so we route away instead of rendering an empty task shell.
			if (status === 404 || status === 403) {
				taskNotFound.value = true
				if (isLocalBuild && undoAffectedTaskIds.value.includes(Number(id))) { router.replace({name: 'home'}); return }
				router.replace({name: 'not-found'})
				return
			}

			if (!detailsLoaded) {
				readFailed.value = true
				return
			}
			error(e)
		}
		if (!current()) return
		visible.value = true
		await nextTick()
		if (!current()) return
		scrollToHeading()
		resolveScrollContainer()
		updateScrollable()
	}, {immediate: true})

type FieldType =
	| 'assignees'
	| 'attachments'
	| 'color'
	| 'dueDate'
	| 'endDate'
	| 'labels'
	| 'moveProject'
	| 'percentDone'
	| 'priority'
	| 'relatedTasks'
	| 'reminders'
	| 'repeatAfter'
	| 'startDate'
	| 'timeTracking'

const activeFields: { [type in FieldType]: boolean } = reactive({
	assignees: false,
	attachments: false,
	color: false,
	dueDate: false,
	endDate: false,
	labels: false,
	moveProject: false,
	percentDone: true,
	priority: false,
	relatedTasks: false,
	reminders: false,
	repeatAfter: false,
	startDate: false,
	timeTracking: false,
})

function setActiveFields() {
	// FIXME: are these lines necessary?
	// task.startDate = task.startDate || null
	// task.endDate = task.endDate || null

	// Set all active fields based on values in the model
	activeFields.assignees = task.value.assignees.length > 0 || Boolean(teamStore.bindingForTask(task.value.id))
	activeFields.attachments = (task.value.attachments ?? []).some(attachment => !isProgressImageAttachment(attachment))
	activeFields.timeTracking = (task.value.timeEntriesCount ?? 0) > 0
	activeFields.dueDate = task.value.dueDate !== null
	activeFields.endDate = task.value.endDate !== null
	activeFields.labels = task.value.labels.length > 0
	activeFields.percentDone = true
	activeFields.priority = isLocalBuild || task.value.priority !== PRIORITIES.UNSET
	activeFields.relatedTasks = Object.keys(task.value.relatedTasks).length > 0
	activeFields.reminders = task.value.reminders.length > 0 || !!reminderError.value || savingReminders.value
	activeFields.repeatAfter = repeatSeconds(task.value.repeatAfter) > 0 || task.value.repeatMode !== TASK_REPEAT_MODES.REPEAT_MODE_DEFAULT
	activeFields.startDate = task.value.startDate !== null
}

watch(() => teamStore.bindingForTask(task.value.id)?.share_id, () => setActiveFields())

const activeFieldElements: { [id in FieldType]: HTMLElement | null } = reactive({
	assignees: null,
	attachments: null,
	color: null,
	dueDate: null,
	endDate: null,
	labels: null,
	moveProject: null,
	percentDone: null,
	priority: null,
	relatedTasks: null,
	reminders: null,
	repeatAfter: null,
	startDate: null,
})

const dueDatePicker = useTemplateRef<InstanceType<typeof Datepicker>>('dueDatePicker')
const startDatePicker = useTemplateRef<InstanceType<typeof Datepicker>>('startDatePicker')
const endDatePicker = useTemplateRef<InstanceType<typeof Datepicker>>('endDatePicker')

function setFieldRef(name: FieldType, e) {
	activeFieldElements[name] = unrefElement(e)
}

function setFieldActive(fieldName: keyof typeof activeFields) {
	activeFields[fieldName] = true
	nextTick(() => {
		let datepicker: InstanceType<typeof Datepicker> | null = null
		switch (fieldName) {
			case 'dueDate':
				datepicker = dueDatePicker.value
				break
			case 'startDate':
				datepicker = startDatePicker.value
				break
			case 'endDate':
				datepicker = endDatePicker.value
				break
		}
		const el: HTMLElement | null = datepicker?.$el ?? activeFieldElements[fieldName]

		if (!el) {
			return
		}

		el.focus()

		// Finish scrolling before the datepicker sheet locks the page.
		scrollIntoView(el, datepicker ? 'instant' : 'smooth')

		datepicker?.open()
	})
}

function openAttachments() {
	activeFields.attachments = true
	nextTick(() => {
		const el = activeFieldElements.attachments
		if (el) {
			scrollIntoView(el)
		}
		attachmentsRef.value?.openFilePicker()
	})
}

function applyTaskText(update: Partial<ITask>) {
	fieldRevision++
	Object.assign(task.value, update)
}

async function saveDetail(
	label: string,
	before: TaskFields,
	after: TaskFields,
	apply: (data: TaskResponse) => void,
	fillEnd = false,
) {
	if (!canWrite.value || savingDetails.has(label)) return false
	const id = task.value.id, session = taskRevision.value
	const current = () => id === props.taskId && id === task.value.id && session === taskRevision.value
	savingDetails.add(label)
	fieldRevision++
	try {
		const {data, conflict} = await saveTaskFields(id, before, after, fillEnd)
		if (!current()) return false
		apply(data)
		taskStore.lastUpdatedTask = new TaskModel(task.value)
		kanbanStore.ensureTaskIsInCorrectBucket(task.value)
		if (conflict) {
			error({message: `其他窗口已修改${label}，已显示最新值，请核对后再操作。`})
			return false
		}
		success({message: t('task.detail.updateSuccess')})
		return true
	} catch (cause) {
		if (current()) error(cause)
		return false
	} finally {
		if (current()) savingDetails.delete(label)
	}
}

const dateFields = {due_date: 'dueDate', start_date: 'startDate', end_date: 'endDate'} as const
const dateLabels = {due_date: '截止日期', start_date: '开始日期', end_date: '结束日期'}
function stageDate(key: DateKey, value: Date | null) {
	const before = dateDrafts[key]?.before ?? task.value[dateFields[key]]?.toISOString() ?? null
	dateDrafts[key] = {before, value}
}
async function saveDate(key: DateKey, clear = false) {
	if (clear) stageDate(key, null)
	const draft = dateDrafts[key]
	if (!draft) return
	delete dateDrafts[key]
	const date = draft.value?.toISOString() ?? null
	if (date === draft.before) return
	const fillEnd = key !== 'end_date' && !!date && !task.value.endDate
	const reminders = task.value.reminders
	await saveDetail(dateLabels[key], {[key]: draft.before}, {[key]: date}, data => {
		task.value[dateFields[key]] = parseDateOrNull(data[key])
		activeFields[dateFields[key]] = !!task.value[dateFields[key]]
		if (fillEnd && !task.value.endDate && !savingDetails.has(dateLabels.end_date) && data.end_date) {
			task.value.endDate = parseDateOrNull(data.end_date)
			activeFields.endDate = !!task.value.endDate
		}
		if (task.value.reminders === reminders && !savingReminders.value && data.reminders) {
			task.value.reminders = new TaskModel(objectToCamelCase({reminders: data.reminders})).reminders
		}
	}, fillEnd)
}

async function saveRepeat(next: Pick<ITask, 'repeatMode' | 'repeatAfter'> | undefined) {
	if (!next) return
	const before = {repeat_mode: task.value.repeatMode, repeat_after: repeatSeconds(task.value.repeatAfter)}
	const after = {repeat_mode: next.repeatMode, repeat_after: repeatSeconds(next.repeatAfter)}
	if (before.repeat_mode === after.repeat_mode && before.repeat_after === after.repeat_after) return
	await saveDetail('重复规则', before, after, data => {
		task.value.repeatMode = (data.repeat_mode ?? 0) as ITask['repeatMode']
		task.value.repeatAfter = parseRepeatAfter(data.repeat_after ?? 0)
		activeFields.repeatAfter = !!(data.repeat_mode || data.repeat_after)
	})
}

async function saveColor() {
	if (savingDetails.has('颜色')) return
	const session = taskRevision.value
	while (session === taskRevision.value && canWrite.value) {
		const before = colorFromHex(task.value.hexColor)
		const selected = colorFromHex(taskColor.value)
		if (before.toLowerCase() === selected.toLowerCase()) return
		const saved = await saveDetail('颜色', {hex_color: before}, {hex_color: selected}, data => {
			task.value.hexColor = data.hex_color ? '#' + colorFromHex(data.hex_color) : ''
		})
		if (session !== taskRevision.value) return
		// Rapid color changes are coalesced while the preceding save is pending.
		if (!saved || selected === colorFromHex(taskColor.value)) {
			taskColor.value = task.value.hexColor
			return
		}
	}
}

useTaskDetailShortcuts({
	task: () => task.value,
	taskTitle: () => taskTitle.value,
	onSave: () => {
		if (!visible.value || task.value.id !== props.taskId) return
		for (const key of Object.keys(dateDrafts) as DateKey[]) void saveDate(key)
	},
})

const showDeleteModal = ref(false)

async function deleteTask() {
	try {
		await taskStore.delete(task.value)
		success({message: isImportedTask.value ? '已从本机移除共享任务' : t('task.detail.deleteSuccess')})
		if (isModal.value) emit('close')
		else router.push({name: 'project.index', params: {projectId: task.value.projectId}})
	} catch (cause) {
		error(cause)
	}
}

async function toggleTaskDone() {
	await saveCompletion(task.value.done ? TASK_STATUSES.TODO : TASK_STATUSES.DONE, true)
}

async function changeProject(project: IProject | null) {
	if (project === null) {
		return
	}
	if (isLocalBuild) {
		const view = project.views.find(view => view.viewKind === 'list') || project.views[0]
		if (!view) {
			error({message: '未找到项目视图，请刷新页面后重试。'})
			return
		}
		const id = task.value.id, session = taskRevision.value
		const current = () => task.value.id === id && taskRevision.value === session
		try {
			await tasksTasktraceMove({
				path: {task: id},
				body: {project_id: project.id, parent_id: 0, before_task_id: 0, project_view_id: view.id},
				headers: undoGroupHeaders(),
				throwOnError: true,
			})
			if (!current()) return
			fieldRevision++
			kanbanStore.removeTaskInBucket(task.value)
			task.value.projectId = project.id
			baseStore.setCurrentProject(project)
			publishTasktraceTaskChanges([{task_id: id, project_id: project.id}])
			success({message: '任务及其子任务已移动到目标项目。'})
		} catch (cause) {
			error(cause)
		}
		return
	}
	const moved = await saveDetail('任务所属项目', {project_id: task.value.projectId}, {project_id: project.id}, data => {
		kanbanStore.removeTaskInBucket(task.value)
		task.value.projectId = data.project_id ?? task.value.projectId
		if (data.identifier !== undefined) task.value.identifier = data.identifier
		if (data.index !== undefined) task.value.index = data.index
	})
	if (moved) baseStore.setCurrentProject(project)
}

async function toggleFavorite() {
	const session = taskRevision.value
	const saved = await saveDetail('收藏状态', {is_favorite: task.value.isFavorite}, {is_favorite: !task.value.isFavorite}, data => {
		task.value.isFavorite = !!data.is_favorite
	})
	if (saved && session === taskRevision.value) await projectStore.loadAllProjects()
}

async function duplicateCurrentTask() {
	const duplicatedTask = await taskStore.duplicateTask(task.value.id)
	if (duplicatedTask) {
		success({message: t('task.detail.duplicateSuccess')})
		router.push({
			name: 'task.detail',
			params: {id: duplicatedTask.id},
		})
	}
}

async function setTaskStatus(event: Event) {
	const select = event.target as HTMLSelectElement
	const status = select.value
	select.value = task.value.status
	if (isTaskStatus(status)) await saveCompletion(status)
}

async function saveReminders(next: ITask['reminders']) {
	if (!canWrite.value || savingReminders.value) return
	const id = task.value.id, revision = taskRevision.value
	const current = () => id === props.taskId && id === task.value.id && revision === taskRevision.value
	savingReminders.value = true
	reminderError.value = ''
	fieldRevision++
	try {
		const result = await saveTaskReminders(id, task.value.reminders, next)
		invalidateCachedTask(id)
		if (!current()) return
		task.value.reminders = result.reminders
		reminderError.value = result.error
		taskStore.lastUpdatedTask = new TaskModel(task.value)
		kanbanStore.ensureTaskIsInCorrectBucket(task.value)
		if (!result.error) success({message: t('task.detail.updateSuccess')})
	} catch (cause) {
		if (!current()) return
		// Reset the editor's private list to the last confirmed state.
		task.value.reminders = [...task.value.reminders]
		const {status, detail} = taskSaveProblem(cause)
		reminderError.value = status === 403 ? '提醒保存失败，当前没有写入权限。' : '提醒保存结果未确认，请刷新后核对。' + detail
	} finally {
		if (current()) {
			savingReminders.value = false
			activeFields.reminders = task.value.reminders.length > 0 || !!reminderError.value
		}
	}
}

async function setPriority(priority: number) {
	if (!canSetPriority.value || savingPriority.value) return
	if (!isLocalBuild) return saveDetail('优先级', {priority: task.value.priority}, {priority}, data => {
		task.value.priority = (data.priority ?? priority) as Priority
	})
	const id = task.value.id, session = taskRevision.value
	savingPriority.value = true
	fieldRevision++
	try {
		// Only send the personal field. A stale task snapshot must not overwrite
		// a collaborator's progress or accidentally require shared-content writes.
		const result = await tasksPersonalPriorityUpdate({path: {task: id}, body: {priority: tasktracePriorityNumber(priority)}, headers: undoGroupHeaders()})
		if (task.value.id !== id || session !== taskRevision.value) return
		task.value.priority = (result.data.stored_priority ?? priority) as Priority
		taskStore.lastUpdatedTask = new TaskModel(task.value)
		kanbanStore.ensureTaskIsInCorrectBucket(task.value)
		success({message: t('task.detail.updateSuccess')})
	} catch (cause) {
		error(cause)
	} finally { if (session === taskRevision.value) savingPriority.value = false }
}

async function setPercentDone(percentDone: number) {
	await saveCompletion(percentDone)
}

async function saveCompletion(value: number | TaskStatus, toggle = false) {
	if (!canWrite.value || savingCompletion.value) return
	const id = task.value.id, session = taskRevision.value
	const current = () => id === props.taskId && id === task.value.id && session === taskRevision.value
	const percent = typeof value === 'number'
	const label = percent ? '完成度' : '任务状态'
	const original = percent ? task.value.percentDone : task.value.status
	if (original === value) return
	const path = percent ? '/percent_done' : '/status'
	const body: JsonPatchOp[] = [{op: 'test', path, value: original}]
	const {doneAt, dueDate, startDate, endDate, reminders, repeatAfter} = task.value
	const repeating = value === TASK_STATUSES.DONE && (task.value.repeatMode === TASK_REPEAT_MODES.REPEAT_MODE_MONTH
		|| (typeof repeatAfter === 'number' ? repeatAfter : repeatAfter.amount) > 0)
	const read = () => withTaskSaveDeadline(signal => tasksRead({path: {task: id}, signal}))
	savingCompletion.value = label
	fieldRevision++
	try {
		let data: TaskResponse
		let conflict = false
		try {
			// Completing a repeating task resets its status, so test the occurrence too.
			if (repeating) {
				const {data} = await read()
				if (!current()) return
				const latest = parseDateOrNull(data.done_at)
				if (Math.floor((latest?.getTime() || 0) / 1000) !== Math.floor((doneAt?.getTime() || 0) / 1000)) {
					throw Object.assign(new Error('周期任务已更新'), {status: 422})
				}
				body.push({op: 'test', path: '/done_at', value: data.done_at})
			}
			body.push({op: 'replace', path, value})
			const response = await withTaskSaveDeadline(signal => patchTasksRead({path: {task: id}, body, headers: undoGroupHeaders(), signal}))
			data = response.data
		} catch (cause) {
			const {status} = taskSaveProblem(cause)
			if (status !== 422 && status !== 409 && status !== 412 && !transientTaskSaveFailure(cause)) throw cause
			data = (await read()).data
			conflict = (percent ? data.percent_done : data.status) !== value
		}
		invalidateCachedTask(id)
		if (!current()) return
		if (percent) {
			task.value.percentDone = data.percent_done ?? 0
		} else {
			const actual = new TaskModel(objectToCamelCase({...data, reminders: data.reminders ?? []}))
			task.value.status = actual.status
			task.value.done = actual.done
			task.value.doneAt = actual.doneAt
			if (repeating && !actual.done) {
				if (task.value.dueDate === dueDate) task.value.dueDate = actual.dueDate
				if (task.value.startDate === startDate) task.value.startDate = actual.startDate
				if (task.value.endDate === endDate) task.value.endDate = actual.endDate
				if (task.value.reminders === reminders && !savingReminders.value) task.value.reminders = actual.reminders
			}
		}
		taskStore.lastUpdatedTask = new TaskModel(task.value)
		kanbanStore.ensureTaskIsInCorrectBucket(task.value)
		if (conflict) {
			error({message: label + '未保存，可能已在其他地方修改，已加载最新值，请核对后重试。'})
			return
		}
		if (value === TASK_STATUSES.DONE) playPopSound()
		const actions: MessageAction[] = toggle && task.value.status === value
			? [{title: t('task.undo'), callback: async () => {
				if (current() && task.value.status === value) await toggleTaskDone()
			}}]
			: []
		success({message: t('task.detail.updateSuccess')}, actions)
	} catch (cause) {
		if (current()) error(cause)
	} finally {
		if (current()) savingCompletion.value = ''
	}
}

async function removeRepeatAfter() {
	await saveRepeat({repeatMode: TASK_REPEAT_MODES.REPEAT_MODE_DEFAULT, repeatAfter: 0})
}

function setRelatedTasksActive() {
	setFieldActive('relatedTasks')

	// If the related tasks are already available, show the form again
	const el = activeFieldElements['relatedTasks']
	if (!el) {
		return
	}
	for (const child of Array.from(el.children)) {
		if ((child as HTMLElement).id === 'showRelatedTasksFormButton') {
			(child as HTMLElement).click()
			break
		}
	}
}
</script>

<style lang="scss" scoped>
.task-view-container {
	// simulate sass lighten($primary, 30) by increasing lightness 30% to 73%
	--primary-light: hsla(var(--primary-h), var(--primary-s), 73%, var(--primary-a));
	padding-block-end: 0;

	@media screen and (min-width: $desktop) {
		padding-block-end: 1rem;
	}
}

.task-view {
	padding-block-start: 1rem;
	padding-inline: .5rem;
	background-color: var(--site-background);

	@media screen and (min-width: $desktop) {
		padding: 1rem;
	}
}

.is-modal .task-view {
	border-radius: $radius;
	padding: 1rem;
	color: var(--text);
	background-color: var(--site-background) !important;

	@media screen and (width <= calc(#{$desktop} + 1px)) {
		border-radius: 0;
	}
}

.task-view * {
	transition: opacity 50ms ease;
}

.is-loading .task-view * {
	opacity: 0;
}


.subtitle {
	color: var(--grey-500);
	margin-block-end: 1rem;

	a {
		color: var(--grey-800);
	}
}

h2 .button {
	vertical-align: middle;
}

.icon.is-grey {
	color: var(--grey-400);
}

.date-input {
	display: flex;
	align-items: center;
}

.remove {
	color: var(--danger);
	vertical-align: middle;
	padding-inline-start: .5rem;
	line-height: 1;
}

:deep(.datepicker) {
	inline-size: 100%;

	.show {
		color: var(--text);
		padding: .25rem .5rem;
		transition: background-color $transition;
		border-radius: $radius;
		display: block;
		margin: .1rem 0;
		inline-size: 100%;
		text-align: start;

		&:hover {
			background: var(--white);
		}
	}

	&.disabled .show:hover {
		background: transparent;
	}
}

.details {
	padding-block-end: 0.75rem;
	flex-flow: row wrap;
	margin-block-end: 0;

	.detail-title {
		display: block;
		color: var(--grey-400);
	}

	.none {
		font-style: italic;
	}

	// Break after the 2nd element
	.column:nth-child(2n) {
		page-break-after: always; // CSS 2.1 syntax
		break-after: always; // New syntax
	}

}

// Keep the three related controls aligned, regardless of optional task fields.
.task-core-fields {
	display: grid;
	grid-template-columns: repeat(auto-fit, minmax(min(100%, 10rem), 1fr));
	align-items: start;
	gap: .75rem 1rem;

	.task-core-field {
		min-inline-size: 0;
	}

	.detail-title {
		margin-block-end: .375rem;
	}

	:deep(.select),
	:deep(select) {
		inline-size: 100%;
		block-size: 2.5rem;
	}
}

.details.labels-list,
.assignees {
	:deep(.multiselect) {
		.input-wrapper {
			&:not(:focus-within, :hover) {
				background: transparent;
				border-color: transparent;
			}
		}
	}
}

:deep(.details),
:deep(.heading) {
	.input:not(.has-defaults),
	.textarea,
	.select:not(.has-defaults) select {
		cursor: pointer;
		transition: all $transition-duration;

		&::placeholder {
			color: var(--text-light);
			opacity: 1;
			font-style: italic;
		}

		&:not(:disabled) {
			&:hover,
			&:active,
			&:focus {
				background: var(--scheme-main);
				border-color: var(--border);
				cursor: text;
			}

			&:hover,
			&:active {
				cursor: text;
				border-color: var(--link)
			}
		}
	}

	.select:not(.has-defaults):after {
		opacity: 0;
	}

	.select:not(.has-defaults):hover:after {
		opacity: 1;
	}
}

.attachments {
	margin-block-end: 0;

	table tr:last-child td {
		border-inline-end: none;
	}
}

.action-buttons {
	@media screen and (min-width: $tablet) {
		position: sticky;
		inset-block-start: $navbar-height + 1.5rem;
		align-self: flex-start;
	}

	.button,
	:deep(.task-markdown-export-trigger) {
		inline-size: 100%;
		margin-block-end: .5rem;
		justify-content: left;

		&.has-light-text {
			color: var(--white);
		}

		&.button--mark-done {
			background-color: transparent;
			box-shadow: none;

			// bright brand green with fixed dark text passes contrast in both themes
			&.is-pending {
				background-color: var(--success);
				color: hsl(215, 27.9%, 16.9%);

				&:hover,
				&:focus {
					filter: brightness(1.05);
				}
			}
		}
	}
}

// keep the title clear of the modal's fixed close button
.is-modal .heading {
	@media screen and (min-width: $tablet) and (max-width: $desktop) {
		padding-inline-end: 3.5rem;
	}
}

.is-modal .action-buttons {
	// we need same top margin for the modal close button 
	@media screen and (min-width: $tablet) {
		inset-block-start: 6.5rem;
	}
	// this is the moment when the fixed close button is outside the modal
	// => we can fill up the space again
	@media screen and (width >= calc(#{$desktop} + 84px)) {
		inset-block-start: 0;
	}
}

.checklist-summary {
	padding-inline-start: .25rem;
}

.detail-content {
	@media print {
		inline-size: 100% !important;
	}
}

.action-heading {
	text-transform: uppercase;
	color: var(--grey-700);
	font-size: .75rem;
	font-weight: 700;
	margin: .5rem 0;
	display: block;
}

.scroll-to-comments-button {
	position: fixed;
	// Position above the keyboard shortcuts button (which is at bottom: calc(1rem - 4px))
	inset-block-end: 2.5rem;
	inset-inline-end: .75rem;
	z-index: 10;
	inline-size: 2rem;
	block-size: 2rem;
	border-radius: 100%;
	display: flex;
	align-items: center;
	justify-content: center;
	padding: 0;
	background-color: var(--site-background);
	border: 1px solid var(--grey-300);
	color: var(--grey-500);
	box-shadow: 0 2px 8px rgba(0, 0, 0, 0.15);
	transition: all $transition;

	&:hover {
		background-color: var(--grey-100);
		color: var(--grey-700);
	}

	@media screen and (max-width: $tablet) {
		// Hide on mobile since keyboard shortcuts button is also hidden
		display: none;
	}
}
</style>

<style lang="scss">
// global style to override position when the modal task detail is active
.modal-content .scroll-to-comments-button {
	inset-block-end: .75rem;
	inset-inline-end: 1rem;
}

// the task card spans the full width here, so the modal's white close button sits on it instead of the scrim
@media screen and (min-width: $tablet) and (max-width: $desktop) {
	.modal-dialog:has(.task-view-container.is-modal) .modal-container > .close {
		color: var(--text);
	}
}
</style>
