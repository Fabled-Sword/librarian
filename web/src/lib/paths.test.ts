import { describe, expect, it } from 'vitest';

import { byFolder, relativeTo } from './paths';

// Paths as a person reads them.

describe('relativeTo', () => {
	it('drops the library root, trailing slash or not', () => {
		expect(relativeTo('/media/audiobooks/Edgar Wallace/x.mp3', '/media/audiobooks')).toBe(
			'Edgar Wallace/x.mp3'
		);
		expect(relativeTo('/media/audiobooks/Edgar Wallace', '/media/audiobooks/')).toBe(
			'Edgar Wallace'
		);
	});

	it('leaves a path alone that is not under the root, or when there is none', () => {
		// A prefix of the NAME is not a parent folder.
		expect(relativeTo('/media/audiobooks2/x', '/media/audiobooks')).toBe('/media/audiobooks2/x');
		expect(relativeTo('/lib/x', '')).toBe('/lib/x');
		expect(relativeTo('/lib/x', '/')).toBe('/lib/x');
	});
});

describe('byFolder', () => {
	it('says each folder once, in the order the files came', () => {
		const files = ['/a/1.mp3', '/b/1.mp3', '/a/2.mp3', 'bare.mp3'];
		const folders = byFolder(files, (f) => f);
		expect(folders.map((f) => f.dir)).toEqual(['/a', '/b', '']);
		expect(folders[0].items.map((i) => i.name)).toEqual(['1.mp3', '2.mp3']);
		expect(folders[2].items.map((i) => i.name)).toEqual(['bare.mp3']);
	});
});
