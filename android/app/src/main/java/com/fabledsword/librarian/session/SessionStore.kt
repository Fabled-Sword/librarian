package com.fabledsword.librarian.session

import android.content.SharedPreferences
import androidx.core.content.edit
import java.util.Base64

/** The few strings the session keeps on disk. An interface so the store can be tested off a device. */
interface Prefs {
    fun get(key: String): String?

    fun put(values: Map<String, String>)

    fun remove(key: String)
}

class SharedPrefs(
    private val prefs: SharedPreferences,
) : Prefs {
    override fun get(key: String): String? = prefs.getString(key, null)

    override fun put(values: Map<String, String>) = prefs.edit { values.forEach { (k, v) -> putString(k, v) } }

    override fun remove(key: String) = prefs.edit { remove(key) }
}

/**
 * The session on disk: the server's address and the username in the clear, so
 * sign-in can offer them again, and the token sealed by [TokenCipher].
 */
class SessionStore(
    private val prefs: Prefs,
    private val cipher: TokenCipher,
) {
    fun load(): SessionState {
        val server = prefs.get(KEY_SERVER)
        val sealed = prefs.get(KEY_TOKEN)
        val token = sealed?.let(::open)
        if (sealed != null && token == null) {
            prefs.remove(KEY_TOKEN)
        }
        return if (server != null && token != null) {
            SessionState.SignedIn(server, token, lastUsername().orEmpty())
        } else {
            SessionState.SignedOut(if (sealed != null) UNREADABLE else null)
        }
    }

    fun save(
        server: String,
        token: String,
        username: String,
    ) {
        val sealed = Base64.getEncoder().encodeToString(cipher.seal(token.toByteArray(Charsets.UTF_8)))
        prefs.put(mapOf(KEY_SERVER to server, KEY_TOKEN to sealed, KEY_USERNAME to username))
    }

    /** Forgets the token. The address and username stay, for the next sign-in. */
    fun clear() = prefs.remove(KEY_TOKEN)

    fun lastServer(): String? = prefs.get(KEY_SERVER)

    fun lastUsername(): String? = prefs.get(KEY_USERNAME)

    // Null when the device can no longer open it: the Keystore key is gone, as
    // after a restore onto another phone.
    private fun open(sealed: String): String? =
        runCatching { String(cipher.open(Base64.getDecoder().decode(sealed)), Charsets.UTF_8) }.getOrNull()

    private companion object {
        const val KEY_SERVER = "server"
        const val KEY_TOKEN = "token"
        const val KEY_USERNAME = "username"
        const val UNREADABLE = "This phone could no longer read your saved session. Sign in again."
    }
}
