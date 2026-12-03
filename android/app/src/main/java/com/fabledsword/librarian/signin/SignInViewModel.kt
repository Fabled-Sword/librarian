package com.fabledsword.librarian.signin

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fabledsword.librarian.session.SessionStore
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import javax.inject.Inject

/** Two steps: the address, then, once a server answered at it, the account. */
data class SignInUiState(
    val address: String = "",
    /** Null while still on the address step. */
    val server: Found.Server? = null,
    val username: String = "",
    val password: String = "",
    val busy: Boolean = false,
    val problem: String? = null,
) {
    override fun toString() = "SignInUiState(address=$address, server=$server, username=$username, busy=$busy)"
}

@HiltViewModel
class SignInViewModel
    @Inject
    constructor(
        private val auth: AuthRepository,
        store: SessionStore,
    ) : ViewModel() {
        private val mutable =
            MutableStateFlow(
                SignInUiState(address = store.lastServer().orEmpty(), username = store.lastUsername().orEmpty()),
            )
        val state: StateFlow<SignInUiState> = mutable.asStateFlow()

        fun address(typed: String) = mutable.update { it.copy(address = typed, problem = null) }

        fun username(typed: String) = mutable.update { it.copy(username = typed, problem = null) }

        fun password(typed: String) = mutable.update { it.copy(password = typed, problem = null) }

        fun changeServer() = mutable.update { it.copy(server = null, password = "", problem = null) }

        fun connect() =
            work { now ->
                when (val found = auth.find(now.address)) {
                    is Found.Server -> now.copy(server = found)
                    is Found.Problem -> now.copy(problem = found.message)
                }
            }

        fun signIn() =
            work { now ->
                val server = now.server
                val problem = if (server == null) null else auth.signIn(server.base, now.username, now.password)
                // The password is not kept once it has been used, whichever way it went.
                now.copy(password = "", problem = problem)
            }

        private fun work(step: suspend (SignInUiState) -> SignInUiState) {
            if (mutable.value.busy) return
            mutable.update { it.copy(busy = true, problem = null) }
            viewModelScope.launch {
                val next = step(mutable.value)
                mutable.value = next.copy(busy = false)
            }
        }
    }
