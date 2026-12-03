package com.fabledsword.librarian.offline

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fabledsword.librarian.api.BookDetail
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import javax.inject.Inject

/** A download that would push books off the phone, waiting on the reader: let them go, allow more, or not. */
data class RoomQuestion(
    val book: BookDetail,
    val going: List<KeptBook>,
    val raiseToGb: Int?,
)

/** The Downloads page and the book page's Download, over the one [Downloads]. */
@HiltViewModel
class KeepViewModel
    @Inject
    constructor(
        private val downloads: Downloads,
        private val prefs: OfflinePrefs,
    ) : ViewModel() {
        val books: StateFlow<List<KeptBook>> = downloads.books
        val states: StateFlow<Map<String, Keeping>> = downloads.states
        private val chosen = MutableStateFlow(prefs.capGb())
        val capGb: StateFlow<Int> = chosen.asStateFlow()
        private val mode = MutableStateFlow(prefs.keepMode())
        val keepMode: StateFlow<KeepMode> = mode.asStateFlow()
        private val said = MutableStateFlow<String?>(null)

        /** Why the last book could not be kept. */
        val problem: StateFlow<String?> = said.asStateFlow()
        private val asking = MutableStateFlow<RoomQuestion?>(null)

        /** A download waiting on the reader's say about what it would push out. */
        val question: StateFlow<RoomQuestion?> = asking.asStateFlow()

        fun keep(
            book: BookDetail,
            makeRoom: Boolean = false,
        ) {
            said.value = null
            asking.value = null
            viewModelScope.launch {
                when (val result = downloads.keep(book, makeRoom = makeRoom)) {
                    KeepResult.Started -> Unit
                    is KeepResult.Refused -> said.value = result.why
                    is KeepResult.NeedsRoom -> asking.value = RoomQuestion(book, result.going, result.raiseToGb)
                }
            }
        }

        /** The books the download would push out may go. */
        fun makeRoom() {
            asking.value?.let { keep(it.book, makeRoom = true) }
        }

        /** More room for downloads instead, and the download goes ahead with nothing pushed out. */
        fun allowMore() {
            val asked = asking.value ?: return
            asked.raiseToGb?.let(::setCap)
            keep(asked.book)
        }

        fun cancel() {
            asking.value = null
        }

        fun forget(editionId: String) = downloads.forget(editionId)

        /** An automatic copy becomes the reader's own. */
        fun claim(editionId: String) = downloads.claim(editionId)

        fun setCap(gb: Int) {
            prefs.rememberCap(gb)
            chosen.value = gb
        }

        fun setKeepMode(next: KeepMode) {
            prefs.rememberKeepMode(next)
            mode.value = next
        }

        fun usedBytes(): Long = downloads.usedBytes()
    }
