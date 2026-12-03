// The languages a person can say they read.
//
// Short on purpose. These cover every language present in the reference
// catalogue with room to spare; a 180-entry ISO list is harder to use and
// answers a question nobody in this house is asking. The server folds
// "English", "eng" and "en-US" all to "en", so a code outside this list sent by
// another client still round-trips.
export const LANGUAGES = [
	{ code: 'en', label: 'English' },
	{ code: 'es', label: 'Spanish' },
	{ code: 'fr', label: 'French' },
	{ code: 'de', label: 'German' },
	{ code: 'it', label: 'Italian' },
	{ code: 'pt', label: 'Portuguese' },
	{ code: 'nl', label: 'Dutch' },
	{ code: 'sv', label: 'Swedish' },
	{ code: 'pl', label: 'Polish' },
	{ code: 'ru', label: 'Russian' },
	{ code: 'ja', label: 'Japanese' },
	{ code: 'zh', label: 'Chinese' }
];

export function languageLabel(code?: string): string {
	return LANGUAGES.find((l) => l.code === code)?.label ?? code ?? '';
}

// Returned as a new array rather than spliced in place: Svelte 5 tracks the
// assignment, and mutating state behind an untracked read is the shape that
// left "Show more" rendered after the last page (fixed in f97dbcc). Appended,
// so the first language ticked stays the primary.
export function toggleLanguage(list: string[], code: string): string[] {
	return list.includes(code) ? list.filter((c) => c !== code) : [...list, code];
}
