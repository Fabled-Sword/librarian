package com.fabledsword.librarian.speaker

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.wifi.WifiManager
import android.os.Build
import android.os.PowerManager

/**
 * Keeps the phone listening to the speaker while a book plays on it, with
 * the screen off: the CPU awake for the asking each second, and Wi-Fi up
 * for the answers. Held only while a book is on a speaker.
 *
 * The wake lock is taken for a few minutes at a time and taken again at
 * each answer, so a phone that stops asking, for whatever reason, lets go
 * of it by itself.
 */
internal class Awake(
    context: Context,
) {
    private val app = context.applicationContext
    private val wifi =
        app.getSystemService(WifiManager::class.java)?.createWifiLock(wifiMode(), TAG)?.apply {
            setReferenceCounted(false)
        }
    private val wake =
        app.getSystemService(PowerManager::class.java)?.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, TAG)?.apply {
            setReferenceCounted(false)
        }

    /** Taken, or taken again for a fresh few minutes. */
    fun hold() {
        wake?.acquire(WAKE_MS)
        wifi?.takeUnless { it.isHeld }?.acquire()
    }

    fun release() {
        wake?.takeIf { it.isHeld }?.release()
        wifi?.takeIf { it.isHeld }?.release()
    }

    /**
     * Whether the phone is on a local network at all. A speaker that does
     * not answer a phone off the network has not gone anywhere.
     */
    fun onLan(): Boolean {
        val connectivity = app.getSystemService(ConnectivityManager::class.java) ?: return true
        val caps = connectivity.getNetworkCapabilities(connectivity.activeNetwork)
        return caps != null && LAN.any { caps.hasTransport(it) }
    }

    private companion object {
        const val TAG = "librarian:speaker"
        const val WAKE_MS = 5 * 60_000L
        val LAN = listOf(NetworkCapabilities.TRANSPORT_WIFI, NetworkCapabilities.TRANSPORT_ETHERNET)

        @Suppress("DEPRECATION")
        fun wifiMode(): Int =
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                WifiManager.WIFI_MODE_FULL_LOW_LATENCY
            } else {
                WifiManager.WIFI_MODE_FULL_HIGH_PERF
            }
    }
}
