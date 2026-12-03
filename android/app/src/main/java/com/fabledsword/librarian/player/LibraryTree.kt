package com.fabledsword.librarian.player

import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.session.LibraryResult
import androidx.media3.session.MediaLibraryService.LibraryParams
import androidx.media3.session.MediaLibraryService.MediaLibrarySession
import androidx.media3.session.MediaSession
import androidx.media3.session.SessionError
import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.Book
import com.fabledsword.librarian.api.Library
import com.fabledsword.librarian.api.LibraryApi
import com.fabledsword.librarian.api.apiCall
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import com.fabledsword.librarian.ui.joinNames
import com.google.common.collect.ImmutableList
import com.google.common.util.concurrent.Futures
import com.google.common.util.concurrent.ListenableFuture
import com.google.common.util.concurrent.SettableFuture
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch

/** The browse tree's ids. A book is `book/<edition>`; a track, the app's own, is `<edition>:<track>`. */
object Node {
    const val ROOT = "root"
    const val CONTINUE = "continue"
    const val RECENT = "recent"
    const val LIBRARY = "library/"
    const val AUTHOR = "author/"
    const val BOOK = "book/"

    /** An author's folder inside a library: the library, then the name as the books give it. */
    fun author(
        libraryId: String,
        name: String,
    ): String = "$AUTHOR$libraryId/$name"

    /** The edition a browse item plays, or null when it is not a book. */
    fun bookOf(mediaId: String): String? = mediaId.takeIf { it.startsWith(BOOK) }?.removePrefix(BOOK)?.ifEmpty { null }
}

/**
 * What a car, a watch or any other media browser sees: Continue first, then
 * what came in lately, then each audiobook library by author. A book chosen
 * there is opened as the app opens one, from where the reader left it.
 * The app's own screens set stream items directly, which pass through.
 */
class LibraryTree(
    private val library: LibraryApi,
    private val opener: BookOpener,
    private val session: Session,
    private val scope: CoroutineScope,
    private val started: (Opened) -> Unit,
) : MediaLibrarySession.Callback {
    override fun onGetLibraryRoot(
        session: MediaLibrarySession,
        browser: MediaSession.ControllerInfo,
        params: LibraryParams?,
    ): ListenableFuture<LibraryResult<MediaItem>> =
        Futures.immediateFuture(LibraryResult.ofItem(folder(Node.ROOT, "Librarian"), params))

    override fun onGetChildren(
        session: MediaLibrarySession,
        browser: MediaSession.ControllerInfo,
        parentId: String,
        page: Int,
        pageSize: Int,
        params: LibraryParams?,
    ): ListenableFuture<LibraryResult<ImmutableList<MediaItem>>> {
        val result = SettableFuture.create<LibraryResult<ImmutableList<MediaItem>>>()
        scope.launch {
            result.set(
                if (this@LibraryTree.session.state.value !is SessionState.SignedIn) {
                    LibraryResult.ofError(SessionError.ERROR_SESSION_AUTHENTICATION_EXPIRED)
                } else {
                    try {
                        LibraryResult.ofItemList(ImmutableList.copyOf(children(parentId)), params)
                    } catch (ignored: ApiFailure) {
                        LibraryResult.ofError(SessionError.ERROR_IO)
                    }
                },
            )
        }
        return result
    }

    private suspend fun children(parentId: String): List<MediaItem> {
        // Opening the tree again reads the shelves afresh, so a book added since shows.
        if (parentId == Node.ROOT) shelved.clear()
        val audio = apiCall { library.libraries() }.items.filter { it.format == "audiobook" }
        return when {
            parentId == Node.ROOT ->
                listOf(folder(Node.CONTINUE, "Continue listening"), folder(Node.RECENT, "Recently added")) +
                    audio.map { folder(Node.LIBRARY + it.id, it.name) }
            parentId == Node.CONTINUE -> audio.flatMap { apiCall { library.continuing(it.id) }.items }.map(::playable)
            parentId == Node.RECENT -> audio.flatMap { apiCall { library.newArrivals(it.id) }.items }.map(::playable)
            parentId.startsWith(Node.LIBRARY) -> {
                val libraryId = parentId.removePrefix(Node.LIBRARY)
                byAuthor(everything(audio, libraryId)).keys.map { folder(Node.author(libraryId, it), it) }
            }
            parentId.startsWith(Node.AUTHOR) -> {
                val (libraryId, name) = parentId.removePrefix(Node.AUTHOR).split('/', limit = 2)
                byAuthor(everything(audio, libraryId))[name].orEmpty().map(::playable)
            }
            else -> emptyList()
        }
    }

    /** A library's books A to Z, as many pages as a browser can sensibly show, kept while the tree lives. */
    private suspend fun everything(
        audio: List<Library>,
        libraryId: String,
    ): List<Book> =
        when {
            audio.none { it.id == libraryId } -> emptyList()
            else -> shelved[libraryId] ?: pages(libraryId).also { shelved[libraryId] = it }
        }

    private suspend fun pages(libraryId: String): List<Book> {
        val books = mutableListOf<Book>()
        var next: Int? = 0
        while (next != null && next < MAX_PAGES) {
            val page: Int = next
            val answer = apiCall { library.books(libraryId, page) }
            books += answer.items
            next = answer.nextPage
        }
        return books
    }

    private val shelved = mutableMapOf<String, List<Book>>()

    override fun onGetItem(
        session: MediaLibrarySession,
        browser: MediaSession.ControllerInfo,
        mediaId: String,
    ): ListenableFuture<LibraryResult<MediaItem>> =
        Futures.immediateFuture(LibraryResult.ofError(SessionError.ERROR_NOT_SUPPORTED))

    /** The app's own stream items: their address travels as the request's URI and is put back. */
    override fun onAddMediaItems(
        mediaSession: MediaSession,
        controller: MediaSession.ControllerInfo,
        mediaItems: MutableList<MediaItem>,
    ): ListenableFuture<MutableList<MediaItem>> =
        Futures.immediateFuture(
            mediaItems.mapTo(mutableListOf()) { item ->
                item.requestMetadata.mediaUri?.let { item.buildUpon().setUri(it).build() } ?: item
            },
        )

    /** A book chosen in a browser becomes its tracks, from where the reader left it. */
    override fun onSetMediaItems(
        mediaSession: MediaSession,
        controller: MediaSession.ControllerInfo,
        mediaItems: MutableList<MediaItem>,
        startIndex: Int,
        startPositionMs: Long,
    ): ListenableFuture<MediaSession.MediaItemsWithStartPosition> {
        val edition =
            mediaItems.singleOrNull()?.let { Node.bookOf(it.mediaId) }
                ?: return super.onSetMediaItems(mediaSession, controller, mediaItems, startIndex, startPositionMs)
        val result = SettableFuture.create<MediaSession.MediaItemsWithStartPosition>()
        scope.launch {
            try {
                val opened = opener.open(edition)
                if (opened == null) {
                    result.setException(IllegalStateException("This book has nothing to play."))
                } else {
                    started(opened)
                    result.set(
                        MediaSession.MediaItemsWithStartPosition(opened.items, opened.startIndex, opened.startMs),
                    )
                }
            } catch (failure: ApiFailure) {
                result.setException(failure)
            }
        }
        return result
    }

    private companion object {
        // Sixty books a page: six hundred, more than any car list is scrolled.
        const val MAX_PAGES = 10
    }
}

private fun folder(
    id: String,
    title: String,
): MediaItem =
    MediaItem
        .Builder()
        .setMediaId(id)
        .setMediaMetadata(
            MediaMetadata
                .Builder()
                .setTitle(title)
                .setIsBrowsable(true)
                .setIsPlayable(false)
                .setMediaType(MediaMetadata.MEDIA_TYPE_FOLDER_MIXED)
                .build(),
        ).build()

private fun playable(book: Book): MediaItem =
    MediaItem
        .Builder()
        .setMediaId(Node.BOOK + book.id)
        .setMediaMetadata(
            MediaMetadata
                .Builder()
                .setTitle(book.title)
                .setArtist(joinNames(book.authors))
                .setIsBrowsable(false)
                .setIsPlayable(true)
                .setMediaType(MediaMetadata.MEDIA_TYPE_AUDIO_BOOK)
                .build(),
        ).build()

/**
 * A library's books under their first author, authors A to Z; a book with
 * none under "Unknown author". One author however their name is cased, shown
 * as the first book spells it.
 */
fun byAuthor(books: List<Book>): Map<String, List<Book>> {
    val authors = sortedMapOf<String, MutableList<Book>>(String.CASE_INSENSITIVE_ORDER)
    for (book in books) {
        val name = book.authors.firstOrNull()?.takeIf { it.isNotBlank() } ?: "Unknown author"
        authors.getOrPut(name) { mutableListOf() } += book
    }
    return authors
}
