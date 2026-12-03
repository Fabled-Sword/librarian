package com.fabledsword.librarian.home

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import com.fabledsword.librarian.signin.AuthRepository
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import javax.inject.Inject

/**
 * Who is signed in, and the way out. It asks the server who the token belongs
 * to, so a token the server no longer honours sends the reader back to sign-in
 * at once.
 */
@HiltViewModel
class HomeViewModel
    @Inject
    constructor(
        private val auth: AuthRepository,
        private val session: Session,
    ) : ViewModel() {
        private val mutable = MutableStateFlow("")
        val greeting: StateFlow<String> = mutable.asStateFlow()

        /** The signed-in server's address, which the web app is opened at. */
        val server: String
            get() = (session.state.value as? SessionState.SignedIn)?.server.orEmpty()

        init {
            viewModelScope.launch {
                mutable.value =
                    try {
                        val me = auth.me()
                        "Signed in as ${me.displayName.ifBlank { me.username }}."
                    } catch (failure: ApiFailure) {
                        failure.message.orEmpty()
                    }
            }
        }

        fun signOut() {
            viewModelScope.launch { auth.signOut() }
        }
    }
