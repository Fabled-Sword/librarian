<script lang="ts">
	// A metadata provider's API key: the server-wide credential its lookups
	// are made with. Drawn on the provider's card in Settings → Metadata and
	// in the setup guide's Hardcover step, so a key saved in one shows as
	// saved in the other.
	//
	// The key is write-only. It is saved apart from the card's other settings,
	// so an untouched field can never blank a stored credential.
	import type { Snippet } from 'svelte';
	import SecretField from './SecretField.svelte';
	import { api, messageFor } from '#lib/api.ts';

	let {
		provider,
		changed,
		children
	}: {
		provider: { code: string; label: string; has_api_key: boolean };
		/** Read the provider again once its key is saved or removed. */
		changed: () => Promise<void>;
		/** Help said before the never-shown-again line. */
		children?: Snippet;
	} = $props();

	let error = $state('');

	async function write(send: () => Promise<unknown>, failure: string): Promise<boolean> {
		error = '';
		try {
			await send();
			await changed();
			return true;
		} catch (err) {
			error = messageFor(err, failure);
			return false;
		}
	}
</script>

<SecretField
	id="{provider.code}-key"
	noun="key"
	has={provider.has_api_key}
	label={provider.has_api_key ? 'Replace the API key' : 'API key'}
	placeholder={provider.has_api_key ? 'Paste a new key to replace it' : 'Paste the key'}
	save={(raw) =>
		write(
			() => api.put(`/api/providers/${provider.code}/api-key`, { api_key: raw.trim() }),
			`Could not save the key for ${provider.label}.`
		)}
	remove={() =>
		write(
			() => api.del(`/api/providers/${provider.code}/api-key`),
			`Could not remove the key for ${provider.label}.`
		)}
>
	{@render children?.()}
</SecretField>
{#if error}
	<p class="fs-form-error" role="alert">{error}</p>
{/if}
