package com.fabledsword.librarian.speaker

import android.content.Context
import android.net.wifi.WifiManager
import android.os.SystemClock
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.io.IOException
import java.util.concurrent.atomic.AtomicBoolean
import javax.inject.Inject
import javax.inject.Singleton
import kotlin.time.Duration.Companion.seconds

/** The speakers on this network: as many as have answered, and whether a look is going on. */
data class Speakers(
    val found: List<Speaker> = emptyList(),
    val looking: Boolean = false,
    /** A look has finished, so an empty [found] means nothing answered. */
    val looked: Boolean = false,
)

/**
 * The speakers on this network, kept between looks, as an app keeps its
 * outputs: a speaker heard once stays in the list, shown at once when the
 * list opens again, until a look it does not answer. Each speaker is
 * described the moment it answers, so the list fills as they do.
 *
 * A look is asked for when the list opens. A search costs a multicast, so
 * nothing looks in the background; the multicast lock is held while the
 * search goes out and its answers are due, and released after.
 */
@Singleton
class SpeakerFinder
    @Inject
    constructor(
        @ApplicationContext private val context: Context,
    ) {
        private val http = speakerHttpClient()
        private val soap = SoapClient(http)
        private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        private val ssdp = SsdpSearch(scope)
        private val turns = Mutex()

        /** Each description URL that answered, and when; with what it describes once it is read. */
        private val heard = mutableMapOf<String, Heard>()

        /** The description URLs being read now. */
        private val reading = mutableSetOf<String>()

        @Volatile private var groups: List<SonosGroup> = emptyList()

        private val looking = AtomicBoolean(false)
        private val mutable = MutableStateFlow(Speakers())
        val speakers: StateFlow<Speakers> = mutable.asStateFlow()

        init {
            scope.launch { ssdp.answers.collect { hear(it) } }
        }

        /** Searches again, in the finder's own time: closing the list does not cut a look short. */
        fun look() {
            if (!looking.compareAndSet(false, true)) return
            mutable.update { it.copy(looking = true) }
            scope.launch {
                try {
                    search()
                } finally {
                    looking.set(false)
                    mutable.update { it.copy(looking = false, looked = true) }
                }
            }
        }

        private suspend fun search() {
            val started = SystemClock.elapsedRealtime()
            val wifi = context.applicationContext.getSystemService(WifiManager::class.java)
            val lock = wifi?.createMulticastLock(LOCK_TAG)?.apply { setReferenceCounted(false) }
            lock?.acquire()
            val sent =
                try {
                    ssdp.send()
                    delay(ANSWERS_DUE)
                    true
                } catch (_: IOException) {
                    // No Wi-Fi to search on: what was heard before is all there is.
                    false
                } finally {
                    runCatching { lock?.release() }
                }
            turns.withLock {
                if (sent) heard.entries.removeAll { it.value.at < started }
            }
            refreshGroups()
            publish()
        }

        /**
         * An answer: one not yet described is read, once at a time; one
         * already described is only marked as heard. A description that
         * could not be read is tried again at the next answer.
         */
        private suspend fun hear(location: String) {
            val now = SystemClock.elapsedRealtime()
            val describe =
                turns.withLock {
                    val before = heard[location]
                    heard[location] = Heard(now, before?.speaker)
                    before?.speaker == null && reading.add(location)
                }
            if (!describe) return
            scope.launch {
                val speaker =
                    try {
                        describeSpeaker(http, location)
                    } finally {
                        turns.withLock { reading.remove(location) }
                    }
                if (speaker == null) return@launch
                turns.withLock { heard[location]?.let { heard[location] = it.copy(speaker = speaker) } }
                if (speaker.zoneGroupTopology != null && groups.isEmpty()) refreshGroups()
                publish()
            }
        }

        /** How the Sonos rooms are grouped, asked of any one Sonos, since each knows the whole house. */
        private suspend fun refreshGroups() {
            val topology =
                turns.withLock { heard.values.firstNotNullOfOrNull { it.speaker?.zoneGroupTopology } } ?: return
            runCatching { ZoneGroupTopology(soap, topology).groups() }.getOrNull()?.let { groups = it }
        }

        private suspend fun publish() {
            val found =
                turns.withLock {
                    heard.values.mapNotNull { it.speaker }.distinctBy { bareUdn(it.id) }
                }
            mutable.update { it.copy(found = rooms(found, groups)) }
        }

        private data class Heard(
            val at: Long,
            val speaker: Speaker?,
        )

        private companion object {
            const val LOCK_TAG = "librarian:speaker-search"

            /** MX and room for the description to be read: a speaker may wait up to MX seconds to answer. */
            val ANSWERS_DUE = 4.seconds
        }
    }
