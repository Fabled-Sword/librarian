// Copying a value a page has just shown once — an invite link, a new API
// token.
//
// navigator.clipboard is UNDEFINED on an insecure origin, and this service is
// designed to run behind the operator's reverse proxy over plain HTTP on a
// LAN. A copy button that silently does nothing there is worse than none, so
// the value is always on screen, and when the clipboard cannot be had the
// button selects it instead, ready for the keyboard's copy.

/**
 * Put `text` on the clipboard. True when it went; false when it could not,
 * after selecting `shown` — the field or element showing the same text — so
 * the person can copy it themselves.
 */
export async function copyText(text: string, shown?: Element | null): Promise<boolean> {
	try {
		if (navigator.clipboard?.writeText) {
			await navigator.clipboard.writeText(text);
			return true;
		}
	} catch {
		/* refused: fall through to selecting it */
	}
	if (shown instanceof HTMLInputElement || shown instanceof HTMLTextAreaElement) {
		shown.select();
	} else if (shown) {
		const range = document.createRange();
		range.selectNodeContents(shown);
		const selection = window.getSelection();
		selection?.removeAllRanges();
		selection?.addRange(range);
	}
	return false;
}
