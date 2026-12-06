package com.looker.droidify.stavstore

import com.looker.droidify.assets
import com.looker.droidify.data.model.fingerprint
import com.looker.droidify.index.IndexV1Parser
import com.looker.droidify.model.Product
import com.looker.droidify.model.Release
import com.looker.droidify.sync.JsonParser
import com.looker.droidify.sync.v2.model.IndexV2
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.util.jar.JarFile

/**
 * Feeds a repo index produced by the StavStore catalog server (server/, regenerated with
 * scripts/client-fixture.sh) through Droid-ify's own verification and parsers.
 */
@RunWith(RobolectricTestRunner::class)
class StavStoreIndexTest {

    private val pkg = "com.programminghoch10.RotationControl"
    private val apkSigner = "70692bac877fad4481f01c181125ebb66d0e234f45f7e88e4200fb566c7207c9"

    private fun expectedFingerprint() = assets("stavstore/fingerprint.txt")!!.readText().trim()

    private fun verifiedEntry(jarName: String, entryName: String): ByteArray {
        JarFile(assets("stavstore/$jarName")!!, true).use { jar ->
            val entry = jar.getJarEntry(entryName)
            assertNotNull("missing $entryName", entry)
            val bytes = jar.getInputStream(entry).use { it.readBytes() } // must be read before codeSigners
            val signers = entry.codeSigners
            assertNotNull("$entryName is not signed", signers)
            val fp = signers!!.single().signerCertPath.certificates.first().fingerprint()
            assertEquals(expectedFingerprint(), fp?.value)
            return bytes
        }
    }

    @Test
    fun `index-v1 jar verifies and parses`() {
        val json = verifiedEntry("index-v1.jar", "index-v1.json")
        val products = mutableListOf<Product>()
        val releaseMap = mutableMapOf<String, List<Release>>()
        var repoName = ""
        IndexV1Parser.parse(1L, json.inputStream(), object : IndexV1Parser.Callback {
            override fun onRepository(mirrors: List<String>, name: String, description: String, version: Int, timestamp: Long) {
                repoName = name
                assertTrue("index version must enable icons-<dpi>", version >= 11)
            }
            override fun onProduct(product: Product) { products += product }
            override fun onReleases(packageName: String, releases: List<Release>) {
                releaseMap[packageName] = releases
            }
        })
        assertEquals("StavStore", repoName)
        val product = products.single()
        assertEquals(pkg, product.packageName)
        assertEquals("RotationControl", product.name)
        assertEquals(43L, product.suggestedVersionCode)
        assertEquals("$pkg.png", product.icon)
        val rel = releaseMap.getValue(pkg)
        assertEquals(listOf(43L, 37L), rel.map { it.versionCode })
        rel.forEach {
            assertEquals(apkSigner, it.signature)
            assertEquals("sha256", it.hashType)
            assertEquals(64, it.hash.length)
            assertEquals("${pkg}_${it.versionCode}.apk", it.release)
        }
    }

    @Test
    fun `entry jar and index-v2 parse`() {
        val entry = verifiedEntry("entry.jar", "entry.json").decodeToString()
        assertTrue(entry.contains("/index-v2.json"))
        val index: IndexV2 = JsonParser.decodeFromString(assets("stavstore/index-v2.json")!!.readText())
        val p = index.packages.getValue(pkg)
        assertEquals(setOf(43L, 37L), p.versions.values.map { it.manifest.versionCode }.toSet())
        p.versions.values.forEach { assertEquals(listOf(apkSigner), it.manifest.signer?.sha256) }
    }
}
