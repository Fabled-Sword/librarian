package com.fabledsword.librarian.signin

import java.net.URI

/** What the reader typed as their server's address, read. */
sealed interface ServerAddress {
    /**
     * The base URLs to try, in order. An address typed with no scheme tries
     * HTTPS first and then plain HTTP, because self-hosted Librarians often run
     * HTTP on a LAN and a reader should not have to know which.
     */
    data class Ok(
        val candidates: List<String>,
    ) : ServerAddress

    /** Why it is not an address, in words for the reader. */
    data class Invalid(
        val reason: String,
    ) : ServerAddress
}

/**
 * Reads a typed server address. A path is kept, for a server behind a proxy
 * at a sub-path; a pasted `/api` on the end is taken off, since the app adds
 * it itself.
 */
fun parseServerAddress(typed: String): ServerAddress {
    val text = typed.trim()
    val hasScheme = text.contains("://")
    val uri =
        text
            .takeIf { it.isNotEmpty() }
            ?.let { runCatching { URI(if (hasScheme) it else "https://$it") }.getOrNull() }
    val scheme = uri?.scheme?.lowercase()
    return when {
        text.isEmpty() -> ServerAddress.Invalid("Enter your server's address.")
        uri == null || uri.host.isNullOrEmpty() -> ServerAddress.Invalid("That is not a web address.")
        scheme != "http" && scheme != "https" ->
            ServerAddress.Invalid("The address must start with http:// or https://.")
        else -> ServerAddress.Ok(candidates(uri, hasScheme))
    }
}

/**
 * What the sign-in screen says it will do with a typed address, in one line:
 * the scheme it was given, or both schemes in the order they are tried.
 */
fun addressHint(address: ServerAddress): String =
    when (address) {
        is ServerAddress.Invalid -> address.reason
        is ServerAddress.Ok ->
            if (address.candidates.size == 1) {
                "Will connect to ${address.candidates.first()}"
            } else {
                "Will try ${address.candidates.joinToString(", then ")}"
            }
    }

private fun candidates(
    uri: URI,
    hasScheme: Boolean,
): List<String> {
    val path =
        (uri.rawPath ?: "")
            .trimEnd('/')
            .removeSuffix("/api")
            .trimEnd('/')
    val rest = "://${uri.rawAuthority}$path"
    return if (hasScheme) {
        listOf(uri.scheme.lowercase() + rest)
    } else {
        listOf("https$rest", "http$rest")
    }
}
