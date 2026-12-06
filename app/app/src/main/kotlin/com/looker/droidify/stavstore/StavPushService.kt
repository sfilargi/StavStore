package com.looker.droidify.stavstore

import android.util.Log
import com.looker.droidify.datastore.SettingsRepository
import dagger.hilt.android.AndroidEntryPoint
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import org.unifiedpush.android.connector.FailedReason
import org.unifiedpush.android.connector.PushService
import org.unifiedpush.android.connector.data.PushEndpoint
import org.unifiedpush.android.connector.data.PushMessage
import javax.inject.Inject

/** Receives UnifiedPush events from the distributor (see [StavPush]). */
@AndroidEntryPoint
class StavPushService : PushService() {
    @Inject
    lateinit var settingsRepository: SettingsRepository

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    override fun onNewEndpoint(endpoint: PushEndpoint, instance: String) {
        StavPush.onNewEndpoint(applicationContext, endpoint.url)
    }

    // The content is ignored (the server sends "sync"); any message means "the index changed".
    override fun onMessage(message: PushMessage, instance: String) {
        val ctx = applicationContext
        scope.launch {
            StavPush.onMessage(ctx, settingsRepository.getInitial().autoSync)
        }
    }

    override fun onRegistrationFailed(reason: FailedReason, instance: String) {
        Log.w("StavPush", "registration failed: $reason")
    }

    override fun onUnregistered(instance: String) {
        StavPush.onUnregistered(applicationContext)
    }
}
