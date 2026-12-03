package com.fabledsword.librarian

import android.content.Context
import com.fabledsword.librarian.api.LibrarianApi
import com.fabledsword.librarian.api.LocalNetwork
import com.fabledsword.librarian.api.PlaybackApi
import com.fabledsword.librarian.api.httpClient
import com.fabledsword.librarian.library.LibraryChoice
import com.fabledsword.librarian.offline.OfflineAnswers
import com.fabledsword.librarian.offline.Replay
import com.fabledsword.librarian.player.AudioMarks
import com.fabledsword.librarian.player.ListeningPrefs
import com.fabledsword.librarian.player.PositionSaver
import com.fabledsword.librarian.reader.ReaderPrefs
import com.fabledsword.librarian.session.KeystoreTokenCipher
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionStore
import com.fabledsword.librarian.session.SharedPrefs
import com.fabledsword.librarian.update.SelfInstaller
import com.fabledsword.librarian.update.UpdateRepository
import com.fabledsword.librarian.update.UpdateTold
import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.android.qualifiers.ApplicationContext
import dagger.hilt.components.SingletonComponent
import okhttp3.OkHttpClient
import java.io.File
import javax.inject.Singleton

@Module
@InstallIn(SingletonComponent::class)
object AppModule {
    @Provides
    @Singleton
    fun sessionStore(
        @ApplicationContext context: Context,
    ): SessionStore {
        val prefs = context.getSharedPreferences("session", Context.MODE_PRIVATE)
        return SessionStore(SharedPrefs(prefs), KeystoreTokenCipher())
    }

    @Provides
    @Singleton
    fun client(
        session: Session,
        local: LocalNetwork,
    ): OkHttpClient = httpClient(session, local)

    @Provides
    @Singleton
    fun positionSaver(
        api: PlaybackApi,
        offline: OfflineAnswers,
        replay: Replay,
    ): PositionSaver = PositionSaver(api, offline, { replay.run() })

    @Provides
    @Singleton
    fun audioMarks(
        api: PlaybackApi,
        offline: OfflineAnswers,
        replay: Replay,
    ): AudioMarks = AudioMarks(api, offline, { replay.run() })

    @Provides
    @Singleton
    fun updates(
        api: LibrarianApi,
        @ApplicationContext context: Context,
    ): UpdateRepository {
        val dir = File(context.cacheDir, "update")
        return UpdateRepository(
            api,
            dir,
            BuildConfig.VERSION_CODE.toLong(),
            BuildConfig.VERSION_NAME,
            offers = !BuildConfig.DEBUG,
        )
    }

    /** The build the library last told of, and when. */
    @Provides
    @Singleton
    fun updateTold(
        @ApplicationContext context: Context,
    ): UpdateTold = UpdateTold(readerPrefs(context))

    /** Which library was open last, and the speed: the reader's, kept apart from the session's own file. */
    @Provides
    @Singleton
    fun libraryChoice(
        @ApplicationContext context: Context,
    ): LibraryChoice = LibraryChoice(readerPrefs(context))

    @Provides
    @Singleton
    fun listeningPrefs(
        @ApplicationContext context: Context,
    ): ListeningPrefs = ListeningPrefs(readerPrefs(context))

    @Provides
    @Singleton
    fun readerSettings(
        @ApplicationContext context: Context,
    ): ReaderPrefs = ReaderPrefs(readerPrefs(context))

    private fun readerPrefs(context: Context) =
        SharedPrefs(context.getSharedPreferences("reader", Context.MODE_PRIVATE))

    @Provides
    @Singleton
    fun installer(
        @ApplicationContext context: Context,
    ): SelfInstaller = SelfInstaller(context)
}
