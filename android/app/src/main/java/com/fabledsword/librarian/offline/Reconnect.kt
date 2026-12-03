package com.fabledsword.librarian.offline

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Sends what was written offline until the server has it: at launch, at once
 * when the phone gets a network back, and in between with backoff for as
 * long as anything waits ([Resend]). A network is not the server, so a run
 * that still finds nobody leaves the writes for the next try.
 */
@Singleton
class Reconnect
    @Inject
    constructor(
        @ApplicationContext private val context: Context,
        private val replay: Replay,
    ) {
        private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        private val resend = Resend(replay::waiting, { replay.run() })

        fun start() {
            scope.launch { resend.run() }
            val connectivity = context.getSystemService(ConnectivityManager::class.java) ?: return
            connectivity.registerDefaultNetworkCallback(
                object : ConnectivityManager.NetworkCallback() {
                    override fun onAvailable(network: Network) = resend.kick()
                },
            )
        }
    }
