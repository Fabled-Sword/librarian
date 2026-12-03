package com.fabledsword.librarian.library

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fabledsword.librarian.api.AuthorRow
import com.fabledsword.librarian.api.Book
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.api.Library
import com.fabledsword.librarian.api.Page
import com.fabledsword.librarian.api.Saved
import com.fabledsword.librarian.api.SeriesDetail
import com.fabledsword.librarian.api.SeriesStack
import com.fabledsword.librarian.session.Prefs
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import javax.inject.Inject

/**
 * One page's answer. [open] is called with the page's key whenever the page is
 * drawn, and asks the server only the first time for that key.
 */
abstract class PageViewModel<T> : ViewModel() {
    private val mutable = MutableStateFlow<Load<T>>(Load.Loading)
    val state: StateFlow<Load<T>> = mutable.asStateFlow()
    private var key: String? = null

    private val busy = MutableStateFlow(false)

    /** A change is on its way to the server; the page's controls wait for it. */
    val saving: StateFlow<Boolean> = busy.asStateFlow()

    private val said = MutableStateFlow<String?>(null)

    /** Why the last change did not save; the page keeps what it had. */
    val problem: StateFlow<String?> = said.asStateFlow()

    fun open(key: String) {
        if (this.key == key) return
        this.key = key
        reload()
    }

    /**
     * Draws what was kept for the page at once, then the server's answer
     * over it. Online the kept page is up while the server is asked; with no
     * server the answer is the kept page again, so the page stays.
     */
    fun reload() {
        val asked = key ?: return
        mutable.value = Load.Loading
        viewModelScope.launch {
            val kept = saved(asked)
            if (key == asked && kept is Load.Ready) mutable.value = kept
            val got = fetch(asked)
            if (key == asked && (got is Load.Ready || mutable.value !is Load.Ready)) mutable.value = got
        }
    }

    private val pulling = MutableStateFlow(false)

    /** A refresh is on its way: the page keeps what it shows until it lands. */
    val refreshing: StateFlow<Boolean> = pulling.asStateFlow()

    /**
     * Asks the server again without blanking the page: a pull, or the page's
     * own every few minutes. A failed answer leaves the page as it was.
     */
    fun refresh() {
        val asked = key ?: return
        if (pulling.value || busy.value) return
        pulling.value = true
        viewModelScope.launch {
            try {
                val got = fetch(asked)
                if (key == asked && (got is Load.Ready || mutable.value !is Load.Ready)) mutable.value = got
            } finally {
                pulling.value = false
            }
        }
    }

    protected abstract suspend fun fetch(key: String): Load<T>

    /** The page as it was kept on the phone (api/Kept.kt); null for a page that keeps nothing. */
    protected open suspend fun saved(key: String): Load<T>? = null

    /** Changes what the page shows to the server's answer, one change at a time. */
    protected fun change(block: suspend (T) -> Load<T>) {
        val now = (mutable.value as? Load.Ready)?.value ?: return
        if (busy.value) return
        busy.value = true
        said.value = null
        viewModelScope.launch {
            when (val after = block(now)) {
                is Load.Ready -> mutable.value = after
                is Load.Failed -> said.value = after.message.ifBlank { "Could not save that." }
                Load.Loading -> Unit
            }
            busy.value = false
        }
    }
}

@HiltViewModel
class BookViewModel
    @Inject
    constructor(
        private val library: LibraryRepository,
        @Saved private val kept: LibraryRepository,
    ) : PageViewModel<BookDetail>() {
        override suspend fun fetch(key: String) = library.book(key)

        override suspend fun saved(key: String) = kept.book(key)

        fun markRead(read: Boolean) = change { library.finished(it, read) }

        fun giveUp(gaveUp: Boolean) = change { library.gaveUp(it, gaveUp) }

        /** Null takes the rating away. */
        fun rate(stars: Double?) = change { library.rated(it, stars) }
    }

@HiltViewModel
class AuthorViewModel
    @Inject
    constructor(
        private val library: LibraryRepository,
        @Saved private val kept: LibraryRepository,
    ) : PageViewModel<AuthorPage>() {
        override suspend fun fetch(key: String) = library.author(key)

        override suspend fun saved(key: String) = kept.author(key)
    }

/** One narrator's page, keyed by the person. */
@HiltViewModel
class NarratorViewModel
    @Inject
    constructor(
        private val library: LibraryRepository,
        @Saved private val kept: LibraryRepository,
    ) : PageViewModel<AuthorPage>() {
        override suspend fun fetch(key: String) = library.narrator(key)

        override suspend fun saved(key: String) = kept.narrator(key)
    }

/** One series' page, keyed by the series. */
@HiltViewModel
class SeriesViewModel
    @Inject
    constructor(
        private val library: LibraryRepository,
        @Saved private val kept: LibraryRepository,
    ) : PageViewModel<SeriesDetail>() {
        override suspend fun fetch(key: String) = library.series(key)

        override suspend fun saved(key: String) = kept.series(key)
    }

/** Which library was open last, so the app opens on it again. */
class LibraryChoice(
    private val prefs: Prefs,
) {
    fun remembered(): String? = prefs.get(KEY)

    fun remember(id: String) = prefs.put(mapOf(KEY to id))

    private companion object {
        const val KEY = "library"
    }
}

/** The remembered library while it still exists, otherwise the first; none when there are none. */
fun chooseLibrary(
    libraries: List<Library>,
    remembered: String?,
): Library? = libraries.firstOrNull { it.id == remembered } ?: libraries.firstOrNull()

data class LibraryUiState(
    val libraries: Load<List<Library>> = Load.Loading,
    val open: Library? = null,
    val shelves: Load<Shelves> = Load.Loading,
)

@HiltViewModel
class LibraryViewModel
    @Inject
    constructor(
        private val library: LibraryRepository,
        @Saved private val kept: LibraryRepository,
        private val choice: LibraryChoice,
    ) : ViewModel() {
        private val mutable = MutableStateFlow(LibraryUiState())
        val state: StateFlow<LibraryUiState> = mutable.asStateFlow()

        init {
            reload()
        }

        /**
         * The libraries and the open one's shelves as they were kept, at once,
         * then the server's. A server that cannot be reached leaves the kept
         * ones up: the app opens on its library with no network at all.
         */
        fun reload() {
            mutable.value = LibraryUiState()
            viewModelScope.launch {
                keptShelves()
                val libraries = library.libraries()
                if (libraries !is Load.Ready && mutable.value.libraries is Load.Ready) return@launch
                val open = (libraries as? Load.Ready)?.value?.let { chooseLibrary(it, choice.remembered()) }
                mutable.update { it.copy(libraries = libraries, open = open) }
                if (open != null) shelves(open) else mutable.update { it.copy(shelves = Load.Ready(Shelves())) }
            }
        }

        /** What was kept, drawn before the server answers; nothing kept draws nothing. */
        private suspend fun keptShelves() {
            val libraries = kept.libraries() as? Load.Ready ?: return
            val open = chooseLibrary(libraries.value, choice.remembered())
            // A shelf not kept is only not drawn yet: the server's answer says why, if it is missing.
            val shelves = open?.let { kept.shelves(it.id).copy(problem = null) } ?: Shelves()
            mutable.update { it.copy(libraries = libraries, open = open, shelves = Load.Ready(shelves)) }
        }

        private val pulling = MutableStateFlow(false)

        /** A refresh is on its way: the shelves stay up until it lands. */
        val refreshing: StateFlow<Boolean> = pulling.asStateFlow()

        /** The libraries and shelves asked for again, kept on screen meanwhile; a failure keeps what was there. */
        fun refresh() {
            if (pulling.value) return
            pulling.value = true
            viewModelScope.launch {
                try {
                    val libraries = library.libraries() as? Load.Ready ?: return@launch
                    val open = chooseLibrary(libraries.value, choice.remembered())
                    val shelves = open?.let { library.shelves(it.id) } ?: Shelves()
                    mutable.update { it.copy(libraries = libraries, open = open, shelves = Load.Ready(shelves)) }
                } finally {
                    pulling.value = false
                }
            }
        }

        fun choose(open: Library) {
            if (open == mutable.value.open) return
            choice.remember(open.id)
            mutable.update { it.copy(open = open, shelves = Load.Loading) }
            viewModelScope.launch {
                val shelves = kept.shelves(open.id).copy(problem = null)
                if (!shelves.isEmpty && mutable.value.open == open) {
                    mutable.update { it.copy(shelves = Load.Ready(shelves)) }
                }
                shelves(open)
            }
        }

        private suspend fun shelves(open: Library) {
            val shelves = library.shelves(open.id)
            // An answer for a library the reader has since left is dropped,
            // and so is one with nothing on it that would blank kept shelves.
            val keep = shelves.isEmpty && shelves.problem != null && mutable.value.shelves is Load.Ready
            if (mutable.value.open == open && !keep) mutable.update { it.copy(shelves = Load.Ready(shelves)) }
        }
    }

data class SearchUiState(
    val query: String = "",
    /** Null before anything is asked. */
    val results: Load<SearchResults>? = null,
)

@HiltViewModel
class SearchViewModel
    @Inject
    constructor(
        private val library: LibraryRepository,
    ) : ViewModel() {
        private val mutable = MutableStateFlow(SearchUiState())
        val state: StateFlow<SearchUiState> = mutable.asStateFlow()
        private var asking: Job? = null

        /** Asks once the reader pauses, so each letter typed is not a request. */
        fun type(query: String) {
            mutable.update { it.copy(query = query) }
            asking?.cancel()
            if (query.isBlank()) {
                mutable.update { it.copy(results = null) }
                return
            }
            asking =
                viewModelScope.launch {
                    delay(PAUSE_MS)
                    mutable.update { it.copy(results = Load.Loading) }
                    val results = library.search(query.trim())
                    mutable.update { if (it.query == query) it.copy(results = results) else it }
                }
        }

        private companion object {
            const val PAUSE_MS = 300L
        }
    }

/** A list read a page at a time as it is scrolled: what has come, and the page to ask for next. */
data class PagedList<T>(
    val items: List<T> = emptyList(),
    /** Null once the list has ended. */
    val next: Int? = 0,
    /** Why the last page did not come; the list keeps what it has. */
    val problem: String? = null,
) {
    val ended: Boolean
        get() = next == null
}

/**
 * A list a tab reads a page at a time. [more] asks for the next page, one
 * request at a time; [restart] empties it to be read again from the first.
 */
abstract class PagedViewModel<T> : ViewModel() {
    private val mutable = MutableStateFlow(PagedList<T>())
    val state: StateFlow<PagedList<T>> = mutable.asStateFlow()
    private var asking: Job? = null

    /** Page [page] of the list; its next page is 0 once the list has ended. */
    protected abstract suspend fun page(page: Int): Load<Page<T>>

    /** Asks for the next page, once at a time; the list's foot calls it each time it is drawn. */
    fun more() {
        val page = mutable.value.next ?: return
        if (asking?.isActive == true) return
        mutable.update { it.copy(problem = null) }
        asking =
            viewModelScope.launch {
                when (val got = page(page)) {
                    is Load.Ready -> {
                        val next = got.value.nextPage?.takeIf { it > 0 }
                        mutable.update { it.copy(items = it.items + got.value.items, next = next) }
                    }
                    is Load.Failed -> mutable.update { it.copy(problem = got.message) }
                    Load.Loading -> Unit
                }
            }
    }

    /** Drops what has come, and any page on its way, so the list is read again from the first. */
    protected fun restart() {
        asking?.cancel()
        mutable.value = PagedList()
    }
}

/** The Library's Authors tab: every author on the shelf, alphabetically. */
@HiltViewModel
class AuthorsViewModel
    @Inject
    constructor(
        private val lists: ShelfLists,
    ) : PagedViewModel<AuthorRow>() {
        override suspend fun page(page: Int) = lists.authors(page)
    }

/** The Narrators tab: every narrator on the shelf, alphabetically. */
@HiltViewModel
class NarratorsViewModel
    @Inject
    constructor(
        private val lists: ShelfLists,
    ) : PagedViewModel<AuthorRow>() {
        override suspend fun page(page: Int) = lists.narrators(page)
    }

/** A choice in a tab's filter or sort: what it says, and what the server calls it (null is the default). */
interface Choice {
    val label: String
    val wire: String?
}

/** What the Books tab shows: one library, where the reader stands with each book, and the order. */
data class BooksQuery(
    val libraryId: String,
    val state: ShelfState = ShelfState.All,
    val sort: ShelfSort = ShelfSort.Title,
)

/** Where a reader stands with a book, as the server names it; [All] asks for every book. */
enum class ShelfState(
    override val label: String,
    override val wire: String?,
) : Choice {
    All("All", null),
    Unread("Unread", "unread"),
    InProgress("In progress", "in_progress"),
    Finished("Finished", "finished"),
    GaveUp("Gave up", "gave_up"),
}

/** The orders the Books tab offers, as the web's. */
enum class ShelfSort(
    override val label: String,
    override val wire: String?,
) : Choice {
    Title("Title", null),
    Author("Author", "author"),
    Added("Recently added", "added"),
    Released("Release date", "released"),
    Length("Length", "length"),
}

/** The Library's Books tab: every book in the open library, narrowed and ordered as the reader chooses. */
@HiltViewModel
class BooksViewModel
    @Inject
    constructor(
        private val lists: ShelfLists,
    ) : PagedViewModel<Book>() {
        private val asked = MutableStateFlow<BooksQuery?>(null)
        val query: StateFlow<BooksQuery?> = asked.asStateFlow()

        /** Shows [query], reading the list again only when it is a different view. */
        fun show(query: BooksQuery) {
            if (asked.value == query) return
            asked.value = query
            restart()
        }

        override suspend fun page(page: Int): Load<Page<Book>> {
            val q = asked.value ?: return Load.Ready(Page())
            return lists.books(q.libraryId, page, q.state.wire, q.sort.wire)
        }
    }

/** What the Series tab shows: one library, where the reader stands with each series, and the order. */
data class SeriesQuery(
    val libraryId: String,
    val state: SeriesState = SeriesState.All,
    val sort: SeriesSort = SeriesSort.Name,
)

/** Where a reader stands with a series: none of its books here begun, one begun and not all finished, all finished. */
enum class SeriesState(
    override val label: String,
    override val wire: String?,
) : Choice {
    All("All", null),
    Unstarted("Not started", "unstarted"),
    Reading("Reading", "reading"),
    Finished("Finished", "finished"),
}

/** The orders the Series tab offers, as the web's. */
enum class SeriesSort(
    override val label: String,
    override val wire: String?,
) : Choice {
    Name("Name", "name"),
    Added("Newest arrival", "added"),
}

/** The Library's Series tab: every series in the open library, narrowed and ordered as the reader chooses. */
@HiltViewModel
class SeriesTabViewModel
    @Inject
    constructor(
        private val lists: ShelfLists,
    ) : PagedViewModel<SeriesStack>() {
        private val asked = MutableStateFlow<SeriesQuery?>(null)
        val query: StateFlow<SeriesQuery?> = asked.asStateFlow()

        /** Shows [query], reading the list again only when it is a different view. */
        fun show(query: SeriesQuery) {
            if (asked.value == query) return
            asked.value = query
            restart()
        }

        override suspend fun page(page: Int): Load<Page<SeriesStack>> {
            val q = asked.value ?: return Load.Ready(Page())
            return lists.series(q.libraryId, page, q.state.wire, q.sort.wire)
        }
    }
