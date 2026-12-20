import {editorContentSignature} from './editorContentSignature'
import {attachmentImageKey} from './tasktraceImages'

// Independent additions keep the published order. A retry may already see
// the whole addition within a longer sequence. Partial overlap is ambiguous.
function additions<T>(live: T[], mine: T[], key: (item: T) => string) {
	if (!mine.length) return live
	if (!live.length) return mine
	const includes = (all: T[], part: T[]) => {
		const start = all.findIndex(item => key(item) === key(part[0]))
		return start >= 0 && start + part.length <= all.length && part.every((item, i) => key(item) === key(all[start + i]))
	}
	if (includes(live, mine)) return live
	if (includes(mine, live)) return mine
	const seen = new Set(live.map(key))
	if (mine.some(item => seen.has(key(item)))) return
	return [...live, ...mine]
}

// Only combine competing gallery changes when neither writer removed,
// replaced or reordered any picture seen at the start of the edit.
export function mergeOutstandingPictures<T>(base: string[], mine: T[], live: T[], key: (item: T) => string) {
	if (base.length > mine.length || base.length > live.length ||
		base.some((id, i) => id !== key(mine[i]) || id !== key(live[i]))) return
	const extra = additions(live.slice(base.length), mine.slice(base.length), key)
	if (extra) return [...live.slice(0, base.length), ...extra]
}

type Block = {key: string, element: Element}
const blockKey = (block: Block) => block.key
const imageKey = (image: Element) => attachmentImageKey(image.getAttribute('data-tasktrace-src') || image.getAttribute('data-src') || image.getAttribute('src') || '')

function blocks(html: string, signature: string) {
	const raw = document.createElement('template'), canonical = document.createElement('template')
	raw.innerHTML = html
	canonical.innerHTML = signature
	const elements = Array.from(raw.content.children)
	if (!elements.length || elements.length !== canonical.content.children.length ||
		Array.from(raw.content.childNodes).some(node => node.nodeType !== Node.ELEMENT_NODE && node.textContent?.trim())) return
	const result = elements.map((element, i) => ({element, key: canonical.content.children[i].outerHTML}))
	if (new Set(result.map(blockKey)).size !== result.length || elements.some(element => !element.matches('p,img'))) return
	return result
}

// Odd slots correspond to original paragraphs. Even slots hold insertions
// between them. Unique, ordered anchors separate independent replacements.
function align(base: Block[], branch: Block[]) {
	const positions = new Map(base.map((block, i) => [block.key, i]))
	const slots = Array.from({length: base.length * 2 + 1}, (): Block[] => [])
	let from = 0, next = 0
	for (let i = 0; i <= branch.length; i++) {
		const at = i === branch.length ? base.length : positions.get(branch[i].key)
		if (at === undefined) continue
		if (at < from) return
		if (at === from) slots[2 * from] = branch.slice(next, i)
		else if (i !== next) {
			if (at - from !== i - next) return
			for (let j = from; j < at; j++) slots[2 * j + 1] = [branch[next + j - from]]
		}
		if (at < base.length) slots[2 * at + 1] = [branch[i]]
		from = at + 1
		next = i + 1
	}
	return slots
}

function inlineParts(element: Element) {
	if (element.tagName !== 'P') return
	const before: Element[] = [], after: Element[] = []
	let text: string | undefined
	for (const node of element.childNodes) {
		if (node instanceof Element && node.tagName === 'IMG') (text === undefined ? before : after).push(node)
		else if (node.nodeType === Node.TEXT_NODE && text === undefined) text = node.textContent || ''
		else return
	}
	if (text?.trim()) return {before, after, text, shell: element.cloneNode(false) as Element}
}

// An image anchored to a word inside the paragraph cannot be moved safely.
// Only the two edges of an originally plain paragraph have stable positions.
function mergeInline(base: Block, mine: Block, live: Block) {
	const original = inlineParts(base.element), local = inlineParts(mine.element), current = inlineParts(live.element)
	if (!original || !local || !current || original.before.length || original.after.length ||
		original.shell.outerHTML !== local.shell.outerHTML || original.shell.outerHTML !== current.shell.outerHTML) return
	if (local.text !== original.text && current.text !== original.text && local.text !== current.text) return
	const before = additions(current.before, local.before, imageKey)
	const after = additions(current.after, local.after, imageKey)
	if (!before || !after) return
	original.shell.append(...before, local.text === original.text ? current.text : local.text, ...after)
	return original.shell
}

// Reuse the paragraph alignment for plain lines in a shared note or day.
// Track the original image and text slots across all drafts so a move
// cannot be mistaken for an independent deletion and insertion.
export function mergeIndependentLines(base: string, choices: string[][], mergeCaptions = false) {
	if (!base.includes('<br>') && !choices.some(group => group[0]?.includes('<br>'))) return
	const inputs = [base, ...choices.map(group => group.length === 1 ? group[0] : '')]
	const positions = new Map<string, number>()
	let shell: Element | undefined
	let source: Block[] | undefined
	let original: Block[][] | undefined
	let result: Block[][] | undefined
	for (const input of inputs) {
		const {body} = new DOMParser().parseFromString(input, 'text/html')
		const p = body.firstElementChild
		if (p?.tagName !== 'P' || body.childNodes.length !== 1) return
		const wrapper = p.cloneNode(false) as Element
		shell ??= wrapper
		if (wrapper.outerHTML !== shell.outerHTML) return
		const lines = [document.createElement('p')]
		for (const node of [...p.childNodes]) {
			if (node instanceof Element && node.tagName === 'BR' && !node.hasAttributes()) {
				lines.push(document.createElement('p'))
			} else if (node.nodeType === Node.TEXT_NODE || (node instanceof Element && node.tagName === 'IMG' && imageKey(node))) {
				lines[lines.length - 1].append(node)
			} else return
		}
		const items = lines.map(element => ({element, key: element.outerHTML}))
		if (new Set(items.map(blockKey)).size !== items.length) return
		source ??= items
		const slots = align(source, items)
		if (!slots) return
		original ??= slots
		result ??= [...slots]
		for (const [i, slot] of slots.entries()) {
			for (const line of slot) {
				const keys = [line.key, ...Array.from(line.element.querySelectorAll('img'), image => 'img:' + imageKey(image))]
				for (const key of keys) {
					if (positions.has(key) && positions.get(key) !== i) return
					positions.set(key, i)
				}
			}
			const previous = original[i].map(blockKey).join('')
			const next = slot.map(blockKey).join('')
			const current = result[i].map(blockKey).join('')
			if (next === previous || next === current) continue
			if (current === previous) {
				result[i] = slot
				continue
			}
			// The note editor can preserve a picture alongside a corrected
			// caption even if a different line was added or removed.
			if (mergeCaptions && i % 2 === 1 && slot.length && result[i].length) {
				const line = mergeInline(original[i][0], slot[0], result[i][0])
				if (!line) return
				result[i] = [{element: line, key: line.outerHTML}]
				continue
			}
			// Append/prepend complete runs only. An insertion in the
			// middle could belong to either of the surrounding lines.
			if (i !== 0 && i !== slots.length - 1) return
			const combined = additions(result[i], slot, blockKey)
			if (!combined || combined.some(({element}) => !element.textContent?.trim() && !element.querySelector('img'))) return
			const photos = combined.flatMap(({element}) => Array.from(element.querySelectorAll('img'), imageKey))
			if (new Set(photos).size !== photos.length) return
			result[i] = combined
		}
	}
	if (!shell || !result) return
	for (const [i, line] of result.flat().entries()) {
		if (i) shell.append(document.createElement('br'))
		shell.append(...line.element.childNodes)
	}
	if (shell.textContent?.trim() || shell.querySelector('img')) return shell.outerHTML
}

export function mergeOutstandingNote(base: string, mine: string, live: string): string | undefined {
	if (mine === base || mine === live) return live
	if (live === base) return mine
	const original = editorContentSignature(base), proposed = editorContentSignature(mine), current = editorContentSignature(live)
	if (proposed === original || proposed === current) return live
	if (original === current) return mine
	const source = blocks(base, original), local = blocks(mine, proposed), latest = blocks(live, current)
	if (!source || !local || !latest) return
	const left = align(source, local), right = align(source, latest)
	if (!left || !right) return

	const output: string[] = []
	for (let i = 0; i < left.length; i++) {
		if (i % 2 === 0) {
			const inserted = additions(right[i], left[i], blockKey)
			if (!inserted) return
			for (const block of inserted) output.push(block.element.outerHTML)
			continue
		}
		const old = source[(i - 1) / 2], a = left[i][0], b = right[i][0]
		if (a?.key === old.key || a?.key === b?.key) {
			if (b) output.push(b.element.outerHTML)
		} else if (b?.key === old.key) {
			if (a) output.push(a.element.outerHTML)
		} else {
			const merged = a && b && (mergeInline(old, a, b)?.outerHTML ||
				mergeIndependentLines(old.element.outerHTML, [[b.element.outerHTML], [a.element.outerHTML]], true))
			if (!merged) return
			output.push(merged)
		}
	}
	// A duplicated paragraph or picture can indicate a move between slots.
	// Never silently drop one occurrence or remove all surviving content.
	const result = output.join('')
	const check = document.createElement('template')
	check.innerHTML = result
	const images = Array.from(check.content.querySelectorAll('img'), imageKey)
	if (!result || new Set(images).size !== images.length || !blocks(result, editorContentSignature(result))) return
	return result
}
