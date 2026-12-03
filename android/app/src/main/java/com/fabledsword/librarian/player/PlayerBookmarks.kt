package com.fabledsword.librarian.player

import com.fabledsword.librarian.api.Bookmark
import com.fabledsword.librarian.ui.clock
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlin.math.floor

/**
 * The playing book's bookmarks, as the player screen shows them:
 * read when the list is opened, and each mark or removal answered with the
 * list as it then stands.
 */
class PlayerBookmarks(
    private val player: PlayerController,
    private val audioMarks: AudioMarks,
    private val scope: CoroutineScope,
) {
    private val marked = MutableStateFlow(Marks())
    val marks: StateFlow<Marks> = marked.asStateFlow()

    fun load() {
        val (book, _) = player.here() ?: return
        if (marked.value.editionId != book.editionId) marked.value = Marks(book.editionId)
        ask(book.editionId) { audioMarks.list(book.editionId) }
    }

    /** Marks the second playing, named for its chapter, or for the time where there are none. */
    fun mark() {
        val (book, here) = player.here() ?: return
        val second = floor(here)
        val chapter = book.timeline.chapterAt(second)
        val label = chapter?.title?.takeIf { it.isNotBlank() } ?: clock(second)
        val fraction = book.timeline.percentAt(second) / PERCENT
        ask(book.editionId) { audioMarks.add(book.editionId, second, label, fraction) }
    }

    fun unmark(mark: Bookmark) {
        val (book, _) = player.here() ?: return
        ask(book.editionId) { audioMarks.remove(book.editionId, mark.id) }
    }

    private fun ask(
        editionId: String,
        call: suspend () -> List<Bookmark>?,
    ) {
        scope.launch {
            val answer = call()
            // An answer about a book since left is not this one's.
            if (player.here()?.first?.editionId != editionId) return@launch
            marked.value =
                if (answer != null) {
                    Marks(editionId, answer, loaded = true)
                } else {
                    marked.value.copy(editionId = editionId, failed = true)
                }
        }
    }

    private companion object {
        const val PERCENT = 100.0
    }
}

/** A book's bookmarks as the player shows them; [failed] when the last ask had no answer. */
data class Marks(
    val editionId: String? = null,
    val marks: List<Bookmark> = emptyList(),
    val loaded: Boolean = false,
    val failed: Boolean = false,
)
