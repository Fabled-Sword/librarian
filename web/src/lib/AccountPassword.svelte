<script lang="ts">
	import { api, fieldsOf, messageFor } from '#lib/api.ts';
	import { count } from '#lib/format.ts';

	// CHANGE YOUR PASSWORD. Every other session is signed out by it:
	// a password is changed because it may be known, and a session begun
	// with the old one is what should not survive. This one stays.
	let current = $state('');
	let fresh = $state('');
	let busy = $state(false);
	let error = $state('');
	let fields = $state<Record<string, string>>({});
	let said = $state('');

	async function change(event: SubmitEvent) {
		event.preventDefault();
		busy = true;
		error = '';
		fields = {};
		said = '';
		try {
			const res = await api.put<{ ended: number }>('/api/auth/password', {
				current,
				new: fresh
			});
			current = '';
			fresh = '';
			said =
				res.ended > 0
					? `Your password is changed, and ${count(res.ended, 'other session')} signed out.`
					: 'Your password is changed.';
		} catch (err) {
			fields = fieldsOf(err) ?? {};
			if (!fields.current && !fields.new)
				error = messageFor(err, 'Could not change your password.');
		} finally {
			busy = false;
		}
	}
</script>

<section class="fs-stack fs-card" aria-labelledby="password-title">
	<h2 id="password-title" class="fs-name">Password</h2>
	<p class="muted">Changing it signs you out everywhere but here.</p>
	<form class="fs-stack" onsubmit={change}>
		<div class="fs-field">
			<label for="pw-current">Current password</label>
			<input
				id="pw-current"
				class="fs-input"
				type="password"
				autocomplete="current-password"
				bind:value={current}
				required
			/>
			{#if fields.current}<span class="fs-form-error">{fields.current}</span>{/if}
		</div>
		<div class="fs-field">
			<label for="pw-new">New password</label>
			<input
				id="pw-new"
				class="fs-input"
				type="password"
				autocomplete="new-password"
				minlength="10"
				bind:value={fresh}
				required
			/>
			{#if fields.new}<span class="fs-form-error">{fields.new}</span>{/if}
		</div>
		{#if error}
			<p class="fs-form-error" role="alert">{error}</p>
		{:else if said}
			<p class="muted" role="status">{said}</p>
		{/if}
		<div class="fs-actions">
			<button class="fs-btn" type="submit" disabled={busy}>
				{busy ? 'Changing…' : 'Change password'}
			</button>
		</div>
	</form>
</section>

<style>
	h2,
	p {
		margin: 0;
	}
</style>
