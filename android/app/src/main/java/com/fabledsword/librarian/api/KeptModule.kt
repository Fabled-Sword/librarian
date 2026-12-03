package com.fabledsword.librarian.api

import android.content.Context
import com.fabledsword.librarian.library.LibraryRepository
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.android.qualifiers.ApplicationContext
import dagger.hilt.components.SingletonComponent
import okhttp3.Cache
import okhttp3.OkHttpClient
import retrofit2.Retrofit
import java.io.File
import javax.inject.Singleton

/** The server's answers kept on the phone (Kept.kt): what the library's pages open on, online or not. */
@Module
@InstallIn(SingletonComponent::class)
object KeptModule {
    @Provides
    @Singleton
    fun keptCache(
        @ApplicationContext context: Context,
    ): Cache = keptAnswers(File(context.filesDir, "answers"))

    @Provides
    @Singleton
    fun keptOwner(
        cache: Cache,
        @ApplicationContext context: Context,
    ): KeptOwner = KeptOwner(cache, File(context.filesDir, "answers-owner"))

    /** The API's client: keeps what it is answered. Book files and audio stay on the plain one. */
    @Provides
    @Singleton
    @Kept
    fun keptHttp(
        client: OkHttpClient,
        cache: Cache,
        owner: KeptOwner,
        session: Session,
    ): OkHttpClient =
        keptClient(client, cache, owner) {
            (session.state.value as? SessionState.SignedIn)?.let { "${it.server}|${it.username}" }
        }

    @Provides
    @Singleton
    fun sharedRetrofit(
        @Kept client: OkHttpClient,
    ): Retrofit = retrofit(client)

    /** The API answered only from what was kept: a page drawn at once, before the server is asked. */
    @Provides
    @Singleton
    @Saved
    fun savedRetrofit(
        @Kept client: OkHttpClient,
    ): Retrofit = retrofit(savedOnly(client))

    /** The library's pages as they were kept, for drawing before the server answers. */
    @Provides
    @Singleton
    @Saved
    fun savedLibrary(
        @Saved retrofit: Retrofit,
    ): LibraryRepository =
        LibraryRepository(
            retrofit.create(LibraryApi::class.java),
            retrofit.create(CatalogueApi::class.java),
            retrofit.create(ReadingApi::class.java),
        )
}
