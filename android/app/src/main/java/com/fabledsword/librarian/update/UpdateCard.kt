package com.fabledsword.librarian.update

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Button
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.SavedStateHandle
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.BuildConfig
import com.fabledsword.librarian.api.ClientVersion
import com.fabledsword.librarian.ui.fileSize
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.io.File
import javax.inject.Inject

enum class UpdateStage { Idle, Downloading, Installing }

data class UpdateUiState(
    /** Null when there is nothing newer to offer. */
    val offer: ClientVersion? = null,
    val stage: UpdateStage = UpdateStage.Idle,
    val progress: Float = 0f,
    val problem: String? = null,
    /** Asking the server which app it offers. */
    val checking: Boolean = true,
    /** Why the last ask got no answer, when it did not. */
    val unchecked: String? = null,
    /** The offer is already downloaded and checked: Install is all that is left. */
    val ready: Boolean = false,
)

/** A newer build to tell the reader of, and whether it is already here to install. */
data class News(
    val offer: ClientVersion,
    val ready: Boolean,
)

/**
 * What coming back to the app does to an update the reader asked for and was
 * sent to allow. The trip to that settings page must not lose the offer.
 */
internal enum class AfterAsking {
    /** Allowed now: carry on with the update the reader already asked for. */
    Fetch,

    /** Came back without allowing it. The offer stays; the reader is told. */
    Refused,

    /** Nothing asked, something already under way, or the offer not known yet. */
    Wait,
}

internal fun afterAsking(
    asked: Boolean,
    mayInstall: Boolean,
    offered: Boolean,
    busy: Boolean,
): AfterAsking =
    when {
        !asked || busy || !offered -> AfterAsking.Wait
        mayInstall -> AfterAsking.Fetch
        else -> AfterAsking.Refused
    }

/**
 * Offers the server's newer app, and installs it when the reader says so.
 *
 * Only the platform's answer retires an offer. Pressing
 * Update comes to one of three things: the app may not install yet, and the
 * reader is sent to allow it (NEEDS_PERMISSION, kept in [saved] so it outlives
 * the process, which Android may restart from that page); the download and
 * the session go ahead (LAUNCHED, which means committed, not installed); or
 * either fails, and says why (FAILED). Declined, failed or refused, the offer
 * stays on screen.
 *
 * The library tells the reader of a newer build ([news], at most once a day
 * for each build, kept in [told]); Account and the sheet the news opens show
 * the same card. A newer build is also fetched ahead on Wi-Fi ([fetching]),
 * so the reader is usually told it is ready, and Install is one tap.
 */
@HiltViewModel
class UpdateViewModel
    @Inject
    constructor(
        private val updates: UpdateRepository,
        private val installer: SelfInstaller,
        private val saved: SavedStateHandle,
        private val told: UpdateTold,
        private val fetching: UpdateScheduler,
    ) : ViewModel() {
        private val mutable = MutableStateFlow(UpdateUiState())
        val state: StateFlow<UpdateUiState> = mutable.asStateFlow()

        private val telling = Channel<News>(Channel.BUFFERED)

        /** A newer build to tell the reader of, once; a page that shows it calls [tellHere] first. */
        val news: Flow<News> = telling.receiveAsFlow()

        private var asking: Job? = null
        private var tells = false

        init {
            check()
        }

        /**
         * Asks the server which app it offers: on opening, on a pull, and every
         * few minutes while the library is up. A newer one being fetched or
         * installed is never taken off the screen by a later answer.
         */
        fun check() {
            if (asking?.isActive == true) return
            asking =
                viewModelScope.launch {
                    mutable.update { it.copy(checking = true) }
                    val offer = updates.check()
                    mutable.update { now ->
                        val busy = now.stage != UpdateStage.Idle
                        when (offer) {
                            is Offer.Newer -> now.copy(offer = if (busy) now.offer else offer.client, unchecked = null)
                            Offer.Current -> now.copy(offer = if (busy) now.offer else null, unchecked = null)
                            is Offer.Problem -> now.copy(unchecked = offer.message)
                        }.copy(checking = false)
                    }
                    // Nothing on offer any more: a later one is not what the reader asked for.
                    if (mutable.value.offer == null) saved[ASKED] = false
                    fetchOrTidy(offer)
                    lookForReady()
                    // Restarted while the reader was allowing it: the offer is known again now.
                    carryOn()
                    tellIfDue()
                }
        }

        /** A newer build is fetched ahead; once none is offered, a package kept for one is only space. */
        private fun fetchOrTidy(offer: Offer) {
            if (mutable.value.stage != UpdateStage.Idle) return
            when (offer) {
                is Offer.Newer -> fetching.fetchAhead()
                Offer.Current -> viewModelScope.launch { updates.tidy() }
                is Offer.Problem -> Unit
            }
        }

        /** A page that can tell of a newer build is up: what is on offer now is told, if it is due. */
        fun tellHere() {
            tells = true
            tellIfDue()
        }

        private fun tellIfDue() {
            val now = mutable.value
            val offer = now.offer
            if (!tells || offer == null || now.stage != UpdateStage.Idle) return
            val at = System.currentTimeMillis()
            if (dueToSay(offer.code, told.build(), told.at(), at)) {
                told.told(offer.code, at)
                telling.trySend(News(offer, now.ready))
            }
        }

        /** Whether the offer has been downloaded meanwhile, perhaps in the background. */
        private fun lookForReady() {
            mutable.update { it.copy(ready = it.offer?.let(updates::ready) != null) }
        }

        /** The app is in front again, perhaps back from allowing installs. */
        fun resumed() {
            lookForReady()
            carryOn()
        }

        private fun carryOn() {
            val now = mutable.value
            val client = now.offer
            val next =
                afterAsking(
                    asked = saved.get<Boolean>(ASKED) == true,
                    mayInstall = installer.mayInstall(),
                    offered = client != null,
                    busy = now.stage != UpdateStage.Idle,
                )
            when (next) {
                AfterAsking.Wait -> Unit
                AfterAsking.Refused -> {
                    saved[ASKED] = false
                    mutable.update { it.copy(problem = REFUSED) }
                }
                AfterAsking.Fetch -> {
                    saved[ASKED] = false
                    if (client != null) viewModelScope.launch { fetch(client) }
                }
            }
        }

        fun update() {
            val now = mutable.value
            val client = now.offer
            when {
                client == null || now.stage != UpdateStage.Idle -> Unit
                !installer.mayInstall() -> {
                    saved[ASKED] = true
                    mutable.update { it.copy(problem = ALLOW) }
                    installer.askToInstall()
                }
                else -> viewModelScope.launch { fetch(client) }
            }
        }

        private suspend fun fetch(client: ClientVersion) {
            if (mutable.value.stage != UpdateStage.Idle) return
            mutable.update { it.copy(stage = UpdateStage.Downloading, progress = 0f, problem = null) }
            val download = updates.download(client) { done -> mutable.update { it.copy(progress = done) } }
            when (download) {
                is Download.Problem -> mutable.update { it.copy(stage = UpdateStage.Idle, problem = download.message) }
                is Download.Ready -> {
                    mutable.update { it.copy(ready = true) }
                    install(download.apk)
                }
            }
        }

        private suspend fun install(apk: File) {
            mutable.update { it.copy(stage = UpdateStage.Installing) }
            val said =
                when (val outcome = installer.install(apk)) {
                    InstallOutcome.Installed, InstallOutcome.Cancelled -> null
                    is InstallOutcome.Failed -> "The update did not install" + (outcome.reason?.let { ": $it" } ?: ".")
                }
            mutable.update { it.copy(stage = UpdateStage.Idle, problem = said) }
        }

        private companion object {
            const val ALLOW = "Allow Librarian to install apps. The update carries on when you come back."
            const val REFUSED =
                "Librarian is still not allowed to install apps, so nothing was installed. Tap Update to try again."

            /** The reader asked for the update and was sent to allow installs. */
            const val ASKED = "update.asked_to_allow"
        }
    }

/**
 * The app's own version, the newer one when the server has it, and a check that
 * is always there: first on Account as on the web's, and the sheet the
 * library's news opens. Back from allowing installs, the update the reader
 * asked for carries on.
 */
@Composable
fun AppVersion(
    model: UpdateViewModel = viewModel(),
    modifier: Modifier = Modifier,
) {
    LifecycleResumeEffect(model) {
        model.resumed()
        onPauseOrDispose {}
    }
    val state by model.state.collectAsStateWithLifecycle()
    Surface(
        color = MaterialTheme.colorScheme.surfaceVariant,
        shape = MaterialTheme.shapes.medium,
        modifier = modifier,
    ) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text("Fabled Librarian ${BuildConfig.VERSION_NAME}", style = MaterialTheme.typography.titleSmall)
            val offer = state.offer
            if (offer != null) {
                Offered(offer, state, model::update)
            } else {
                Text(
                    versionWords(state, selfUpdates = !BuildConfig.DEBUG),
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            state.problem?.let {
                Text(it, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.error)
            }
            TextButton(
                onClick = model::check,
                enabled = !BuildConfig.DEBUG && !state.checking && state.stage == UpdateStage.Idle,
            ) { Text("Check for updates") }
        }
    }
}

/** Whether this app is the newest, as far as the server has said. */
internal fun versionWords(
    state: UpdateUiState,
    selfUpdates: Boolean = true,
): String =
    when {
        // Its own package and the debug key: the server's app would install
        // beside it, never over it.
        !selfUpdates -> "A debug build installs from Android Studio."
        state.checking -> "Checking for a newer version…"
        state.unchecked != null -> "Could not check for a newer version: ${state.unchecked}"
        else -> "This is the newest version."
    }

/** The newer build, and the one button that fetches and installs it. */
@Composable
private fun Offered(
    offer: ClientVersion,
    state: UpdateUiState,
    update: () -> Unit,
) {
    Text(offeredWords(offer, state.ready), style = MaterialTheme.typography.bodyMedium)
    when (state.stage) {
        UpdateStage.Idle -> Button(onClick = update) { Text(if (state.ready) "Install" else "Update") }
        UpdateStage.Downloading ->
            LinearProgressIndicator(progress = { state.progress }, modifier = Modifier.fillMaxWidth())
        UpdateStage.Installing -> Text("Installing…", style = MaterialTheme.typography.bodyMedium)
    }
}

/** The newer build, and whether it is already downloaded. */
internal fun offeredWords(
    offer: ClientVersion,
    ready: Boolean,
): String =
    if (ready) {
        "A new version of the app is downloaded and ready: ${describe(offer)}"
    } else {
        "A new version of the app is on your server: ${describe(offer)}"
    }

/** The name, the channel when it is the test line, and the size, as the web's Account card says it. */
internal fun describe(offer: ClientVersion): String {
    val channel = if (offer.channel == "dev") " (test build)" else ""
    return "${offer.version}$channel · ${fileSize(offer.sizeBytes)}"
}
