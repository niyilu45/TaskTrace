<template>
	<details
		class="progress-reference"
		open
	>
		<summary>当天进展已在其他窗口修改，请核对最新内容</summary>
		<ReadonlyRichText
			v-if="source"
			:html="source"
		/>
		<p v-else>
			这条进展已被删除。
		</p>
		<button
			type="button"
			class="button is-small"
			:disabled="disabled"
			@click="emit('accept')"
		>
			已核对，保留我的输入继续编辑
		</button>
	</details>
</template>

<script setup lang="ts">
import ReadonlyRichText from './ReadonlyRichText.vue'

defineProps<{source: string, disabled: boolean}>()
const emit = defineEmits<{accept: []}>()
</script>
