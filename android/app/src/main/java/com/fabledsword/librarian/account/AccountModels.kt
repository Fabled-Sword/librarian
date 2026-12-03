package com.fabledsword.librarian.account

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fabledsword.librarian.api.AccountApi
import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.HardcoverApi
import com.fabledsword.librarian.api.Library
import com.fabledsword.librarian.api.LibraryApi
import com.fabledsword.librarian.api.SendingChange
import com.fabledsword.librarian.api.apiCall
import com.fabledsword.librarian.library.Load
import com.fabledsword.librarian.library.load
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.time.Instant
import javax.inject.Inject

/**
 * The reader's Hardcover link: read it, link it by a code entered at
 * Hardcover, or let it go. Which shelves are read and what is sent are the
 * web's to set.
 */
@HiltViewModel
class HardcoverViewModel
    @Inject
    constructor(
        private val api: HardcoverApi,
    ) : ViewModel() {
        private val mutable = MutableStateFlow(LinkState())
        val state: StateFlow<LinkState> = mutable.asStateFlow()
        private var polling: Job? = null

        init {
            reload()
        }

        /** The link as Hardcover and the server have it now; a sign-in left waiting is waited on again. */
        fun reload() {
            viewModelScope.launch {
                try {
                    val account = apiCall { api.hardcover() }
                    mutable.update { it.copy(account = account, pending = account.pending) }
                    // Left mid-sign-in, here or on the web: carry on waiting for it.
                    schedule()
                    if (account.linked) readGoals()
                } catch (failure: ApiFailure) {
                    mutable.update { it.copy(loadError = failure.message.orEmpty()) }
                }
            }
        }

        fun connect() =
            act("Could not start signing in to Hardcover.") {
                val grant = api.startLink()
                mutable.update { it.copy(pending = grant) }
                schedule()
            }

        /** Whether what they start, finish and give up on is sent to Hardcover; off drops anything not yet sent. */
        fun setSending(on: Boolean) =
            act("Could not save that.") {
                val account = api.setSending(SendingChange(on))
                val said =
                    if (on) "Your reading will be sent to Hardcover." else "Nothing more will be sent to Hardcover."
                mutable.update { it.copy(account = account, note = said) }
            }

        fun cancel() {
            mutable.update { it.copy(pending = null) }
            polling?.cancel()
            // It runs out by itself on Hardcover's side if this does not arrive.
            viewModelScope.launch { runCatching { apiCall { api.cancelLink() } } }
        }

        fun unlink() =
            act("Could not unlink your Hardcover account.") {
                api.unlink()
                mutable.update {
                    it.copy(
                        account = it.account?.copy(linked = false, username = "", hasToken = false),
                        note = "Unlinked. Your token is forgotten here; you can also revoke it on Hardcover.",
                    )
                }
            }

        /**
         * Asks again after the interval Hardcover allows, for as long as a
         * sign-in is under way and its code has not run out. The next ask is
         * armed in a `finally`, with its delay read from the state
         * then, so one ask that fails or never answers cannot end the waiting.
         */
        private fun schedule() {
            polling?.cancel()
            val grant = mutable.value.pending ?: return
            if (outOfTime(grant, Instant.now())) {
                mutable.update { it.copy(pending = null, error = CODE_RAN_OUT) }
                return
            }
            polling =
                viewModelScope.launch {
                    delay(pollSeconds(grant) * MS_PER_SECOND)
                    try {
                        val poll = apiCall { api.pollLink() }
                        mutable.update { it.polled(poll) }
                        if (poll.state == "linked") readGoals()
                    } catch (failure: ApiFailure) {
                        mutable.update { it.pollFailed(failure) }
                    } finally {
                        if (mutable.value.pending != null) schedule()
                    }
                }
        }

        /** Read live from Hardcover; a goal that cannot be read takes nothing else on the page with it. */
        private suspend fun readGoals() {
            try {
                val read = apiCall { api.goals() }
                val none = read.unavailable.ifEmpty { "You have no reading goal on Hardcover." }
                mutable.update { it.copy(goals = read.goals, goalsNote = if (read.goals.isEmpty()) none else "") }
            } catch (failure: ApiFailure) {
                val why = failure.message?.ifEmpty { null } ?: "Could not read your reading goal."
                mutable.update { it.copy(goalsNote = why) }
            }
        }

        private fun act(
            fallback: String,
            block: suspend () -> Unit,
        ) {
            if (mutable.value.busy) return
            mutable.update { it.copy(busy = true, error = "", note = "") }
            viewModelScope.launch {
                try {
                    apiCall { block() }
                } catch (failure: ApiFailure) {
                    mutable.update { it.copy(error = failure.message?.ifEmpty { null } ?: fallback) }
                } finally {
                    mutable.update { it.copy(busy = false) }
                }
            }
        }

        private companion object {
            const val MS_PER_SECOND = 1000L
        }
    }

data class RunningUiState(
    /** Only an admin runs the library; nobody else is shown it. */
    val admin: Boolean = false,
    val libraries: List<Library> = emptyList(),
    /** What the last press did, or why it did not. */
    val said: String = "",
    val busy: Set<String> = emptySet(),
)

/**
 * The little of running the library that fits a phone, for an admin: a scan
 * of each library now. The rest of it is the web's.
 */
@HiltViewModel
class RunningViewModel
    @Inject
    constructor(
        private val api: AccountApi,
        private val libraries: LibraryApi,
        private val me: Me,
    ) : ViewModel() {
        private val mutable = MutableStateFlow(RunningUiState())
        val state: StateFlow<RunningUiState> = mutable.asStateFlow()

        private val pulling = MutableStateFlow(false)

        /** The page is being asked for again. */
        val refreshing: StateFlow<Boolean> = pulling.asStateFlow()

        init {
            reload()
        }

        fun reload() {
            viewModelScope.launch {
                pulling.value = true
                try {
                    read()
                } finally {
                    pulling.value = false
                }
            }
        }

        private suspend fun read() {
            when (val admin = load { me.user().isAdmin }) {
                is Load.Ready -> mutable.update { it.copy(admin = admin.value) }
                is Load.Failed -> mutable.update { it.copy(said = admin.message) }
                Load.Loading -> Unit
            }
            if (!mutable.value.admin) return
            when (val listed = load { libraries.libraries().items }) {
                is Load.Ready -> mutable.update { it.copy(libraries = listed.value) }
                is Load.Failed -> mutable.update { it.copy(said = listed.message) }
                Load.Loading -> Unit
            }
        }

        fun scan(library: Library) {
            if (library.id in mutable.value.busy) return
            mutable.update { it.copy(busy = it.busy + library.id, said = "") }
            viewModelScope.launch {
                val done = load { api.scanLibrary(library.id) }
                val said = if (done is Load.Failed) done.message else "Scanning ${library.name}."
                mutable.update { it.copy(busy = it.busy - library.id, said = said) }
            }
        }
    }
