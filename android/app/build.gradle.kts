import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
}

// Version comes from the VERSION file at the repository root.
val appVersion: String = rootProject.file("../VERSION").takeIf { it.exists() }?.readText()?.trim() ?: "1.0.0"
val versionParts = appVersion.split(".").map { it.toIntOrNull() ?: 0 } + listOf(0, 0, 0)
val appVersionCode = versionParts[0] * 10000 + versionParts[1] * 100 + versionParts[2]

// Signing: use the keystore given through environment variables (GitHub
// secrets) if present, otherwise the public project keystore so that every
// build is signed with the same key and updates install over each other.
fun env(name: String): String? = System.getenv(name)?.takeIf { it.isNotBlank() }
val ksFile = env("FASTSHARE_KEYSTORE")?.let { file(it) } ?: file("signing/fastshare.jks")
val ksProps = Properties().apply {
    val f = file("signing/keystore.properties")
    if (f.exists()) f.inputStream().use { load(it) }
}

android {
    namespace = "com.kursatkaankara.fastshare"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.kursatkaankara.fastshare"
        minSdk = 24
        targetSdk = 35
        versionCode = appVersionCode
        versionName = appVersion
        ndk {
            // Only the ABIs the Go engine is built for (gomobile bind
            // targets); other ABIs would install but fail to load it.
            abiFilters += listOf("arm64-v8a", "armeabi-v7a", "x86_64")
        }
    }

    signingConfigs {
        create("release") {
            storeFile = ksFile
            storePassword = env("FASTSHARE_KEYSTORE_PASSWORD") ?: ksProps.getProperty("storePassword")
            keyAlias = env("FASTSHARE_KEY_ALIAS") ?: ksProps.getProperty("keyAlias")
            keyPassword = env("FASTSHARE_KEY_PASSWORD") ?: ksProps.getProperty("keyPassword")
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = signingConfigs.getByName("release")
        }
        debug {
            signingConfig = signingConfigs.getByName("release")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
    buildFeatures {
        compose = true
        buildConfig = true
    }
    lint {
        abortOnError = false
        checkReleaseBuilds = false
    }
    packaging {
        jniLibs {
            // Compress the Go engine libraries (three ABIs) to roughly halve
            // the download size of the APK; only the device's ABI is
            // extracted at install time.
            useLegacyPackaging = true
        }
    }
}

dependencies {
    // fastcore.aar is produced by `gomobile bind` (see .github/workflows/build.yml).
    implementation(fileTree(mapOf("dir" to "libs", "include" to listOf("*.aar"))))

    val composeBom = platform("androidx.compose:compose-bom:2024.12.01")
    implementation(composeBom)
    implementation("androidx.core:core-ktx:1.15.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.9.0")
    implementation("androidx.activity:activity-compose:1.9.3")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.8.7")
    implementation("androidx.lifecycle:lifecycle-viewmodel-compose:2.8.7")
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.material:material-icons-core")
    implementation("androidx.compose.ui:ui-tooling-preview")
}
