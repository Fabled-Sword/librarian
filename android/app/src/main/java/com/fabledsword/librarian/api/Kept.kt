package com.fabledsword.librarian.api

import okhttp3.Cache
import okhttp3.CacheControl
import okhttp3.Interceptor
import okhttp3.OkHttpClient
import okhttp3.Response
import java.io.File
import java.io.IOException
import java.net.HttpURLConnection.HTTP_GATEWAY_TIMEOUT
import javax.inject.Qualifier

// THE SERVER'S ANSWERS, KEPT ON THE PHONE. The library's pages are its
// answers: the libraries, the shelves, a book, an author, a series, and
// their covers. Each is kept as it last came, so a page opens on what it
// showed last while the server is asked again, and with no server at all it
// is what the page shows.
//
// OkHttp's own cache, over the API client only. Audio and kept books go
// through the plain client: a cache in front of a stream would write every
// hour of it to disk a second time.

/** The API client, keeping what it is answered ([keptClient]). */
@Qualifier
@Retention(AnnotationRetention.BINARY)
annotation class Kept

/** The API asked only of what was kept, never the server ([savedOnly]). */
@Qualifier
@Retention(AnnotationRetention.BINARY)
annotation class Saved

/** How much of the server's answers the phone keeps, covers included; the least recently used go first. */
const val KEPT_BYTES = 64L * 1024 * 1024

fun keptAnswers(dir: File): Cache = Cache(dir, KEPT_BYTES)

/**
 * [base], keeping its answers in [cache] and answering from them when the
 * server cannot be reached. [signedIn] is who is signed in, as
 * `server|username`, or null when nobody is; [owner] keeps the answers theirs.
 */
fun keptClient(
    base: OkHttpClient,
    cache: Cache,
    owner: KeptOwner,
    signedIn: () -> String?,
): OkHttpClient =
    base
        .newBuilder()
        .cache(cache)
        .addInterceptor(KeptFor(owner, signedIn))
        .addInterceptor(KeptWhenUnreachable())
        .addNetworkInterceptor(KeepAnswers())
        .build()

/** [kept], answering only from what it kept: a page drawn at once, before the server is asked. */
fun savedOnly(kept: OkHttpClient): OkHttpClient = kept.newBuilder().addInterceptor(SavedOnly()).build()

/**
 * A read the server could not be reached for is answered as it was last
 * answered. With nothing kept, the call fails as it would have: the reader is
 * told the server could not be reached, not that a cache was empty.
 */
class KeptWhenUnreachable : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val request = chain.request()
        if (request.method != "GET") return chain.proceed(request)
        return try {
            chain.proceed(request)
        } catch (unreachable: IOException) {
            val kept = chain.proceed(request.newBuilder().cacheControl(CacheControl.FORCE_CACHE).build())
            if (kept.code == HTTP_GATEWAY_TIMEOUT) {
                kept.close()
                throw unreachable
            }
            kept
        }
    }
}

/** Every read answered from what was kept; nothing kept is the 504 OkHttp gives for it, a failed load. */
class SavedOnly : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val request = chain.request()
        if (request.method != "GET") return chain.proceed(request)
        return chain.proceed(request.newBuilder().cacheControl(CacheControl.FORCE_CACHE).build())
    }
}

/**
 * Which answers are kept. The server marks the API's answers no-store, for a
 * cache in FRONT of it, shared between people (internal/server). The phone's
 * own private cache keeps a JSON answer as already stale (max-age=0), so the
 * server is asked again every time it is online, and the kept answer is still
 * there to be forced. Not no-cache: OkHttp never answers a no-cache entry
 * without the network, not even when asked only for what it kept. An image
 * keeps the server's own word: covers are private and immutable. Anything
 * else — a book's file, an update — is not kept here.
 */
class KeepAnswers : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val response = chain.proceed(chain.request())
        val type = response.header("Content-Type").orEmpty()
        return when {
            type.startsWith("application/json") ->
                response
                    .newBuilder()
                    .header("Cache-Control", "max-age=0")
                    .removeHeader("Pragma")
                    .removeHeader("Expires")
                    .build()
            type.startsWith("image/") -> response
            else -> response.newBuilder().header("Cache-Control", "no-store").build()
        }
    }
}

/**
 * Asked before every call, so no answer is read or kept for anyone but the
 * reader signed in now — not even in the moment after another one signs in.
 */
class KeptFor(
    private val owner: KeptOwner,
    private val signedIn: () -> String?,
) : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        signedIn()?.let(owner::signedIn)
        return chain.proceed(chain.request())
    }
}

/**
 * Whose answers are kept. Another reader signing in on this phone must not
 * open on the last one's library, so the answers go when the owner changes,
 * and stay across a sign-out and back in by the same reader. Remembered in
 * [file], so a restart does not forget whose they are.
 */
class KeptOwner(
    private val cache: Cache,
    private val file: File,
) {
    private var known: String? = null

    @Synchronized
    fun signedIn(owner: String) {
        if (known == null) known = runCatching { file.readText() }.getOrNull()
        if (known == owner) return
        runCatching { cache.evictAll() }
        known = owner
        runCatching {
            file.parentFile?.mkdirs()
            file.writeText(owner)
        }
    }
}
