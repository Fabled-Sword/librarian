package com.fabledsword.librarian.account

import com.fabledsword.librarian.api.LibrarianApi
import com.fabledsword.librarian.api.User
import com.fabledsword.librarian.api.apiCall
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Who is signed in, and so what they may do: asked of the server once per
 * sign-in rather than on every page that draws a control. Another sign-in, or
 * the same person signing in again, asks again.
 */
@Singleton
class Me
    @Inject
    constructor(
        private val api: LibrarianApi,
        private val session: Session,
    ) {
        private var known: Pair<String, User>? = null

        suspend fun user(): User {
            val token = (session.state.value as? SessionState.SignedIn)?.token.orEmpty()
            val held = known?.takeIf { it.first == token }?.second
            return held ?: apiCall { api.me() }.also { known = token to it }
        }
    }
