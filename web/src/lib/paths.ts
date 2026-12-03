// Paths as a person reads them: relative to the library they sit in,
// and a folder said once over the files in it.

/** The path under `root`, or the path itself when it is not under it. */
export function relativeTo(path: string, root?: string): string {
	if (!root) return path;
	const r = root.replace(/\/+$/, '');
	if (r === '') return path;
	return path.startsWith(r + '/') ? path.slice(r.length + 1) : path;
}

/** Everything before the last slash; '' for a bare name. */
export function dirOf(path: string): string {
	const i = path.lastIndexOf('/');
	return i < 0 ? '' : path.slice(0, i);
}

/** Everything after the last slash. */
export function baseOf(path: string): string {
	return path.slice(path.lastIndexOf('/') + 1);
}

export type Folder<T> = { dir: string; items: { item: T; name: string }[] };

/**
 * Items grouped by the folder their path is in, folders in the order they
 * first appear and items in their own order within each — so a list already
 * sorted (a grouping's files by ordinal) keeps its sense.
 */
export function byFolder<T>(items: T[], pathOf: (item: T) => string): Folder<T>[] {
	const out: Folder<T>[] = [];
	const at = new Map<string, Folder<T>>();
	for (const item of items) {
		const path = pathOf(item);
		const dir = dirOf(path);
		let folder = at.get(dir);
		if (!folder) {
			folder = { dir, items: [] };
			at.set(dir, folder);
			out.push(folder);
		}
		folder.items.push({ item, name: baseOf(path) });
	}
	return out;
}
