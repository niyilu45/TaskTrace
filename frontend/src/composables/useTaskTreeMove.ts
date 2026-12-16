import {onBeforeUnmount} from 'vue'
import {tasksTasktraceMove, type TasksTasktraceMoveData} from '@/client/generated'
import {taskSaveProblem} from '@/helpers/taskSave'
import {getErrorText} from '@/message'
import type {ITask} from '@/modelTypes/ITask'

type MoveRequest = Pick<TasksTasktraceMoveData, 'body' | 'path'> & {throwOnError?: true}

function taskLabel(task: ITask) {
	const title = (task.title || '').replace(/\s+/g, ' ').trim()
	return `“${title.length > 70 ? title.slice(0, 70) + '…' : title}” (#${task.id})`
}

export function taskMoveErrorText(cause: unknown) {
	const {code, detail} = taskSaveProblem(cause)
	if ((code === 4091 || code === 4100) && detail) return detail
	return getErrorText(cause) || '任务移动失败，请检查编辑权限和任务层级。'
}

export function useTaskTreeMove(getTasks: () => ITask[], currentView?: () => number) {
	let disposed = false
	onBeforeUnmount(() => { disposed = true })

	return async function move(request: MoveRequest): Promise<boolean> {
		try {
			await tasksTasktraceMove(request)
		} catch (cause) {
			const {code, status} = taskSaveProblem(cause)
			if (status !== 409 || code !== 4100 || !request.body.parent_id) throw cause
			// Drag state is cleared on pointer release. Check the original IDs against
			// the still-open view and scope consent to this single request.
			if (disposed || (currentView && currentView() !== request.body.project_view_id)) return false
			const tasks = getTasks()
			const source = tasks.find(task => task.id === request.path.task)
			const parent = tasks.find(task => task.id === request.body.parent_id)
			if (!source || !parent) return false
			if (!window.confirm(`将${taskLabel(source)}移到${taskLabel(parent)}下后，目标协作成员将能查看此任务和全部子任务的内容，包括每日进展、评论、遗留事项及附件。\n\n确定共享并移动吗？取消将保留原位置和共享范围。`)) return false
			await tasksTasktraceMove({...request, headers: {'X-TaskTrace-Confirm-Share': true}})
		}
		return true
	}
}
