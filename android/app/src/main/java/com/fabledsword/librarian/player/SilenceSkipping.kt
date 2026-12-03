package com.fabledsword.librarian.player

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Whether the player passes over the quiet between sentences. Set
 * by the player screen and remembered; the service applies it to its
 * player, Media3's own silence skipping, as it changes.
 */
@Singleton
class SilenceSkipping
    @Inject
    constructor(
        private val prefs: ListeningPrefs,
    ) {
        private val mutable = MutableStateFlow(prefs.skipSilence())
        val on: StateFlow<Boolean> = mutable.asStateFlow()

        fun set(on: Boolean) {
            prefs.rememberSkipSilence(on)
            mutable.value = on
        }
    }
