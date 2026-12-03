package com.fabledsword.librarian.player

import androidx.media3.common.MediaItem
import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.api.CatalogueApi
import com.fabledsword.librarian.api.PlaybackApi
import com.fabledsword.librarian.api.Position
import com.fabledsword.librarian.api.Tracks
import com.fabledsword.librarian.api.apiCall
import com.fabledsword.librarian.api.wireJson
import com.fabledsword.librarian.offline.OfflineStore
import com.fabledsword.librarian.offline.Replay
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.serialization.SerializationException
import javax.inject.Inject
import javax.inject.Singleton

/** A book ready for the player: what it is, its items, and where to begin. */
data class Opened(
    val listening: Listening,
    val items: List<MediaItem>,
    val startIndex: Int,
    val startMs: Long,
)

/**
 * Turns a book into something the player can play, from where the reader
 * left it. Shared by the app's own Play and by a car's browse tree, so both
 * open a book the same way. Throws ApiFailure when the server cannot say.
 */
@Singleton
class BookOpener
    @Inject
    constructor(
        private val playback: PlaybackApi,
        private val catalogue: CatalogueApi,
        private val store: OfflineStore,
        private val replay: Replay,
    ) {
        /** Null when the book has nothing to play. */
        suspend fun open(book: BookDetail): Opened? {
            val (tracks, saved) =
                try {
                    fromServer(book.id)
                } catch (unreachable: ApiFailure.Unreachable) {
                    kept(book.id) ?: throw unreachable
                }
            if (tracks.tracks.isEmpty()) return null
            store.opened(book.id)
            val timeline = Timeline(tracks.tracks, tracks.chapters)
            val place = timeline.placeOf(resumeAt(saved))
            return Opened(
                listening = Listening(book.id, book.title, book.authors, book.coverUrl, timeline),
                items = items(book, tracks),
                startIndex = place.track,
                startMs = (place.offsetSeconds * MS_PER_SECOND).toLong(),
            )
        }

        suspend fun open(editionId: String): Opened? {
            val book =
                try {
                    apiCall { catalogue.book(editionId) }
                } catch (unreachable: ApiFailure.Unreachable) {
                    keptAnswer<BookDetail>(OfflineStore.booksPath(editionId)) ?: throw unreachable
                }
            return open(book)
        }

        private suspend fun fromServer(editionId: String): Pair<Tracks, Double> {
            val (tracks, saved) =
                coroutineScope {
                    val tracks = async { apiCall { playback.tracks(editionId) } }
                    val saved = async { apiCall { playback.position(editionId) } }
                    tracks.await() to saved.await().seconds
                }
            // The server answers: a place written while it was away goes now,
            // and if it was the newer, the book opens there.
            val newer = replay.waiting() && replay.run() > 0
            return tracks to if (newer) apiCall { playback.position(editionId) }.seconds else saved
        }

        /** A kept book's files and place, as the server last said them, for when it cannot be asked. */
        private fun kept(editionId: String): Pair<Tracks, Double>? {
            val path = OfflineStore.booksPath(editionId)
            val tracks = keptAnswer<Tracks>("$path/tracks") ?: return null
            return tracks to (keptAnswer<Position>(path + OfflineStore.POSITION)?.seconds ?: 0.0)
        }

        private inline fun <reified T> keptAnswer(path: String): T? =
            store.answer(path)?.let { text ->
                try {
                    wireJson.decodeFromString<T>(text)
                } catch (ignored: SerializationException) {
                    null
                }
            }

        private companion object {
            const val MS_PER_SECOND = 1000.0
        }
    }
