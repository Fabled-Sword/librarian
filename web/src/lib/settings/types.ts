/** One tunable, as /api/settings returns it. */
export type Setting = {
	key: string;
	label: string;
	help: string;
	/** What changing it does to files, kept in sight under the control. */
	warning?: string;
	/** duration | int | float | bool | string | url | enum — decides which control renders. */
	kind: string;
	/** Always empty for a secret; `has_value` is all the server reports. */
	value: string;
	default: string;
	min?: string;
	max?: string;
	options?: string[];
	/** Write-only: `value` is always empty and `has_value` is all there is. */
	secret: boolean;
	is_default: boolean;
	/** For a secret: something is stored. For anything else: it is not empty. */
	has_value: boolean;
	updated_by?: string;
};

/** A library, as /api/libraries returns one. */
export type Library = {
	id: string;
	name: string;
	/** 'audiobook' or 'ebook'. Fixed at creation — see the API's comment. */
	format: string;
	/** The first library created for its format: where new books of it land. */
	is_default?: boolean;
	/** Rides along from the ACL join so no second call is needed. */
	can_manage?: boolean;
};

/**
 * A root folder, as /api/root-folders returns one.
 *
 * `library_id` names the library the folder belongs to.
 */
export type RootFolder = {
	id: string;
	path: string;
	enabled: boolean;
	library_id?: string;
	library_name?: string;
	library_format?: string;
	/**
	 * A walk of this folder has been asked for and has not happened yet.
	 *
	 * Computed by the SERVER from the scheduler's own predicate — the client
	 * does not compare a watermark against the last scan it happens to have
	 * polled, because that would be a second definition of "still wanted".
	 */
	rescan_queued?: boolean;
};

/** A book a catalogue check found. */
export type IntegrityBook = {
	id: string;
	/** Empty when the book has neither its own title nor a work to borrow one from. */
	title: string;
	library: string;
	/** False when the book has no work, and so no page a link could open. */
	has_page: boolean;
};

/**
 * One catalogue check, as /api/maintenance/integrity reports it.
 *
 * `name` and `means` are the server's words. The client holds no list of check
 * keys — it renders whatever arrives, so a new check needs no change here.
 */
export type IntegrityCheck = {
	key: string;
	name: string;
	means: string;
	/**
	 * A FACT about the disk rather than a defect the scanner left behind.
	 *
	 * Decides whether this check's number is allowed to be non-zero. A defect
	 * should always read zero; housekeeping legitimately never will — a
	 * library's files are often filed under more than one folder name — so
	 * counting housekeeping as a defect would make "Nothing wrong found"
	 * unreachable and teach the reader to ignore the page.
	 */
	housekeeping: boolean;
	/** Every finding, named or not. */
	count: number;
	/**
	 * A book, both books of a review pair, or — when the subject is the disk
	 * rather than a book — the paths one payload is filed under.
	 *
	 * `books` is always present and may be empty; `paths` is absent on every
	 * check whose findings are books. At most fifty are listed.
	 */
	/**
	 * `note` is the server's qualifier on a path finding — whether the file is
	 * still on disk and whether a book holds it. Rendered as sent.
	 */
	findings: { books: IntegrityBook[]; paths?: string[]; note?: string }[];
	/** Findings entirely in libraries this user has no access to. */
	hidden: number;
	/**
	 * The one press offered about what the check found, named by the server —
	 * absent when there is nothing to do. The page keeps no list of which
	 * checks have one.
	 */
	action?: IntegrityAction;
};

export type IntegrityAction = {
	label: string;
	/** Said before the press takes effect. */
	confirm: string;
	endpoint: string;
};

/** What a press on an action did, in the server's own sentence. */
export type IntegrityActionResult = {
	said: string;
};

export type IntegrityReport = { checks: IntegrityCheck[] };
