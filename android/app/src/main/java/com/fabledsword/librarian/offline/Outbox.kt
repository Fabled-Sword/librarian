package com.fabledsword.librarian.offline

import com.fabledsword.librarian.offline.OfflineStore.Companion.POSITION
import kotlinx.serialization.Serializable
import java.io.File

@Serializable
private data class Waiting(
    val pending: List<Pending> = emptyList(),
    /** Ids this phone gave things made offline, to the server's, once replayed. */
    val ids: Map<String, String> = emptyMap(),
)

/** The writes the server has not had yet, in the order they were made ([Replay] sends them). */
class Outbox(
    file: File,
    private val store: OfflineStore,
) {
    private val disk = JsonFile(file, Waiting.serializer()) { Waiting() }
    private var waiting: Waiting = disk.load()

    @Synchronized
    fun queue(pending: Pending) {
        // The server keeps the newest place by its time, so only the newest
        // unsent one for a book is worth sending.
        val older =
            if (pending.method == "PUT" && pending.path.endsWith(POSITION)) {
                waiting.pending.filterNot { it.method == "PUT" && it.path == pending.path }
            } else {
                waiting.pending
            }
        save(waiting.copy(pending = older + pending))
    }

    @Synchronized
    fun all(): List<Pending> = waiting.pending

    @Synchronized
    fun sent(pending: Pending) = save(waiting.copy(pending = waiting.pending - pending))

    /** The server named what this phone made offline: later writes and kept answers use its id. */
    @Synchronized
    fun named(
        madeAs: String,
        serverId: String,
    ) {
        save(waiting.copy(ids = waiting.ids + (madeAs to serverId)))
        store.renamed(madeAs, serverId)
    }

    @Synchronized
    fun serverIdOf(madeAs: String): String? = waiting.ids[madeAs]

    /** Another reader signed in: this one's unsent writes are not theirs to send. */
    @Synchronized
    fun clear() = save(Waiting())

    private fun save(next: Waiting) {
        waiting = next
        disk.save(next)
    }
}
