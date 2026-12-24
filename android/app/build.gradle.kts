plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
}

android {
    namespace = "xyz.vpavlin.shrooms"
    compileSdk = 35

    defaultConfig {
        // -PapplicationId: a fork published under its own id installs beside
        // the upstream app. Android ties an app's updates to its signing key,
        // so a build signed with another key cannot share the id.
        applicationId = (project.findProperty("applicationId") as String?) ?: "xyz.vpavlin.shrooms"
        // What the node library is built for (ADR-088): our v0.41.0
        // liblogosdelivery needs aligned_alloc (API 28) to load at all and
        // calls memfd_create (API 30). The owner runs a current Android and
        // nobody else uses the app; anyone who needs older rebuilds the
        // library with a lower API (2026-12-02).
        minSdk = 30
        targetSdk = 35
        // F-Droid orders by versionCode, not by name, so a publish with a code
        // that is not higher than the last is silently ignored. The publish
        // script supplies it; the default is only for local builds.
        versionCode = (project.findProperty("versionCode") as String?)?.toInt() ?: 1
        versionName = (project.findProperty("versionName") as String?) ?: "0.1-prototype"

        // What only the Shrooms app has: the clipboard's share target and
        // its Copy receiver (ADR-083). Off in Shrooms Agents below.
        manifestPlaceholders["shroomsOnly"] = "true"
    }

    // Shrooms Agents' own key (docs/agents.md). Never in the repository:
    // whoever holds it can ship an update to an app that drives your agents.
    // The build is handed it by AGENTS=1 scripts/build-apk.sh, read-only, from
    // ~/apk-signing/shrooms-agents; without it the agents build is unsigned.
    val agentsKey = System.getenv("AGENTS_KEYSTORE")?.let { file(it) }?.takeIf { it.exists() }
    signingConfigs {
        if (agentsKey != null) {
            create("agents") {
                storeFile = agentsKey
                storePassword = file(System.getenv("AGENTS_KEYSTORE_PASSWORD_FILE")).readText().trim()
                keyAlias = "shrooms-agents"
                keyPassword = storePassword
                storeType = "pkcs12"
                // v1 (JAR) beside v2: no Android this app runs on needs it
                // (minSdk 30), but the publisher's check verifies against
                // minSdk 19 and refuses an APK without it (2026-10-08).
                enableV1Signing = true
                enableV2Signing = true
            }
        }
    }

    // Phones, and the x86_64 emulator: our own library build has both
    // (ADR-088). Not armeabi-v7a or x86, for which there is no
    // liblogosdelivery: an APK with them would install and then not start.
    //
    // What is published is arm64 only: with the emulator's copies the APK was
    // 174 MB, and the public repository is on GitHub, which refuses a file
    // over 100. -Pemulator=true puts them back, to try a release build there.
    // Per build type, not in defaultConfig, because the two sets are added up.
    val emulator = project.findProperty("emulator") == "true"
    val published = listOf("arm64-v8a") + if (emulator) listOf("x86_64") else emptyList()

    buildTypes {
        debug {
            isMinifyEnabled = false
            ndk { abiFilters += listOf("arm64-v8a", "x86_64") }
        }
        // Deliberately unsigned. The release key lives on the F-Droid host and
        // does not leave it; scripts/publish-fdroid.sh signs there. A
        // debug-signed APK would also be skipped by `fdroid update`.
        release {
            isMinifyEnabled = false
            ndk { abiFilters += published }
        }
        // Shrooms Agents: a separate app built from the same code — its own
        // package, name, icon (src/agents/res) and key — that opens into the
        // Agents screens and never touches the VPN, which stays with the
        // shrooms app. Separate because the two change at different speeds
        // and carry different permissions (docs/agents.md).
        // Build: AGENTS=1 scripts/build-apk.sh
        create("agents") {
            initWith(getByName("release"))
            applicationIdSuffix = ".agents"
            signingConfig = signingConfigs.findByName("agents")
            // -Pdebuggable=true: a copy to inspect in an emulator (run-as,
            // its prefs). Never published.
            isDebuggable = project.findProperty("debuggable") == "true"
            matchingFallbacks += "release"
            manifestPlaceholders["shroomsOnly"] = "false"
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions { jvmTarget = "17" }
    // BuildConfig for the version, so a screenshot or a glance says which build
    // is installed — the question that comes up every time something is fixed.
    buildFeatures {
        compose = true
        buildConfig = true
    }

    packaging {
        // The native libraries must stay uncompressed and page-aligned, or the
        // loader maps them slowly and, on some devices, not at all.
        jniLibs { useLegacyPackaging = false }
    }
}

dependencies {
    // Built by `make aar` from the Go core.
    implementation(files("../logosvpn.aar"))

    implementation(platform("androidx.compose:compose-bom:2024.12.01"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.material:material-icons-core")
    implementation("androidx.activity:activity-compose:1.9.3")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.8.7")
    implementation("androidx.lifecycle:lifecycle-service:2.8.7")
    implementation("androidx.core:core-ktx:1.15.0")
    // Scanning a network key from a laptop screen. zxing-embedded rather than
    // ML Kit: it is a few hundred KB against several MB, and this APK already
    // carries a 27MB node.
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")

    debugImplementation("androidx.compose.ui:ui-tooling")

    // JVM unit tests. org.json in a JVM test is Android's stub, which throws on
    // every call; the real one stands in for it.
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20240303")
}
