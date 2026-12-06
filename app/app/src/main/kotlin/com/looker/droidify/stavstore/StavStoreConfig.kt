package com.looker.droidify.stavstore

import android.util.Base64
import com.looker.droidify.BuildConfig
import com.looker.droidify.model.Repository

/**
 * StavStore build-time configuration. Values come from app/stavstore.properties
 * (gitignored; see docs/OPERATIONS.md) and are compiled into BuildConfig.
 */
object StavStoreConfig {

    fun repository(): Repository? {
        val address = BuildConfig.STAV_REPO_URL.trim().trimEnd('/')
        if (address.isEmpty()) return null
        return Repository.defaultRepository(
            address = address,
            name = "StavStore",
            description = "Self-hosted StavStore catalog.",
            enabled = true,
            fingerprint = BuildConfig.STAV_REPO_FINGERPRINT.trim().uppercase(),
            authentication = authorization(),
        )
    }

    /** Basic auth header for the built-in repo, or "" (no auth). */
    fun authorization(): String = authentication(BuildConfig.STAV_REPO_USER, BuildConfig.STAV_REPO_PASS)

    /** Same format EditRepositoryFragment stores: "Basic base64(user:pass)". */
    private fun authentication(user: String, pass: String): String =
        if (user.isEmpty() || pass.isEmpty()) {
            ""
        } else {
            "Basic " + Base64.encodeToString("$user:$pass".toByteArray(Charsets.UTF_8), Base64.NO_WRAP)
        }
}
