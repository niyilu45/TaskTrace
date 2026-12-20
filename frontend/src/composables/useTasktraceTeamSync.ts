import {computed, ref} from 'vue'
import {useTasktraceTeamStore} from '@/stores/tasktraceTeam'
import {getErrorText} from '@/message'

// Synchronize saved collaboration data without re-mounting the project or its editors.
export function useTasktraceTeamSync() {
	const teamStore = useTasktraceTeamStore()
	const syncing = ref(false)
	const syncMessage = ref('')
	const summary = ref<{shares: Set<string>, failures: string[]}>()
	const syncDetails = computed(() => {
		const result = summary.value
		if (!result) return []
		// Failures describe the manual attempt. Conflicts can be resolved by
		// another member while the result is still on screen.
		const conflicts = (teamStore.status.bindings ?? [])
			.filter(binding => binding.share_id && result.shares.has(binding.share_id))
			.reduce((count, binding) => count + (binding.conflicts?.length ?? 0), 0)
		return conflicts ? [...result.failures, `有 ${conflicts} 项冲突待处理，请打开通知查看差异。`] : result.failures
	})

	async function syncNow() {
		if (syncing.value) return
		syncing.value = true
		syncMessage.value = '正在与团队共享目录同步…'
		summary.value = undefined
		try {
			const result = await teamStore.sync()
			if (result.enabled !== true) {
				syncMessage.value = '协作同步不可用，请检查本机协作设置。'
				return
			}
			const bindings = result.bindings ?? []
			const failed = bindings.filter(binding => binding.last_error?.trim())
			summary.value = {
				shares: new Set(bindings.flatMap(binding => binding.share_id ? [binding.share_id] : [])),
				failures: failed.map(binding => `${binding.root_task_title || `任务 #${binding.root_task_id}`}：${binding.last_error}`),
			}
			if (!bindings.length) {
				syncMessage.value = '当前没有需要同步的协作任务。'
			} else if (failed.length) {
				syncMessage.value = `同步未全部完成：${failed.length} / ${bindings.length} 项协作任务同步失败，请查看下方原因后重试。`
			} else {
				syncMessage.value = `本机与共享目录同步完成，共 ${bindings.length} 项协作任务。`
			}
		} catch (cause) {
			syncMessage.value = `同步未完成：${getErrorText(cause)}`
		} finally {
			syncing.value = false
		}
	}

	return {syncing, syncMessage, syncDetails, syncNow}
}
