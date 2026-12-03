package com.fabledsword.librarian.update

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.IntentSender
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInstaller
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.ContextCompat
import androidx.core.content.IntentCompat
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import java.io.File
import kotlin.coroutines.resume

/** The platform's verdict on an install. */
sealed interface InstallOutcome {
    /** Seldom seen: the platform replaces this process the moment the new app lands. */
    data object Installed : InstallOutcome

    /** The reader declined the platform's dialog. Not a failure. */
    data object Cancelled : InstallOutcome

    /** [reason] is the platform's own, where it gave one. */
    data class Failed(
        val reason: String?,
    ) : InstallOutcome
}

/**
 * Installs a downloaded app over this one through a PackageInstaller session,
 * because a session reports a verdict,
 * where handing the file to a viewer intent reports nothing, and on Android 12
 * and later a session is how an app updating itself installs without a dialog
 * (USER_ACTION_NOT_REQUIRED with UPDATE_PACKAGES_WITHOUT_USER_ACTION, for an
 * app targeting API 29 or later that installed itself).
 *
 * The reader still has to allow "install unknown apps" for Librarian once; a
 * silent update is not silent permission.
 */
class SelfInstaller(
    private val context: Context,
) {
    fun mayInstall(): Boolean = context.packageManager.canRequestPackageInstalls()

    /** Opens the system's "install unknown apps" page for Librarian. */
    fun askToInstall() {
        val intent = Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:${context.packageName}"))
        context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }

    /**
     * Stages [apk] and commits it, suspending until the platform decides. On a
     * successful update this seldom returns, because the process is replaced.
     */
    suspend fun install(apk: File): InstallOutcome {
        val staged = withContext(Dispatchers.IO) { runCatching { stage(apk) } }
        return staged.fold(onSuccess = { awaitCommit(it) }, onFailure = { InstallOutcome.Failed(it.message) })
    }

    private fun stage(apk: File): Int {
        val installer = context.packageManager.packageInstaller
        val id = installer.createSession(params())
        installer.openSession(id).use { session ->
            session.openWrite(STAGED_NAME, 0L, apk.length()).use { sink ->
                apk.inputStream().use { it.copyTo(sink) }
                // The platform reads the staged bytes at commit; unflushed ones
                // read as a truncated APK.
                session.fsync(sink)
            }
        }
        return id
    }

    private fun params(): PackageInstaller.SessionParams {
        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
        params.setAppPackageName(context.packageName)
        params.setInstallReason(PackageManager.INSTALL_REASON_USER)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            params.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
        }
        return params
    }

    /**
     * Commits and waits. A pending-user-action status is not a verdict: it is
     * the platform asking for its dialog, and the verdict follows in a second
     * broadcast, so the receiver stays registered across it.
     */
    private suspend fun awaitCommit(id: Int): InstallOutcome =
        suspendCancellableCoroutine { continuation ->
            val installer = context.packageManager.packageInstaller
            val receiver =
                object : BroadcastReceiver() {
                    override fun onReceive(
                        unused: Context,
                        intent: Intent,
                    ) {
                        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
                        if (status == PackageInstaller.STATUS_PENDING_USER_ACTION) {
                            confirm(intent)
                        } else {
                            context.unregisterReceiver(this)
                            val reason = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)
                            if (continuation.isActive) continuation.resume(outcome(status, reason))
                        }
                    }
                }
            val filter = IntentFilter(RESULT_ACTION)
            ContextCompat.registerReceiver(context, receiver, filter, ContextCompat.RECEIVER_NOT_EXPORTED)
            // Cancelled means whoever was waiting went away. The reader asked for
            // this install and it is already committed, so it is left to finish.
            continuation.invokeOnCancellation { runCatching { context.unregisterReceiver(receiver) } }
            runCatching { installer.openSession(id).use { it.commit(resultSender(id)) } }.onFailure { error ->
                runCatching { context.unregisterReceiver(receiver) }
                runCatching { installer.abandonSession(id) }
                if (continuation.isActive) continuation.resume(InstallOutcome.Failed(error.message))
            }
        }

    private fun resultSender(id: Int): IntentSender {
        // Addressed to this package, so no other app can answer it.
        val intent = Intent(RESULT_ACTION).setPackage(context.packageName)
        // Mutable: the platform writes its status into it.
        val flags =
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE
            } else {
                PendingIntent.FLAG_UPDATE_CURRENT
            }
        return PendingIntent.getBroadcast(context, id, intent, flags).intentSender
    }

    /**
     * Shows the platform's own confirm dialog, which arrives as an extra. Only a
     * system app's activity is started: below API 34 a runtime receiver cannot
     * be unexported, so another app could broadcast at it, and the genuine
     * dialog always belongs to the platform installer.
     */
    private fun confirm(result: Intent) {
        val pending = IntentCompat.getParcelableExtra(result, Intent.EXTRA_INTENT, Intent::class.java)
        if (pending != null && isSystemActivity(pending)) {
            context.startActivity(pending.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        }
    }

    private fun isSystemActivity(intent: Intent): Boolean {
        val flags = intent.resolveActivityInfo(context.packageManager, 0)?.applicationInfo?.flags ?: 0
        return (flags and (ApplicationInfo.FLAG_SYSTEM or ApplicationInfo.FLAG_UPDATED_SYSTEM_APP)) != 0
    }

    private fun outcome(
        status: Int,
        reason: String?,
    ): InstallOutcome =
        when (status) {
            PackageInstaller.STATUS_SUCCESS -> InstallOutcome.Installed
            PackageInstaller.STATUS_FAILURE_ABORTED -> InstallOutcome.Cancelled
            else -> InstallOutcome.Failed(reason)
        }

    private companion object {
        const val STAGED_NAME = "librarian-update"
        const val RESULT_ACTION = "com.fabledsword.librarian.INSTALL_RESULT"
    }
}
