package com.fabledsword.librarian.api

import java.net.Inet6Address
import java.net.InetAddress
import java.net.URI
import java.net.UnknownHostException
import java.util.concurrent.ConcurrentHashMap
import javax.inject.Inject
import javax.inject.Singleton

/**
 * NO PASSWORD OR TOKEN OVER PLAIN HTTP TO A PUBLIC ADDRESS.
 *
 * Self-hosted Librarians commonly run plain HTTP on a LAN, at an address like
 * http://librarian.lan, and that keeps working: the app never forces HTTPS.
 * What it refuses is http:// to an address on the internet, where a password
 * or the session token would cross networks the reader does not own, readable
 * by anyone on the way.
 *
 * network_security_config cannot say this — it permits cleartext app-wide,
 * because a host typed at runtime cannot be listed in it — so it is said here,
 * in code, and every call to the signed-in server passes through it.
 *
 * Decided by where the name really goes: a public name pointing at a private
 * address is local, and an address is local only when EVERY address it
 * resolves to is. The name's shape (.local, .internal, a single label) decides
 * only when it cannot be resolved at all.
 */
@Singleton
class LocalNetwork(
    private val resolve: (String) -> List<InetAddress>,
) {
    @Inject
    constructor() : this({ host -> InetAddress.getAllByName(host).toList() })

    private val verdicts = ConcurrentHashMap<String, Boolean>()

    /**
     * Whether a credential may be sent to [base]. Blocking — it may resolve a
     * name — so it is called from an OkHttp thread or Dispatchers.IO.
     */
    fun mayCarryCredentials(base: String): Boolean {
        val uri = runCatching { URI(base) }.getOrNull()
        val host = uri?.host?.trim('[', ']')?.lowercase()
        return when {
            uri == null -> false
            uri.scheme.equals("https", ignoreCase = true) -> true
            host == null -> false
            else -> isLocalHost(host)
        }
    }

    /**
     * [mayCarryCredentials], decided once per server for the life of the
     * process: the signed-in server is asked about on every call, and a name
     * lookup on each would be a DNS query per request.
     */
    fun mayCarryCredentialsCached(base: String): Boolean = verdicts.getOrPut(base) { mayCarryCredentials(base) }

    private fun isLocalHost(host: String): Boolean {
        val addresses =
            try {
                resolve(host)
            } catch (_: UnknownHostException) {
                null
            } catch (_: SecurityException) {
                null
            }
        return if (addresses == null) looksLocal(host) else addresses.isNotEmpty() && addresses.all(::isLocalAddress)
    }

    companion object {
        /** What the reader is told, wherever the refusal happens. */
        const val REFUSED =
            "This server is on the internet and its address starts with http://, so your password " +
                "would travel unencrypted. Use its https:// address."
    }
}

/** Names that only mean something on a local network. */
fun looksLocal(host: String): Boolean =
    host == "localhost" ||
        !host.contains('.') ||
        LOCAL_SUFFIXES.any { host.endsWith(it) }

private val LOCAL_SUFFIXES = listOf(".local", ".internal", ".lan", ".home.arpa", ".localhost")

private const val CGNAT_FIRST = 100
private const val CGNAT_SECOND_LOW = 64
private const val CGNAT_SECOND_HIGH = 127
private const val ULA_MASK = 0xfe
private const val ULA_PREFIX = 0xfc
private const val BYTE = 0xff

/**
 * Loopback, private (RFC 1918 and IPv6 unique-local), link-local, CGNAT
 * (100.64/10, which Tailscale uses) and the unspecified address.
 */
fun isLocalAddress(address: InetAddress): Boolean {
    val bytes = address.address
    return address.isLoopbackAddress ||
        address.isSiteLocalAddress ||
        address.isLinkLocalAddress ||
        address.isAnyLocalAddress ||
        (
            address !is Inet6Address &&
                (bytes[0].toInt() and BYTE) == CGNAT_FIRST &&
                (bytes[1].toInt() and BYTE) in CGNAT_SECOND_LOW..CGNAT_SECOND_HIGH
        ) ||
        (address is Inet6Address && (bytes[0].toInt() and ULA_MASK) == ULA_PREFIX)
}
