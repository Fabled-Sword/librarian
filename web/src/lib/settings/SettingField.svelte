<script lang="ts">
	import StatusChip from '#lib/StatusChip.svelte';
	import HelpTip from '#lib/HelpTip.svelte';
	import NumberStepper from '#lib/NumberStepper.svelte';
	// One tunable, editable. Extracted from General so the Email tab renders the
	// same control for the same setting rather than growing a second editor that
	// validates differently and reports errors in a different place.
	//
	// The control is chosen by `kind`, which comes from the same Go registry
	// that validates the write — so the field and its validation cannot
	// disagree about what the value accepts.

	// SHAPED TO ITS VALUE: a row, with its name on the left and the control
	// on the right.
	//
	// ONE LINE A SETTING: the explanation, its bounds and its default are behind a (?).
	// What it does to FILES is not — a warning stays in sight under the
	// control, because it is what somebody must read before changing it. A switch is a switch
	// and saves when flipped; a time or a count is a short box whose Save
	// appears once it has been changed.
	import { untrack } from 'svelte';
	import { api, fieldsOf, messageFor } from '#lib/api.ts';
	import type { Setting } from './types';

	let {
		setting,
		reload,
		onsaved,
		onerror
	}: {
		setting: Setting;
		reload: () => Promise<void>;
		onsaved?: () => void | Promise<void>;
		onerror?: (message: string) => void;
	} = $props();

	// A secret's value never comes back from the server, so it cannot be
	// round-tripped like the others: the field starts empty and saving means
	// replacing. Everything else edits the loaded row directly.
	let secretDraft = $state('');
	let busy = $state(false);
	let fieldError = $state('');

	// The server SAYS so. Inferring it from the key name would silently stop
	// working the first time a secret is called something unexpected, and the
	// failure mode is a password rendered in a text input.
	const secret = $derived(setting.secret);

	// The field's own draft, never the row it was handed: what the server last
	// said stays on the row, so Save shows only for a real change. Re-seeded
	// whenever a reload hands over a new row, not as the box is typed in.
	let draft = $state('');
	$effect.pre(() => {
		const row = setting;
		untrack(() => (draft = row.value));
	});
	const dirty = $derived(secret ? secretDraft !== '' : draft !== setting.value);

	async function save(value = draft) {
		busy = true;
		fieldError = '';
		try {
			await api.put(`/api/settings/${setting.key}`, {
				value: secret ? secretDraft : value
			});
			secretDraft = '';
			await reload();
			await onsaved?.();
		} catch (err) {
			const value = fieldsOf(err)?.value;
			if (value) fieldError = value;
			else onerror?.(messageFor(err, `Could not save ${setting.label}.`));
		} finally {
			busy = false;
		}
	}

	async function reset() {
		busy = true;
		fieldError = '';
		try {
			await api.del(`/api/settings/${setting.key}`);
			secretDraft = '';
			await reload();
			await onsaved?.();
		} catch (err) {
			onerror?.(messageFor(err, `Could not reset ${setting.label}.`));
		} finally {
			busy = false;
		}
	}

	async function flip() {
		const next = draft === 'true' ? 'false' : 'true';
		draft = next;
		await save(next);
	}

	// The draft is the server's string; the stepper holds a number. An empty
	// box is an empty draft, so Save shows and the server says what is wrong.
	const numeric = {
		get: () => (draft.trim() === '' ? null : Number(draft)),
		set: (v: number | null | undefined) => (draft = v == null || Number.isNaN(v) ? '' : String(v))
	};
	// A fraction between 0 and 1 moves by 0.05, a larger one by a half.
	const floatStep = $derived(Number(setting.max ?? '') <= 1 ? 0.05 : 0.5);

	// Short for a count or a time, wider for an address or a name.
	const narrow = $derived(['duration', 'int', 'float'].includes(setting.kind));

	const bounds = $derived(
		setting.min && setting.max
			? `Between ${setting.min} and ${setting.max}.`
			: setting.min
				? `At least ${setting.min}.`
				: setting.max
					? `At most ${setting.max}.`
					: ''
	);
</script>

<div class="row">
	<div class="name">
		<label for={setting.key}>{setting.label}</label>
		{#if setting.help || bounds || (!setting.is_default && !secret)}
			<HelpTip label={setting.label}>
				{setting.help}
				{#if bounds}<em>{bounds}</em>{/if}
				{#if !setting.is_default && !secret}
					Default is <code class="fs-code-inline">{setting.default}</code>{#if setting.updated_by},
						changed by {setting.updated_by}{/if}.
				{/if}
			</HelpTip>
		{/if}
		{#if !setting.is_default && !secret}<StatusChip>changed</StatusChip>{/if}
		{#if secret && setting.has_value}<StatusChip tone="ok">configured</StatusChip>{/if}
	</div>

	<div class="control">
		{#if setting.kind === 'bool' && !secret}
			<button
				id={setting.key}
				class="switch"
				role="switch"
				aria-checked={draft === 'true'}
				disabled={busy}
				onclick={flip}
			>
				<span class="knob"></span>
				<span class="state">{draft === 'true' ? 'On' : 'Off'}</span>
			</button>
		{:else}
			{#if secret}
				<input
					id={setting.key}
					class="fs-input wide"
					type="password"
					autocomplete="off"
					placeholder={setting.has_value ? 'Paste a new value to replace it' : ''}
					bind:value={secretDraft}
				/>
			{:else if setting.kind === 'enum'}
				<select id={setting.key} class="fs-input" bind:value={draft}>
					{#each setting.options ?? [] as option (option)}
						<option value={option}>{option}</option>
					{/each}
				</select>
			{:else if setting.kind === 'int' || setting.kind === 'float'}
				<NumberStepper
					id={setting.key}
					label={setting.label}
					min={setting.min}
					max={setting.max}
					step={setting.kind === 'float' ? floatStep : 1}
					bind:value={numeric.get, numeric.set}
				/>
			{:else if setting.kind === 'url'}
				<input
					id={setting.key}
					class="fs-input wide"
					type="url"
					placeholder="https://library.example.com"
					bind:value={draft}
				/>
			{:else}
				<input
					id={setting.key}
					class="fs-input"
					class:short={narrow}
					class:wide={!narrow}
					bind:value={draft}
				/>
			{/if}
			{#if dirty}
				<button class="fs-btn fs-btn--compact" disabled={busy} onclick={() => save()}>
					{busy ? 'Saving…' : 'Save'}
				</button>
			{/if}
		{/if}
		{#if !setting.is_default}
			<button class="fs-btn fs-btn--ghost fs-btn--compact" disabled={busy} onclick={reset}>
				Reset
			</button>
		{/if}
	</div>
	{#if fieldError}
		<p class="below fs-field-error">{fieldError}</p>
	{/if}
	{#if setting.warning}
		<p class="below fs-tone--warn">{setting.warning}</p>
	{/if}
</div>

<style>
	.row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--fs-space-2) var(--fs-space-4);
		padding: var(--fs-space-2) var(--fs-space-4);
	}
	.name {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--fs-space-2);
		flex: 1 1 16rem;
		min-width: 0;
	}
	label {
		font-weight: var(--fs-weight-medium);
		color: var(--fs-text-primary);
	}
	.below {
		flex-basis: 100%;
		margin: 0;
		font-size: var(--fs-size-body-sm);
	}
	.control {
		display: flex;
		align-items: center;
		gap: var(--fs-space-2);
		flex: 0 0 auto;
		min-height: 2.25rem;
	}
	.short {
		width: 8rem;
	}
	.wide {
		width: 18rem;
		max-width: 100%;
	}
	.switch {
		display: inline-flex;
		align-items: center;
		gap: var(--fs-space-2);
		padding: 0;
		border: 0;
		background: none;
		font: inherit;
		color: var(--fs-text-secondary);
		cursor: pointer;
	}
	.knob {
		position: relative;
		width: 2.5rem;
		height: 1.4rem;
		border-radius: var(--fs-radius-pill);
		background: var(--fs-surface-hover);
		border: var(--fs-border);
		transition: background var(--fs-dur-fast) var(--fs-ease);
	}
	.knob::after {
		content: '';
		position: absolute;
		top: 50%;
		left: 0.15rem;
		width: 1rem;
		height: 1rem;
		border-radius: 50%;
		background: var(--fs-text-secondary);
		transform: translateY(-50%);
		transition: left var(--fs-dur-fast) var(--fs-ease);
	}
	.switch[aria-checked='true'] .knob {
		background: var(--fs-action-primary);
	}
	.switch[aria-checked='true'] .knob::after {
		left: 1.3rem;
		background: var(--fs-text-on-action);
	}
	.switch[aria-checked='true'] .state {
		color: var(--fs-text-primary);
	}
	.switch:focus-visible {
		outline: none;
	}
	.switch:focus-visible .knob {
		box-shadow: var(--fs-focus-ring);
	}
	.switch:disabled {
		cursor: progress;
	}
	.state {
		min-width: 1.75rem;
		font-size: var(--fs-size-body-sm);
	}
	@media (prefers-reduced-motion: reduce) {
		.knob,
		.knob::after {
			transition: none;
		}
	}
</style>
