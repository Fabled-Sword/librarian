package com.fabledsword.librarian.api

import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.components.SingletonComponent
import retrofit2.Retrofit
import javax.inject.Singleton

/** The server's API, one interface per part of it, all over the one signed-in client. */
@Module
@InstallIn(SingletonComponent::class)
object ApiModule {
    @Provides
    @Singleton
    fun api(retrofit: Retrofit): LibrarianApi = retrofit.create(LibrarianApi::class.java)

    @Provides
    @Singleton
    fun libraryApi(retrofit: Retrofit): LibraryApi = retrofit.create(LibraryApi::class.java)

    @Provides
    @Singleton
    fun catalogueApi(retrofit: Retrofit): CatalogueApi = retrofit.create(CatalogueApi::class.java)

    @Provides
    @Singleton
    fun readingApi(retrofit: Retrofit): ReadingApi = retrofit.create(ReadingApi::class.java)

    @Provides
    @Singleton
    fun playbackApi(retrofit: Retrofit): PlaybackApi = retrofit.create(PlaybackApi::class.java)

    @Provides
    @Singleton
    fun accountApi(retrofit: Retrofit): AccountApi = retrofit.create(AccountApi::class.java)

    @Provides
    @Singleton
    fun hardcoverApi(retrofit: Retrofit): HardcoverApi = retrofit.create(HardcoverApi::class.java)
}
