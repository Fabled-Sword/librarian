package com.fabledsword.librarian.offline

import android.app.Notification
import androidx.annotation.OptIn
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.offline.Download
import androidx.media3.exoplayer.offline.DownloadManager
import androidx.media3.exoplayer.offline.DownloadNotificationHelper
import androidx.media3.exoplayer.offline.DownloadService
import androidx.media3.exoplayer.scheduler.Scheduler
import com.fabledsword.librarian.R
import dagger.hilt.EntryPoint
import dagger.hilt.InstallIn
import dagger.hilt.android.EntryPointAccessors
import dagger.hilt.components.SingletonComponent

/** The app's one download manager, reached from a service Media3 constructs. */
@EntryPoint
@InstallIn(SingletonComponent::class)
interface DownloadsEntry {
    fun downloadManager(): DownloadManager
}

/**
 * Runs kept books' downloads in the foreground, with their progress in a
 * notification, so they go on with the app away. No scheduler: a download
 * cut off by a lost network carries on the next time the app runs.
 */
@OptIn(UnstableApi::class)
class DownloadsService :
    DownloadService(
        NOTIFICATION_ID,
        UPDATE_MS,
        CHANNEL,
        R.string.downloads_channel,
        R.string.downloads_channel_about,
    ) {
    override fun getDownloadManager(): DownloadManager =
        EntryPointAccessors.fromApplication(applicationContext, DownloadsEntry::class.java).downloadManager()

    override fun getScheduler(): Scheduler? = null

    override fun getForegroundNotification(
        downloads: List<Download>,
        notMetRequirements: Int,
    ): Notification =
        DownloadNotificationHelper(this, CHANNEL)
            .buildProgressNotification(this, R.drawable.ic_download, null, null, downloads, notMetRequirements)

    private companion object {
        const val NOTIFICATION_ID = 2
        const val CHANNEL = "downloads"
        const val UPDATE_MS = 1_000L
    }
}
