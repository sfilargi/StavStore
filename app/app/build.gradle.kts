import com.android.build.gradle.internal.tasks.factory.dependsOn
import java.util.Properties

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.ksp)
    alias(libs.plugins.hilt)
    alias(libs.plugins.kotlin.serialization)
    alias(libs.plugins.kotlin.parcelize)
    alias(libs.plugins.compose)
}

// StavStore: repo address/fingerprint/credentials are read from app/stavstore.properties
// (gitignored), or the file named by env STAV_PROPERTIES (used by scripts/e2e-emulator.sh).
// See docs/OPERATIONS.md. Missing file => no pre-configured repo.
val stavProps = Properties().apply {
    val f = System.getenv("STAV_PROPERTIES")?.let { file(it) } ?: rootProject.file("stavstore.properties")
    if (f.exists()) f.inputStream().use { load(it) }
}
fun stavProp(key: String): String = stavProps.getProperty(key, "").trim()
fun String.asBuildConfigString(): String = "\"" + replace("\\", "\\\\").replace("\"", "\\\"") + "\""

// StavStore revision on top of the upstream Droid-ify version. Bump for every StavStore release.
val stavRevision = 2

android {
    namespace = "com.looker.droidify"
    compileSdk {
        version = release(37) {
            minorApiLevel = 1
        }
    }

    defaultConfig {
        applicationId = "app.stavstore"
        minSdk = 23
        versionName = "0.7.8-stav.$stavRevision"
        versionCode = 780 * 100 + stavRevision

        buildConfigField("String", "STAV_REPO_URL", stavProp("repo.url").asBuildConfigString())
        buildConfigField("String", "STAV_REPO_FINGERPRINT", stavProp("repo.fingerprint").asBuildConfigString())
        buildConfigField("String", "STAV_REPO_USER", stavProp("repo.user").asBuildConfigString())
        buildConfigField("String", "STAV_REPO_PASS", stavProp("repo.pass").asBuildConfigString())

        testInstrumentationRunner = "com.looker.droidify.TestRunner"
    }

    androidResources.generateLocaleConfig = true

    // StavStore: release signing from secrets/ (gitignored). Env vars come from secrets/keystore.env.
    val stavKeystore = rootProject.file(System.getenv("STAV_KEYSTORE") ?: "../secrets/stavstore-release.jks")
    signingConfigs {
        if (stavKeystore.exists()) {
            create("stavRelease") {
                storeFile = stavKeystore
                storePassword = System.getenv("STAV_KEYSTORE_PASSWORD")
                keyAlias = System.getenv("STAV_KEY_ALIAS") ?: "stavstore"
                keyPassword = System.getenv("STAV_KEY_PASSWORD") ?: System.getenv("STAV_KEYSTORE_PASSWORD")
            }
        }
    }

    buildTypes {
        release {
            signingConfigs.findByName("stavRelease")?.let { signingConfig = it }
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard.pro",
            )
        }
        debug {
            applicationIdSuffix = ".debug"
            versionNameSuffix = ".d"
        }
    }

    packaging {
        resources {
            excludes += listOf(
                "/DebugProbesKt.bin",
                "/kotlin/**.kotlin_builtins",
                "/kotlin/**.kotlin_metadata",
                "/META-INF/**.kotlin_module",
                "/META-INF/**.pro",
                "/META-INF/**.version",
                "/META-INF/{AL2.0,LGPL2.1,LICENSE*}",
                "/META-INF/versions/9/previous-**.bin",
            )
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
        isCoreLibraryDesugaringEnabled = true
    }

    buildFeatures {
        compose = true
        viewBinding = true
        buildConfig = true
    }

    dependenciesInfo {
        includeInApk = false
        includeInBundle = false
    }

    testOptions {
        unitTests {
            isIncludeAndroidResources = true
            isReturnDefaultValues = true
            all {
                it.useJUnitPlatform()
                val processor = Runtime.getRuntime().availableProcessors() / 2
                if (processor > 1) it.maxParallelForks = processor
            }
        }
    }
}

ksp {
    arg("room.schemaLocation", "$projectDir/schemas")
    arg("room.generateKotlin", "true")
}

kotlin {
    compilerOptions {
        optIn.add("kotlin.RequiresOptIn")
    }
}

dependencies {
    implementation(libs.material)
    // StavStore push (UnifiedPush connector; no Google dependency)
    implementation(libs.unifiedpush.connector)
    implementation(libs.core.ktx)
    implementation(libs.activity)
    implementation(libs.appcompat)
    implementation(libs.fragment.ktx)
    implementation(libs.lifecycle.viewModel)
    implementation(libs.recyclerview)
    implementation(libs.sqlite.ktx)

    implementation(libs.image.viewer)
    implementation(libs.bundles.coil)
    implementation(libs.quickie.foss)
    // Required for QuickieFOSS
    coreLibraryDesugaring(libs.desugar.jdk.libs)

    implementation(libs.datastore.core)
    implementation(libs.datastore.proto)

    implementation(libs.kotlin.stdlib)

    implementation(libs.bundles.coroutines)

    implementation(libs.libsu.core)
    implementation(libs.bundles.shizuku)

    implementation(libs.jackson.core)
    implementation(libs.serialization)

    implementation(libs.okhttp)
    implementation(libs.bundles.room)
    ksp(libs.room.compiler)

    implementation(libs.work.ktx)

    implementation(libs.hilt.core)
    implementation(libs.hilt.android)
    implementation(libs.hilt.ext.work)
    ksp(libs.hilt.compiler)
    ksp(libs.hilt.ext.compiler)

    // Compose dependencies
    implementation(platform(libs.compose.bom))
    implementation(libs.bundles.compose)
    debugImplementation(libs.bundles.compose.debug)

    testImplementation(platform(libs.junit.bom))
    testImplementation(libs.bundles.test.unit)
    testImplementation(libs.room.test)
    testImplementation(libs.robolectric)
    testImplementation(libs.arch.core.testing)
    testImplementation(libs.test.core)
    testImplementation(libs.test.core.ktx)
    testImplementation(libs.mockk)
    testImplementation(libs.turbine)
    testImplementation(libs.hilt.test)
    testRuntimeOnly(libs.junit.platform)
    testRuntimeOnly(libs.junit.vintage.engine)
    kspTest(libs.hilt.compiler)
    androidTestImplementation(libs.hilt.test)
    androidTestImplementation(libs.room.test)
    androidTestImplementation(libs.bundles.test.android)
    kspAndroidTest(libs.hilt.compiler)

    debugImplementation(libs.leakcanary)
}

// using a task as a preBuild dependency instead of a function that takes some time insures that it runs
// in /res are (almost) all languages that have a translated string is saved. this is safer and saves some time
task("detectAndroidLocals") {
    val langsList: MutableSet<String> = HashSet()

    // in /res are (almost) all languages that have a translated string is saved. this is safer and saves some time
    fileTree("src/main/res").visit {
        if (this.file.path.endsWith("strings.xml") &&
            this.file.canonicalFile.readText().contains("<string")
        ) {
            var languageCode = this.file.parentFile.name.replace("values-", "")
            languageCode = if (languageCode == "values") "en" else languageCode
            langsList.add(languageCode)
        }
    }
    val langsListString = "{${langsList.sorted().joinToString(",") { "\"${it}\"" }}}"
    android.defaultConfig.buildConfigField("String[]", "DETECTED_LOCALES", langsListString)
}
tasks.preBuild.dependsOn("detectAndroidLocals")
