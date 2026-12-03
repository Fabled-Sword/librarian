<!--
	"Part _ of _" and Save: the answer to a card asking whether a copy is one
	part of a book sold in parts. Both numbers are needed here. A copy that is
	the whole book is answered by the card's Dismiss, not by blanks.
-->
<script lang="ts">
	import { PART_FORMAT, typedPart, type Part } from '#lib/part.ts';

	let { busy = false, onanswer }: { busy?: boolean; onanswer: (part: Part) => void } = $props();

	let index = $state('');
	let count = $state('');
	let error = $state('');

	function save(e: SubmitEvent) {
		e.preventDefault();
		const part = typedPart(index, count);
		if (!part) {
			error = PART_FORMAT;
			return;
		}
		if (!part.index || !part.count) {
			error = 'Say which part it is and how many there are: part 2 of 3.';
			return;
		}
		error = '';
		onanswer(part);
	}
</script>

<form class="part" onsubmit={save}>
	<span>Part</span>
	<input
		class="fs-input pos"
		aria-label="Part number"
		inputmode="numeric"
		bind:value={index}
		placeholder="#"
	/>
	<span>of</span>
	<input
		class="fs-input pos"
		aria-label="Number of parts"
		inputmode="numeric"
		bind:value={count}
		placeholder="#"
	/>
	<button class="fs-btn fs-btn--compact" type="submit" disabled={busy}>Save part</button>
</form>
{#if error}
	<p class="fs-form-error" role="alert">{error}</p>
{/if}

<style>
	.part {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-2);
		align-items: center;
	}
	.pos {
		flex: 0 0 4rem;
		min-width: 0;
	}
</style>
