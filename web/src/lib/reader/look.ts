// HOW A BOOK IS DRAWN: the reader's chosen theme, typeface,
// size, spacing, margins and flow, kept on the server (/api/account/reader)
// and turned here into what the engine needs — a stylesheet for the book's
// pages and the paginator's layout.
//
// The defaults are chosen for reading without strain:
// Atkinson Hyperlegible, a little letter spacing, left-aligned lines, and a
// dark ground in the softer text colour.
import fontsCSS from '#lib/fonts.css?raw';
import readerFontsCSS from '#lib/reader-fonts.css?raw';

export type Look = {
	/** dark draws in the softer text colour; contrast in the brightest. */
	theme: 'auto' | 'light' | 'dark' | 'contrast';
	font: 'book' | 'atkinson' | 'inter' | 'lexend' | 'literata';
	/** Percent of the book's own size. */
	size: number;
	line_height: number;
	letter_spacing: 'book' | 'little' | 'more';
	word_spacing: 'book' | 'wider';
	align: 'left' | 'justify';
	margins: 'narrow' | 'normal' | 'wide';
	flow: 'paginated' | 'scrolled';
};

/** As the server answers before a reader has chosen anything. */
export const defaultLook: Look = {
	theme: 'auto',
	font: 'atkinson',
	size: 100,
	line_height: 1.5,
	letter_spacing: 'little',
	word_spacing: 'book',
	align: 'left',
	margins: 'normal',
	flow: 'paginated'
};

/**
 * The page's room, by margin: how wide a line may run, and the gap around and
 * between columns (a share of the page). Normal runs a line of about 65 letters,
 * the long end of what reads easily, with a slimmer gap.
 */
export const LAYOUT: Record<Look['margins'], { lineWidth: number; gap: number }> = {
	narrow: { lineWidth: 960, gap: 3 },
	normal: { lineWidth: 800, gap: 4 },
	wide: { lineWidth: 640, gap: 7 }
};

/** The faces the app carries, by the reader's name for them. */
const FAMILY: Record<Exclude<Look['font'], 'book'>, string> = {
	atkinson: "'Atkinson Hyperlegible Next', Verdana, sans-serif",
	inter: "'Inter', system-ui, sans-serif",
	lexend: "'Lexend', Verdana, sans-serif",
	literata: "'Literata', Georgia, serif"
};

/** Extra space between letters and between words; book adds none. */
const LETTER_SPACING: Record<Look['letter_spacing'], string> = {
	book: '',
	little: '0.03em',
	more: '0.07em'
};
const WORD_SPACING: Record<Look['word_spacing'], string> = { book: '', wider: '0.12em' };

/** Light or dark, for a look: auto follows the device. */
export function shade(look: Look, prefersDark: boolean): 'light' | 'dark' {
	if (look.theme === 'auto') return prefersDark ? 'dark' : 'light';
	return look.theme === 'light' ? 'light' : 'dark';
}

/**
 * Which text colour token a look's ground is drawn in. Dark reads in the
 * softer secondary text (9.8:1 on the page) rather than the brightest
 * (14.2:1), whose glare blooms on a dark screen; contrast keeps the
 * brightest for a reader who wants it.
 */
export function textToken(look: Look, which: 'light' | 'dark'): string {
	return which === 'dark' && look.theme !== 'contrast'
		? '--fs-text-secondary'
		: '--fs-text-primary';
}

// The fonts' files, by the name fonts.css gives them, as the build serves
// them. A book's pages are blob: documents, where a path like
// /_app/immutable/… has nothing to resolve against — so the faces are
// declared again inside the book, from the one fonts.css, with every url
// made absolute.
const FONT_FILES = import.meta.glob('../fonts/*.woff2', {
	query: '?url',
	import: 'default',
	eager: true
}) as Record<string, string>;

/**
 * fonts.css's and reader-fonts.css's @font-face rules with absolute urls,
 * for inside a book. The
 * stylesheet is a parameter for the tests' sake: vitest hands every .css
 * import over as '' (its css.include is empty), ?raw included.
 */
export function bookFontFaces(origin: string, css: string = fontsCSS + readerFontsCSS): string {
	const byName = new Map(
		Object.entries(FONT_FILES).map(([path, url]) => [
			path.slice(path.lastIndexOf('/') + 1),
			new URL(url, origin + '/').href
		])
	);
	return css
		.replace(/\/\*[\s\S]*?\*\//g, '')
		.replace(/url\(['"]?\.\/fonts\/([^'")]+)['"]?\)/g, (whole, name: string) =>
			byName.has(name) ? `url('${byName.get(name)}')` : whole
		);
}

/** The colours a book is drawn in, read from the design system's tokens. */
export type Ground = { scheme: 'light' | 'dark'; page: string; text: string; link: string };

/**
 * The stylesheet for a book's pages. The publisher's own styles stay; what
 * the reader chose overrides them, and nothing else does.
 */
export function bookCSS(look: Look, ground: Ground, fontFaces: string): string {
	const family = look.font === 'book' ? '' : FAMILY[look.font];
	const letters = LETTER_SPACING[look.letter_spacing];
	const words = WORD_SPACING[look.word_spacing];
	const justify = look.align === 'justify';
	const running = [
		`line-height: ${look.line_height} !important;`,
		letters && `letter-spacing: ${letters} !important;`,
		words && `word-spacing: ${words} !important;`
	].filter(Boolean);
	// @namespace first: CSS allows nothing but @charset and @import before it.
	return `@namespace epub "http://www.idpf.org/2007/ops";
${family ? fontFaces : ''}
html {
	color-scheme: ${ground.scheme};
	font-size: ${look.size}% !important;
}
html, body {
	background: ${ground.page} !important;
	color: ${ground.text} !important;
}
p, li, blockquote, dd {
	${running.join('\n\t')}
}
/* Running text only: a line the publisher centred stays centred. A justified
   line hyphenates, or its gaps open wide. */
:is(p, li, blockquote, dd):not([align], [style*='center'], [class*='center' i], [class*='centre' i]) {
	text-align: ${justify ? 'justify' : 'start'} !important;${justify ? '\n\thyphens: auto !important;' : ''}
}
${
	family
		? `body, p, li, blockquote, dd, div, span, h1, h2, h3, h4, h5, h6 {
	font-family: ${family} !important;
}`
		: ''
}
a:link, a:visited {
	color: ${ground.link} !important;
}
pre {
	white-space: pre-wrap !important;
}
/* Footnotes are reached from their marks, not read inline. */
aside[epub|type~="endnote"],
aside[epub|type~="footnote"],
aside[epub|type~="note"],
aside[epub|type~="rearnote"] {
	display: none;
}
`;
}
