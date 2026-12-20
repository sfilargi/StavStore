package com.looker.droidify.stavstore

import android.app.Activity
import android.app.job.JobInfo
import android.app.job.JobScheduler
import android.content.ComponentName
import android.content.Context
import android.os.Build
import android.util.Log
import com.looker.droidify.BuildConfig
import com.looker.droidify.datastore.model.AutoSync
import com.looker.droidify.service.SyncService
import androidx.work.NetworkType
import com.looker.droidify.sync.SyncPreference
import com.looker.droidify.sync.toJobNetworkType
import com.looker.droidify.utility.common.Constants
import com.looker.droidify.utility.common.extension.jobScheduler
import org.unifiedpush.android.connector.UnifiedPush
import org.unifiedpush.android.connector.data.ResolvedDistributor
import java.net.URI

/**
 * StavStore push (docs/ARCHITECTURE.md "Push"): the app registers with the phone's UnifiedPush
 * distributor (e.g. ntfy), sends the endpoint to the catalog server (POST /push/register), and the
 * server pushes "sync" to it whenever the index changes. Each push runs the same sync job as the
 * periodic one (sync, then auto-update), so updates arrive within seconds instead of up to 12 h.
 * Without a distributor nothing changes: the periodic sync still runs.
 */
object StavPush {
    private const val TAG = "StavPush"
    private const val PREFS = "stavstore_push"
    private const val KEY_ENDPOINT = "endpoint"
    private const val KEY_LAST_REGISTER = "last_register"
    private const val KEY_ASKED = "asked_distributor"
    private const val MESSAGE_FOR_DISTRIBUTOR = "StavStore app updates"
    private const val REFRESH_MS = 24L * 60 * 60 * 1000

    /** Catalog server base URL ("https://apk.lan.stavros.fi") from the built-in repo URL, or null. */
    fun serverBase(repoUrl: String = BuildConfig.STAV_REPO_URL): String? {
        val u = repoUrl.trim().trimEnd('/')
        if (u.isEmpty()) return null
        if (u.endsWith("/fdroid/repo")) return u.removeSuffix("/fdroid/repo")
        return runCatching {
            val uri = URI(u)
            if (uri.scheme == null || uri.rawAuthority == null) null else "${uri.scheme}://${uri.rawAuthority}"
        }.getOrNull()
    }

    private fun prefs(context: Context) = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    /**
     * App start (no UI): re-register with the saved distributor at most once a day, or start with
     * the user's default / only distributor. A distributor answers every register with the endpoint.
     */
    fun refresh(context: Context) {
        if (serverBase() == null) return
        val ctx = context.applicationContext
        try {
            if (UnifiedPush.getAckDistributor(ctx) != null) {
                val last = prefs(ctx).getLong(KEY_LAST_REGISTER, 0)
                if (System.currentTimeMillis() - last < REFRESH_MS) return
            } else {
                val resolved = UnifiedPush.resolveDefaultDistributor(ctx)
                if (resolved !is ResolvedDistributor.Found) return
                UnifiedPush.saveDistributor(ctx, resolved.packageName)
            }
            register(ctx)
        } catch (e: Exception) {
            Log.w(TAG, "refresh failed", e)
        }
    }

    /** MainActivity: [refresh]; with several distributors and no default, ask once (OS dialog). */
    fun setup(activity: Activity) {
        if (serverBase() == null) return
        val ctx = activity.applicationContext
        try {
            if (UnifiedPush.getAckDistributor(ctx) == null &&
                UnifiedPush.resolveDefaultDistributor(ctx) == ResolvedDistributor.ToSelect
            ) {
                val p = prefs(ctx)
                if (p.getBoolean(KEY_ASKED, false)) return
                p.edit().putBoolean(KEY_ASKED, true).apply()
                UnifiedPush.tryUseDefaultDistributor(activity) { ok -> if (ok) register(ctx) }
                return
            }
            refresh(ctx)
        } catch (e: Exception) {
            Log.w(TAG, "setup failed", e)
        }
    }

    private fun register(ctx: Context) {
        UnifiedPush.register(ctx, messageForDistributor = MESSAGE_FOR_DISTRIBUTOR)
        prefs(ctx).edit().putLong(KEY_LAST_REGISTER, System.currentTimeMillis()).apply()
    }

    /** Distributor gave an endpoint: send it to the server; drop the previous one there. */
    fun onNewEndpoint(context: Context, url: String) {
        val p = prefs(context)
        val old = p.getString(KEY_ENDPOINT, null)
        p.edit().putString(KEY_ENDPOINT, url).apply()
        StavPushJob.schedule(context, StavPushJob.REGISTER, url)
        if (old != null && old != url) StavPushJob.schedule(context, StavPushJob.UNREGISTER, old)
    }

    /** Distributor removed the registration (uninstalled, or the user unsubscribed in it). */
    fun onUnregistered(context: Context) {
        val p = prefs(context)
        val old = p.getString(KEY_ENDPOINT, null)
        p.edit().remove(KEY_ENDPOINT).remove(KEY_LAST_REGISTER).apply()
        if (old != null) StavPushJob.schedule(context, StavPushJob.UNREGISTER, old)
    }

    /**
     * A push arrived: run the sync job now (SyncService.Job, the periodic job's service: sync then
     * auto-update) under the same network/charging conditions as the user's auto-sync setting.
     */
    fun onMessage(context: Context, autoSync: AutoSync) {
        val conditions = when (autoSync) {
            AutoSync.NEVER -> return
            AutoSync.ALWAYS -> SyncPreference(NetworkType.CONNECTED)
            AutoSync.WIFI_ONLY -> SyncPreference(NetworkType.UNMETERED)
            AutoSync.WIFI_PLUGGED_IN -> SyncPreference(NetworkType.UNMETERED, pluggedIn = true)
        }
        val js = context.jobScheduler ?: return
        fun build(expedited: Boolean): JobInfo =
            JobInfo.Builder(Constants.JOB_ID_PUSH_SYNC, ComponentName(context, SyncService.Job::class.java))
                .setRequiredNetworkType(conditions.toJobNetworkType())
                .apply {
                    if (conditions.pluggedIn) setRequiresCharging(true)
                    // expedited jobs allow only a network constraint
                    if (expedited && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) setExpedited(true)
                }
                .build()
        val expedite = !conditions.pluggedIn
        val result = runCatching { js.schedule(build(expedite)) }.getOrDefault(JobScheduler.RESULT_FAILURE)
        if (result != JobScheduler.RESULT_SUCCESS && expedite) js.schedule(build(false))
    }
}
