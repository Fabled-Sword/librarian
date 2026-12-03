import { api } from '#lib/api.ts';

/**
 * Set what one person may do in one library: null takes their access away,
 * false lets them see it, true lets them manage it too. The one write behind
 * every LibraryGrant row that changes access at once (a library's sharing
 * panel, a person's panel in People).
 */
export async function setLibraryAccess(
	libraryID: string,
	userID: string,
	access: boolean | null
): Promise<void> {
	const url = `/api/libraries/${libraryID}/access/${userID}`;
	if (access === null) await api.del(url);
	else await api.put(url, { can_manage: access });
}
