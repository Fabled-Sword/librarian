package com.fabledsword.librarian.update

import android.content.Context
import androidx.hilt.work.HiltWorker
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import dagger.assisted.Assisted
import dagger.assisted.AssistedInject
import dagger.hilt.android.qualifiers.ApplicationContext
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Brings the newer app down before the reader is asked to install it, so
 * Install is one tap rather than a wait. It never installs and shows nothing:
 * whether to update stays the reader's.
 *
 * It asks the server again rather than being told what to fetch. WorkManager
 * may run it hours after it was asked for, when Wi-Fi comes, and by then the
 * server may offer another build.
 */
@HiltWorker
class UpdateFetchWorker
    @AssistedInject
    constructor(
        @Assisted context: Context,
        @Assisted params: WorkerParameters,
        private val updates: UpdateRepository,
    ) : CoroutineWorker(context, params) {
        override suspend fun doWork(): Result =
            when (val offer = updates.check()) {
                // A server out of reach is a phone away from home; the next check asks for this again.
                is Offer.Problem -> Result.success()
                Offer.Current -> {
                    updates.tidy()
                    Result.success()
                }
                is Offer.Newer ->
                    when (updates.download(offer.client) {}) {
                        is Download.Ready -> Result.success()
                        // A dropped connection is worth another go, after WorkManager's backoff; a few, not forever.
                        is Download.Problem -> if (runAttemptCount < TRIES) Result.retry() else Result.success()
                    }
            }

        private companion object {
            const val TRIES = 3
        }
    }

/**
 * Asks the platform to fetch the newer app when it is free to: on an
 * unmetered network, with the battery and storage not low. No setting turns
 * this onto mobile data, because the reader's Update still downloads at once
 * over whatever network there is; this only saves the wait.
 *
 * Kept rather than replaced, so a check every few minutes never restarts a
 * download already under way.
 */
@Singleton
class UpdateScheduler
    @Inject
    constructor(
        @ApplicationContext private val context: Context,
    ) {
        fun fetchAhead() {
            WorkManager.getInstance(context).enqueueUniqueWork(
                FETCHING,
                ExistingWorkPolicy.KEEP,
                OneTimeWorkRequestBuilder<UpdateFetchWorker>()
                    .setConstraints(
                        Constraints
                            .Builder()
                            .setRequiredNetworkType(NetworkType.UNMETERED)
                            .setRequiresBatteryNotLow(true)
                            .setRequiresStorageNotLow(true)
                            .build(),
                    ).build(),
            )
        }

        private companion object {
            const val FETCHING = "update-fetch"
        }
    }
