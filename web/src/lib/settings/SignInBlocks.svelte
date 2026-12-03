<script lang="ts">
	import StatusChip from '#lib/StatusChip.svelte';
	import { api, messageFor, type Page } from '#lib/api.ts';
	import { when } from '#lib/format.ts';
	import { Resource } from '#lib/resource.svelte.ts';
	import { blockLine, triedLine, type SignInBlock } from './signinblocks';

	// THE ADDRESSES STOPPED FOR GUESSING, under the numbers that stop
	// them. Somebody locked out asks the person who runs the server; this is
	// where that person looks, and lets them back in.
	const blocks = new Resource<SignInBlock>(
		() => api.get<Page<SignInBlock>>('/api/sign-in-blocks'),
		'Could not load the blocked addresses.'
	);
	let error = $state('');

	$effect(() => {
		blocks.reload();
	});

	async function unblock(b: SignInBlock) {
		error = '';
		try {
			await api.del(`/api/sign-in-blocks/${encodeURIComponent(b.address)}`);
			await blocks.reload();
		} catch (err) {
			error = messageFor(err, `Could not unblock ${b.address}.`);
		}
	}
</script>

<!-- A row of the group's list, and nothing at all while nothing has been
     blocked: a section with nothing in it does not appear. -->
{#if blocks.error}
	<li class="blocks"><p class="fs-form-error" role="alert">{blocks.error}</p></li>
{:else if !blocks.loading && !blocks.isEmpty}
	<li class="blocks">
		<h4>Blocked addresses</h4>
		{#if error}<p class="fs-form-error" role="alert">{error}</p>{/if}
		<ul class="fs-list">
			{#each blocks.items as b (b.address)}
				<li class="fs-list-row">
					<div class="fs-list-what">
						<span class="fs-name">{b.address}</span>
						<span class="fs-facts">
							<StatusChip tone={b.active ? 'warn' : 'neutral'}>{blockLine(b)}</StatusChip>
							<span>{triedLine(b)}</span>
							<span class="muted">last tried {when(b.last_failed_at)}</span>
						</span>
					</div>
					{#if b.active}
						<button
							class="fs-btn fs-btn--ghost fs-btn--compact"
							onclick={() => unblock(b)}
							aria-label="Unblock {b.address}"
						>
							Unblock
						</button>
					{/if}
				</li>
			{/each}
		</ul>
	</li>
{/if}

<style>
	.blocks {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		padding: var(--fs-space-3);
	}
	h4,
	p {
		margin: 0;
	}
</style>
