package com.looker.droidify.stavstore

import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context
import android.os.PersistableBundle
import android.util.Log
import com.looker.droidify.utility.common.Constants
import com.looker.droidify.utility.common.extension.jobScheduler
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL

/**
 * Sends an endpoint to the catalog server (POST /push/register or /push/unregister) as a
 * JobScheduler job, so it waits for a network and retries with backoff.
 */
class StavPushJob : JobService() {
    override fun onStartJob(params: JobParameters): Boolean {
        val action = params.extras.getString(EXTRA_ACTION) ?: return false
        val endpoint = params.extras.getString(EXTRA_ENDPOINT) ?: return false
        Thread {
            val retry = try {
                val code = post(action, endpoint)
                Log.i(TAG, "$action: HTTP $code")
                code !in 200..499 // 4xx (refused, push off on the server) won't change on retry
            } catch (e: Exception) {
                Log.w(TAG, "$action failed", e)
                true
            }
            jobFinished(params, retry)
        }.start()
        return true
    }

    override fun onStopJob(params: JobParameters): Boolean = true

    private fun post(action: String, endpoint: String): Int {
        val base = StavPush.serverBase() ?: return 400
        val conn = URL("$base/push/$action").openConnection() as HttpURLConnection
        try {
            conn.requestMethod = "POST"
            conn.connectTimeout = 15_000
            conn.readTimeout = 15_000
            conn.doOutput = true
            conn.setRequestProperty("Content-Type", "application/json")
            StavStoreConfig.authorization().takeIf { it.isNotEmpty() }?.let {
                conn.setRequestProperty("Authorization", it)
            }
            conn.outputStream.use { it.write(JSONObject().put("endpoint", endpoint).toString().toByteArray()) }
            return conn.responseCode
        } finally {
            conn.disconnect()
        }
    }

    companion object {
        private const val TAG = "StavPush"
        const val REGISTER = "register"
        const val UNREGISTER = "unregister"
        private const val EXTRA_ACTION = "action"
        private const val EXTRA_ENDPOINT = "endpoint"

        fun schedule(context: Context, action: String, endpoint: String) {
            val id = if (action == REGISTER) Constants.JOB_ID_PUSH_REGISTER else Constants.JOB_ID_PUSH_UNREGISTER
            val extras = PersistableBundle().apply {
                putString(EXTRA_ACTION, action)
                putString(EXTRA_ENDPOINT, endpoint)
            }
            context.jobScheduler?.schedule(
                JobInfo.Builder(id, ComponentName(context, StavPushJob::class.java))
                    .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                    .setBackoffCriteria(30_000, JobInfo.BACKOFF_POLICY_EXPONENTIAL)
                    .setPersisted(true)
                    .setExtras(extras)
                    .build(),
            )
        }
    }
}
