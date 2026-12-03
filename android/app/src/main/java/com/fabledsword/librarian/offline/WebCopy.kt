package com.fabledsword.librarian.offline

import com.fabledsword.librarian.api.PLACEHOLDER_BASE
import com.fabledsword.librarian.api.wireJson
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import java.io.File
import java.io.IOException

/** A file of the reader's page, served from the phone's copy. */
class PageFile(
    val mime: String,
    val headers: Map<String, String>,
    val file: File,
)

@Serializable
private data class Listing(
    val build: String,
    val files: List<Listed> = emptyList(),
)

@Serializable
private data class Listed(
    val path: String,
    val size: Long = 0,
)

/**
 * The reader's page kept on the phone, so a kept ebook opens with no server
 * (docs/reader-bridge.md: "A host reading offline serves those as well, from
 * a copy it keeps"). The server lists its whole build (`/api/client/web`); the
 * copy is taken whole, in a folder of its own, and only then made current, so
 * a copy cut short is never served.
 *
 * Served while the server runs the same build, or while it cannot be reached.
 * Otherwise the WebView loads the server's own files, as it would anyway.
 */
class WebCopy(
    private val dir: File,
    private val client: OkHttpClient,
) {
    @Volatile private var known: String? = null

    @Volatile private var unreachable = false
    private val copying = Mutex()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    @Volatile private var checking: Deferred<Boolean>? = null

    /**
     * [ensure], run on the copy's own scope: a screen may stop waiting for it,
     * but a copy half taken is not abandoned with the screen.
     */
    fun check(): Deferred<Boolean> = checking?.takeIf { it.isActive } ?: scope.async { ensure() }.also { checking = it }

    /** Which build the phone has whole, if any. */
    fun current(): String? =
        try {
            File(dir, CURRENT)
                .takeIf { it.exists() }
                ?.readText()
                ?.trim()
                ?.takeIf { it.isNotEmpty() }
        } catch (ignored: IOException) {
            null
        }

    /**
     * Asks the server which build it runs and copies it when the phone's copy
     * is another. True when the copy now matches. Unreachable, the copy that is
     * here is served.
     */
    suspend fun ensure(): Boolean =
        withContext(Dispatchers.IO) {
            val listing =
                try {
                    get(LIST_PATH).use { if (it.isSuccessful) it.body?.string()?.let(::listingIn) else null }
                } catch (ignored: IOException) {
                    unreachable = true
                    null
                } ?: return@withContext false
            unreachable = false
            known = listing.build
            copying.withLock { current() == listing.build || copy(listing) }
        }

    /** Treat the server as gone, when asking it took too long to wait for. */
    fun assumeUnreachable() {
        if (known == null) unreachable = true
    }

    /** A page file in place of the server's, for a server-relative [path]; null leaves it to the WebView. */
    fun serve(path: String): PageFile? {
        val copy = current() ?: return null
        val clean = path.substringBefore('?').substringBefore('#')
        val shell = READER_PAGE.matches(clean)
        val file = if (shell) File(dir, "$copy/$SHELL") else File(dir, copy + clean)
        val inside = file.canonicalPath.startsWith(File(dir, copy).canonicalPath + File.separator)
        return when {
            !(unreachable || known == copy) || !inside || !file.isFile -> null
            shell -> PageFile("text/html", shellHeaders(copy), file)
            else -> PageFile(mimeOf(clean), emptyMap(), file)
        }
    }

    private fun copy(listing: Listing): Boolean {
        val partial = File(dir, "${listing.build}.partial").apply { deleteRecursively() }
        return try {
            for (listed in listing.files) {
                val target = File(partial, listed.path.trimStart('/'))
                if (!target.canonicalPath.startsWith(partial.canonicalPath + File.separator)) continue
                save(listed.path, target)
            }
            // The page itself, with the policy the server serves it under.
            get(SHELL_PATH).use { response ->
                if (!response.isSuccessful) throw IOException("the reader's page answered ${response.code}")
                File(partial, SHELL).writeBytes(response.body?.bytes() ?: ByteArray(0))
                File(partial, POLICY).writeText(response.header(CSP).orEmpty())
            }
            val whole = File(dir, listing.build).apply { deleteRecursively() }
            if (!partial.renameTo(whole)) throw IOException("could not move the copy into place")
            File(dir, CURRENT).writeText(listing.build)
            dir.listFiles()?.filter { it.isDirectory && it.name != listing.build }?.forEach { it.deleteRecursively() }
            true
        } catch (ignored: IOException) {
            partial.deleteRecursively()
            false
        }
    }

    private fun save(
        path: String,
        target: File,
    ) {
        get(path).use { response ->
            if (!response.isSuccessful) throw IOException("$path answered ${response.code}")
            target.parentFile?.mkdirs()
            response.body?.byteStream()?.use { input -> target.outputStream().use { input.copyTo(it) } }
        }
    }

    private fun shellHeaders(copy: String): Map<String, String> {
        val policy =
            try {
                File(dir, "$copy/$POLICY").readText()
            } catch (ignored: IOException) {
                ""
            }
        return if (policy.isEmpty()) emptyMap() else mapOf(CSP to policy)
    }

    private fun get(path: String): Response =
        client.newCall(Request.Builder().url(PLACEHOLDER_BASE.trimEnd('/') + path).build()).execute()

    private fun listingIn(text: String): Listing? =
        try {
            wireJson.decodeFromString<Listing>(text)
        } catch (ignored: SerializationException) {
            null
        }

    companion object {
        private const val CURRENT = "current"
        private const val SHELL = "reader.html"
        private const val POLICY = "reader.csp"
        private const val CSP = "Content-Security-Policy"
        private const val LIST_PATH = "/api/client/web"

        // Any book's reader page is the one shell; the id is the page's to read.
        private const val SHELL_PATH = "/books/offline/read"
        private val READER_PAGE = Regex("^/books/[^/]+/read/?$")

        private val MIMES =
            mapOf(
                "js" to "text/javascript",
                "mjs" to "text/javascript",
                "css" to "text/css",
                "html" to "text/html",
                "json" to "application/json",
                "svg" to "image/svg+xml",
                "png" to "image/png",
                "wasm" to "application/wasm",
                "woff2" to "font/woff2",
                "woff" to "font/woff",
                "ttf" to "font/ttf",
                "otf" to "font/otf",
            )

        fun mimeOf(path: String): String =
            MIMES[path.substringAfterLast('.', "").lowercase()] ?: "application/octet-stream"
    }
}
