package com.fabledsword.librarian

import android.app.Application
import androidx.hilt.work.HiltWorkerFactory
import androidx.work.Configuration
import com.fabledsword.librarian.offline.Downloads
import com.fabledsword.librarian.offline.Reconnect
import dagger.hilt.android.HiltAndroidApp
import javax.inject.Inject

@HiltAndroidApp
class LibrarianApplication :
    Application(),
    Configuration.Provider {
    @Inject
    lateinit var reconnect: Reconnect

    // Made at launch, not when a screen first asks: it is what notices another
    // reader has signed in, before their predecessor's kept books can be opened.
    @Inject
    lateinit var downloads: Downloads

    @Inject
    lateinit var workerFactory: HiltWorkerFactory

    // WorkManager asks for this when first used, after Hilt has injected the
    // factory, so its workers are built with their dependencies.
    override val workManagerConfiguration: Configuration
        get() = Configuration.Builder().setWorkerFactory(workerFactory).build()

    override fun onCreate() {
        super.onCreate()
        // Writes made offline go once the server answers again.
        reconnect.start()
    }
}
