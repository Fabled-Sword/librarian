package com.fabledsword.librarian.signin

import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.LibrarianApi
import com.fabledsword.librarian.api.LocalNetwork
import com.fabledsword.librarian.api.LoginRequest
import com.fabledsword.librarian.api.User
import com.fabledsword.librarian.api.apiCall
import com.fabledsword.librarian.session.Session
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.net.HttpURLConnection.HTTP_NOT_FOUND
import javax.inject.Inject

/** What looking for a server at a typed address came to. */
sealed interface Found {
    data class Server(
        val base: String,
        val version: String,
    ) : Found

    /** In words for the reader. */
    data class Problem(
        val message: String,
    ) : Found
}

/** Finding the reader's server, signing in to it, and signing out. */
class AuthRepository
    @Inject
    constructor(
        private val api: LibrarianApi,
        private val session: Session,
        private val local: LocalNetwork = LocalNetwork(),
    ) {
        suspend fun find(typed: String): Found =
            when (val address = parseServerAddress(typed)) {
                is ServerAddress.Invalid -> Found.Problem(address.reason)
                is ServerAddress.Ok -> {
                    // A plain-HTTP candidate on the internet is dropped before it
                    // is asked anything: an address typed without a scheme
                    // then tries HTTPS only, and one typed as http:// is refused.
                    val allowed = address.candidates.filter { mayCarry(it) }
                    if (allowed.isEmpty()) Found.Problem(LocalNetwork.REFUSED) else findAmong(allowed)
                }
            }

        /**
         * The first candidate that answers as a Librarian. When none does, the
         * problem shown is the first from a candidate that answered at all: "that
         * is not a Librarian" says more than "nothing answered" at the other
         * scheme. When nothing answered anywhere, every address tried is named.
         */
        suspend fun findAmong(candidates: List<String>): Found {
            val attempts = mutableListOf<Attempt>()
            for (base in candidates) {
                val attempt = probe(base)
                if (attempt.found is Found.Server) return attempt.found
                attempts += attempt
            }
            return attempts.firstOrNull { it.answered }?.found
                ?: Found.Problem("Nothing answered at ${candidates.joinToString(" or ")}.")
        }

        /**
         * Signs in, asking for the long session: a phone stays signed in, and the
         * server renews the session while it is used. Null when it worked;
         * otherwise why not, in words for the reader.
         */
        suspend fun signIn(
            server: String,
            username: String,
            password: String,
        ): String? =
            if (!mayCarry(server)) {
                LocalNetwork.REFUSED
            } else {
                logIn(server, username, password)
            }

        private suspend fun mayCarry(base: String): Boolean =
            withContext(Dispatchers.IO) { local.mayCarryCredentials(base) }

        private suspend fun logIn(
            server: String,
            username: String,
            password: String,
        ): String? =
            try {
                val request = LoginRequest(username.trim(), password, remember = true)
                val answer = apiCall { api.login("$server/api/auth/login", request) }
                session.signedIn(server, answer.token, answer.user.username)
                null
            } catch (failure: ApiFailure) {
                signInProblem(failure)
            }

        /**
         * Ends the session on the server if it can be reached, and forgets the
         * token either way: a reader must never be stuck signed in to a server
         * that has gone.
         */
        suspend fun signOut() {
            runCatching { apiCall { api.logout() } }
            session.signedOut()
        }

        suspend fun me(): User = apiCall { api.me() }

        private suspend fun probe(base: String): Attempt =
            try {
                apiCall { api.setupStatus("$base/api/auth/setup") }
                val version = apiCall { api.version("$base/version") }.version
                Attempt(Found.Server(base, version), answered = true)
            } catch (failure: ApiFailure) {
                failed(base, failure)
            }

        private fun failed(
            base: String,
            failure: ApiFailure,
        ): Attempt {
            val message =
                when {
                    failure is ApiFailure.Unreachable -> "Nothing answered at $base."
                    failure is ApiFailure.Server && failure.status != HTTP_NOT_FOUND ->
                        "$base answered: ${failure.message}"
                    else -> "$base answered, but it is not a Fabled Librarian server."
                }
            return Attempt(Found.Problem(message), answered = failure !is ApiFailure.Unreachable)
        }

        private fun signInProblem(failure: ApiFailure): String =
            when (failure) {
                is ApiFailure.Unreachable -> "The server stopped answering. Check your connection and try again."
                is ApiFailure.Server, is ApiFailure.Unreadable -> failure.message.orEmpty()
            }

        private class Attempt(
            val found: Found,
            val answered: Boolean,
        )
    }
