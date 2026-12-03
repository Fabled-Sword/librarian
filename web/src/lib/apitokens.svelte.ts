// Your API tokens: the list, making one, and revoking one. Settings → API
// tokens and Account → Reading apps are two views of the same tokens, so both
// keep them here and differ only in what they ask for and how they show them.

import { api, messageFor, type Page } from './api';
import { Resource } from './resource.svelte';

export type ApiToken = {
	id: string;
	name: string;
	scope: 'read' | 'full';
	/** Present ONLY in the create response: the one moment the secret exists. */
	token?: string;
	created_at: string;
	last_used_at?: string;
	expires_at?: string;
	revoked_at?: string;
};

export class ApiTokens {
	list = new Resource<ApiToken>(
		() => api.get<Page<ApiToken>>('/api/tokens'),
		'Could not load your tokens.'
	);
	/** A make or a revoke that failed; the list's own failure is list.error. */
	error = $state('');
	creating = $state(false);
	/**
	 * The freshly made token, secret included, held in memory only. It is
	 * never fetched again, because the server keeps only a hash of it.
	 */
	issued = $state<ApiToken | null>(null);
	/** The token whose Revoke was pressed once, waiting for the second press. */
	asking = $state<string | null>(null);
	revoking = $state(false);

	/** Make a token, and hold its secret in issued. False when it failed. */
	async create(
		name: string,
		scope: ApiToken['scope'],
		expiresInDays: number,
		failure: string
	): Promise<boolean> {
		if (this.creating) return false;
		this.creating = true;
		this.error = '';
		try {
			this.issued = await api.post<ApiToken>('/api/tokens', {
				name: name.trim(),
				scope,
				expires_in_days: expiresInDays
			});
			await this.list.reload(true);
			return true;
		} catch (err) {
			this.error = messageFor(err, failure);
			return false;
		} finally {
			this.creating = false;
		}
	}

	async revoke(t: ApiToken): Promise<void> {
		this.revoking = true;
		this.error = '';
		try {
			await api.del(`/api/tokens/${t.id}`);
			// A secret nobody can use any more should not sit on screen looking live.
			if (this.issued?.id === t.id) this.issued = null;
			await this.list.reload(true);
		} catch (err) {
			this.error = messageFor(err, 'Could not revoke that token.');
		} finally {
			this.revoking = false;
			this.asking = null;
		}
	}
}
