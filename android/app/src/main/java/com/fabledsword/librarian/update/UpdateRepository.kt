package com.fabledsword.librarian.update

import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.ClientVersion
import com.fabledsword.librarian.api.LibrarianApi
import com.fabledsword.librarian.api.apiCall
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import okhttp3.ResponseBody
import java.io.File
import java.io.InputStream
import java.io.OutputStream
import java.net.HttpURLConnection.HTTP_NOT_FOUND
import java.security.MessageDigest

/** What asking the server for its app came to. */
sealed interface Offer {
    /** The server's app is another build than this one, and installs over it. */
    data class Newer(
        val client: ClientVersion,
    ) : Offer

    /** This is the server's app, or a newer one, or the same app built again, or the server has none to offer. */
    data object Current : Offer

    data class Problem(
        val message: String,
    ) : Offer
}

/** What a download came to. */
sealed interface Download {
    data class Ready(
        val apk: File,
    ) : Download

    data class Problem(
        val message: String,
    ) : Download
}

/**
 * Whether the server offers a newer app than this one, and fetching it.
 *
 * Two questions, each asked of the value that answers it. MAY IT BE
 * INSTALLED is the version code's: the platform compares it when it installs,
 * so an offer made on it is an install the platform will take. IS IT THE SAME
 * APP is the name's: it comes from the newest commit that changed android/, so
 * two builds of one commit share it.
 *
 * The second question is the one that was missing. Every server image builds
 * the app again, at a later minute, so the code rises with every deploy while
 * the app does not change, and an app that asked only the first question was
 * offered itself after each one. The name is compared for equality only, never
 * for order: which build is newer stays the code's to say.
 *
 * A debug build is never offered one ([offers] false): it is signed with the
 * debug key, so the platform would refuse the release build over it anyway.
 */
class UpdateRepository(
    private val api: LibrarianApi,
    private val dir: File,
    private val installedCode: Long,
    private val installedName: String,
    private val offers: Boolean = true,
) {
    private val turns = Mutex()

    suspend fun check(): Offer =
        try {
            val client = if (offers) apiCall { api.clientVersion() } else null
            if (client != null && client.code > installedCode && client.version != installedName) {
                Offer.Newer(client)
            } else {
                Offer.Current
            }
        } catch (failure: ApiFailure) {
            noOffer(failure)
        }

    /**
     * The package for [client], when it is already here: fetched ahead on
     * Wi-Fi, or by an earlier Update. Only a package whose digest matched is
     * ever given its build's name, so one at that name, whole, is that build.
     */
    fun ready(client: ClientVersion): File? = waiting(client).takeIf { it.isFile && it.length() == client.sizeBytes }

    /**
     * The server's app, checked against the size and digest the server gave,
     * so what is handed to the installer is the build that was offered and
     * all of it. [progress] is called with 0 to 1 as it arrives.
     *
     * The one way a package arrives, whether the background fetch brought it
     * or the reader pressed Update. The two take turns, and each looks first
     * for what the other already brought, so nothing is downloaded twice.
     */
    suspend fun download(
        client: ClientVersion,
        progress: (Float) -> Unit,
    ): Download =
        turns.withLock {
            ready(client)?.let { Download.Ready(it) } ?: fetch(client, progress)
        }

    /** Drops every package here: the build they were for is installed, or no longer offered. */
    suspend fun tidy() {
        turns.withLock { withContext(Dispatchers.IO) { dir.listFiles()?.forEach { it.delete() } } }
    }

    /**
     * Writes to a part file and gives it the build's name only once its
     * digest matches, so a download cut off partway is never taken for one
     * that finished. Any package for another build goes then.
     */
    private suspend fun fetch(
        client: ClientVersion,
        progress: (Float) -> Unit,
    ): Download {
        val apk = waiting(client)
        val part = File(dir, apk.name + PART)
        return try {
            val digest =
                apiCall {
                    val body = api.download(client.apkUrl)
                    withContext(Dispatchers.IO) { save(body, part, client.sizeBytes, progress) }
                }
            withContext(Dispatchers.IO) {
                if (digest == client.sha256 && part.renameTo(apk)) {
                    dir.listFiles()?.filter { it != apk }?.forEach { it.delete() }
                    Download.Ready(apk)
                } else {
                    part.delete()
                    Download.Problem("The download did not match the app the server offered. Try again.")
                }
            }
        } catch (failure: ApiFailure) {
            part.delete()
            Download.Problem(failure.message.orEmpty())
        }
    }

    /** Where the package for [client] waits: named for its build, which the server gives one package. */
    private fun waiting(client: ClientVersion): File = File(dir, "librarian-${client.code}.apk")

    private fun noOffer(failure: ApiFailure): Offer =
        if (failure is ApiFailure.Server && failure.status == HTTP_NOT_FOUND && failure.code == NO_CLIENT) {
            Offer.Current
        } else {
            Offer.Problem(failure.message.orEmpty())
        }

    private companion object {
        const val PART = ".part"

        /** The server's code for "this server has no Android app to offer". */
        const val NO_CLIENT = "no_client_apk"
    }
}

/** Writes [body] to [file], reporting progress against [size], and returns the SHA-256 of what was written, in hex. */
internal fun save(
    body: ResponseBody,
    file: File,
    size: Long,
    progress: (Float) -> Unit,
): String {
    file.parentFile?.mkdirs()
    val digest = MessageDigest.getInstance("SHA-256")
    // Closing the stream closes the body.
    body.byteStream().use { input ->
        file.outputStream().use { output -> copy(input, output, digest) { written -> report(written, size, progress) } }
    }
    return digest.digest().joinToString("") { "%02x".format(it) }
}

private fun copy(
    input: InputStream,
    output: OutputStream,
    digest: MessageDigest,
    written: (Long) -> Unit,
) {
    val buffer = ByteArray(BUFFER_BYTES)
    var total = 0L
    var read = input.read(buffer)
    while (read >= 0) {
        output.write(buffer, 0, read)
        digest.update(buffer, 0, read)
        total += read
        written(total)
        read = input.read(buffer)
    }
}

private fun report(
    written: Long,
    size: Long,
    progress: (Float) -> Unit,
) {
    if (size > 0) progress((written.toFloat() / size).coerceAtMost(1f))
}

private const val BUFFER_BYTES = 64 * 1024
