package com.fabledsword.librarian.offline

import android.content.Context
import androidx.annotation.OptIn
import androidx.media3.common.util.UnstableApi
import androidx.media3.database.StandaloneDatabaseProvider
import androidx.media3.datasource.cache.Cache
import androidx.media3.datasource.cache.NoOpCacheEvictor
import androidx.media3.datasource.cache.SimpleCache
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.offline.DownloadManager
import com.fabledsword.librarian.session.SharedPrefs
import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.android.qualifiers.ApplicationContext
import dagger.hilt.components.SingletonComponent
import okhttp3.OkHttpClient
import java.io.File
import java.util.concurrent.Executors
import javax.inject.Singleton

/**
 * Where kept books live. Media3's own download machinery, already in the app
 * for the player, rather than a second downloader: the same cache the player
 * reads, resumable downloads, and a foreground service while they run.
 *
 * The cache never evicts on its own. A book half-evicted is no book at all
 * offline, so space is managed a whole book at a time ([Downloads]).
 */
@Module
@InstallIn(SingletonComponent::class)
@OptIn(UnstableApi::class)
object OfflineModule {
    @Provides
    @Singleton
    fun database(
        @ApplicationContext context: Context,
    ): StandaloneDatabaseProvider = StandaloneDatabaseProvider(context)

    @Provides
    @Singleton
    fun cache(
        @ApplicationContext context: Context,
        database: StandaloneDatabaseProvider,
    ): Cache = SimpleCache(File(context.filesDir, "books"), NoOpCacheEvictor(), database)

    @Provides
    @Singleton
    fun downloadManager(
        @ApplicationContext context: Context,
        database: StandaloneDatabaseProvider,
        cache: Cache,
        client: OkHttpClient,
    ): DownloadManager =
        DownloadManager(context, database, cache, OkHttpDataSource.Factory(client), Executors.newFixedThreadPool(2))
            .apply { maxParallelDownloads = 2 }

    @Provides
    @Singleton
    fun offlineStore(
        @ApplicationContext context: Context,
    ): OfflineStore = OfflineStore(File(context.filesDir, "offline.json"))

    @Provides
    @Singleton
    fun outbox(
        @ApplicationContext context: Context,
        store: OfflineStore,
    ): Outbox = Outbox(File(context.filesDir, "outbox.json"), store)

    @Provides
    @Singleton
    fun offlineAnswers(
        store: OfflineStore,
        outbox: Outbox,
    ): OfflineAnswers = OfflineAnswers(store, outbox)

    @Provides
    @Singleton
    fun replay(
        client: OkHttpClient,
        outbox: Outbox,
    ): Replay = Replay(client, outbox)

    @Provides
    @Singleton
    fun webCopy(
        @ApplicationContext context: Context,
        client: OkHttpClient,
    ): WebCopy = WebCopy(File(context.filesDir, "web"), client)

    @Provides
    @Singleton
    fun offlinePrefs(
        @ApplicationContext context: Context,
    ): OfflinePrefs = OfflinePrefs(SharedPrefs(context.getSharedPreferences("reader", Context.MODE_PRIVATE)))
}
