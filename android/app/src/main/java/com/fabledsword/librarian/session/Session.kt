package com.fabledsword.librarian.session

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import javax.inject.Inject
import javax.inject.Singleton

sealed interface SessionState {
    /** [notice] says why, when the reader did not sign out themselves. */
    data class SignedOut(
        val notice: String? = null,
    ) : SessionState

    data class SignedIn(
        val server: String,
        val token: String,
        val username: String,
    ) : SessionState {
        override fun toString() = "SignedIn(server=$server, username=$username)"
    }
}

/** Whether the app is signed in, and to which server. The network layer reads it on every call. */
@Singleton
class Session
    @Inject
    constructor(
        private val store: SessionStore,
    ) {
        private val mutable = MutableStateFlow(store.load())
        val state: StateFlow<SessionState> = mutable.asStateFlow()

        @Synchronized
        fun signedIn(
            server: String,
            token: String,
            username: String,
        ) {
            store.save(server, token, username)
            mutable.value = SessionState.SignedIn(server, token, username)
        }

        @Synchronized
        fun signedOut() {
            store.clear()
            mutable.value = SessionState.SignedOut()
        }

        /**
         * The server refused [token]. Only that token is dropped: a refusal of a
         * call sent before the reader signed in again must not end the new
         * session.
         */
        @Synchronized
        fun ended(token: String) {
            val now = mutable.value
            if (now is SessionState.SignedIn && now.token == token) {
                store.clear()
                mutable.value = SessionState.SignedOut(ENDED)
            }
        }

        /**
         * The app will not send this session's token to [server]. The
         * session is forgotten on this phone without telling the server, since
         * telling it would mean sending the token.
         */
        @Synchronized
        fun refusedPlainHttp(
            server: String,
            notice: String,
        ) {
            val now = mutable.value
            if (now is SessionState.SignedIn && now.server == server) {
                store.clear()
                mutable.value = SessionState.SignedOut(notice)
            }
        }

        private companion object {
            const val ENDED = "Your session ended. Sign in again."
        }
    }
