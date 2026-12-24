import java.util.Properties

plugins {
    id("com.android.application")
    // The Flutter Gradle Plugin must be applied after the Android and Kotlin Gradle plugins.
    id("dev.flutter.flutter-gradle-plugin")
}

// Release signing credentials: android/key.properties when it exists,
// otherwise the MIMOX_KEYSTORE_PATH, MIMOX_KEYSTORE_PASSWORD,
// MIMOX_KEY_ALIAS and MIMOX_KEY_PASSWORD environment variables. A relative
// storeFile is resolved against android/. Null when any value is missing.
data class ReleaseSigning(val storeFile: File, val storePassword: String, val keyAlias: String, val keyPassword: String)

val keyPropertiesFile: File = rootProject.file("key.properties")
val releaseSigningSource =
    if (keyPropertiesFile.isFile) keyPropertiesFile.absolutePath else "MIMOX_KEYSTORE_* environment variables"
val keyProperties: Properties? = if (keyPropertiesFile.isFile) {
    Properties().also { props -> keyPropertiesFile.inputStream().use { props.load(it) } }
} else {
    null
}
val releaseSigning: ReleaseSigning? = run {
    fun values(key: String, env: String): String? =
        (if (keyProperties != null) keyProperties.getProperty(key) else providers.environmentVariable(env).orNull)?.trim()
    val storeFile = values("storeFile", "MIMOX_KEYSTORE_PATH")
    val storePassword = values("storePassword", "MIMOX_KEYSTORE_PASSWORD")
    val keyAlias = values("keyAlias", "MIMOX_KEY_ALIAS")
    val keyPassword = values("keyPassword", "MIMOX_KEY_PASSWORD")
    if (storeFile.isNullOrEmpty() || storePassword.isNullOrEmpty() || keyAlias.isNullOrEmpty() || keyPassword.isNullOrEmpty()) {
        null
    } else {
        ReleaseSigning(rootProject.file(storeFile), storePassword, keyAlias, keyPassword)
    }
}

val jniLibsDir: File = rootProject.file("../build/daemon/android/jniLibs")

android {
    namespace = "io.github.seweratian.mimox"
    compileSdk = flutter.compileSdkVersion
    sourceSets.getByName("main").assets.srcDir(rootProject.file("../controlplane/cmd/mimoxd/geo"))
    if (providers.gradleProperty("split-per-abi").orNull == "true") {
        splits.abi.isUniversalApk = true
    }
    // Pinned to the NDK core/build_android.ps1 builds the Go core with.
    ndkVersion = "28.2.13676358"

    // libxray.so is an executable the core starts from
    // nativeLibraryDir, so native libraries must be extracted on install.
    packaging {
        jniLibs {
            useLegacyPackaging = true
        }
    }

    // Control plane packaging: build/daemon/android/jniLibs is packaged
    // whenever it exists. -PmimoxControlPlane=true makes the libraries
    // mandatory, and release packaging always requires them (checked below),
    // so no release ships without libmimox_controlplane.so. Plain builds
    // (CI's compileDebugKotlin / testDebugUnitTest) never require them.
    val requireControlPlane = providers.gradleProperty("mimoxControlPlane")
        .map { it.equals("true", ignoreCase = true) }
        .orElse(false)
        .get()
    if (requireControlPlane && !jniLibsDir.isDirectory) {
        throw GradleException(
            "Control plane packaging requires ${jniLibsDir.absolutePath}. " +
                "Run tools/build_android.ps1 or controlplane/build_android.ps1 first.",
        )
    }
    if (requireControlPlane || jniLibsDir.isDirectory) {
        sourceSets {
            getByName("main") {
                jniLibs.srcDir(jniLibsDir)
            }
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    defaultConfig {
        // TODO: Specify your own unique Application ID (https://developer.android.com/studio/build/application-id.html).
        applicationId = "io.github.seweratian.mimox"
        // You can update the following values to match your application needs.
        // For more information, see: https://flutter.dev/to/review-gradle-config.
        minSdk = 26 // Android 8.0
        targetSdk = flutter.targetSdkVersion
        // Uses the version code from pubspec.yaml. When using split APKs, 1000 * ABI_VERSION
        // is added automatically by Flutter. (https://developer.android.com/studio/build/configure-apk-splits#configure-APK-versions)
        // You can force using the value of versionCode by specifying the `-P force-version-code-ignoring-abi=true`
        // flag during build.
        versionCode = flutter.versionCode
        versionName = flutter.versionName
    }

    signingConfigs {
        create("release") {
            releaseSigning?.let {
                storeFile = it.storeFile
                storePassword = it.storePassword
                keyAlias = it.keyAlias
                keyPassword = it.keyPassword
            }
        }
    }

    buildTypes {
        release {
            // Never the debug key: without credentials, release packaging
            // fails (see the task graph check below).
            signingConfig = signingConfigs.getByName("release")
        }
    }
}

// Release packaging needs the control plane libraries and real signing
// credentials; it fails before any task runs instead of producing an APK
// without them. Debug builds and unit tests are never checked.
gradle.taskGraph.whenReady {
    val releasing = allTasks.any {
        it.project == project && Regex("^(assemble|bundle|package|sign)Release.*|.*ReleaseBundle$").matches(it.name)
    }
    if (!releasing) return@whenReady
    val problems = mutableListOf<String>()
    if (!jniLibsDir.isDirectory) {
        problems += "${jniLibsDir.absolutePath} is missing: run tools/build_android.ps1 first."
    }
    val signing = releaseSigning
    when {
        signing == null -> problems += "no release signing credentials: copy android/key.properties.example " +
            "to android/key.properties, or set MIMOX_KEYSTORE_PATH, MIMOX_KEYSTORE_PASSWORD, " +
            "MIMOX_KEY_ALIAS and MIMOX_KEY_PASSWORD (${releaseSigningSource})."
        !signing.storeFile.isFile -> problems += "release keystore ${signing.storeFile.absolutePath} does not exist " +
            "(${releaseSigningSource})."
    }
    if (problems.isNotEmpty()) {
        throw GradleException("Refusing to package a release:\n  - " + problems.joinToString("\n  - "))
    }
}

kotlin {
    compilerOptions {
        jvmTarget = org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17
    }
}

flutter {
    source = "../.."
}

dependencies {
    // FileProvider for in-app updates (the downloaded APK goes to the installer).
    implementation("androidx.core:core:1.13.1")
    // Pure-Java QR code decoder for mobile camera & gallery import (offline, no GMS).
    implementation("com.google.zxing:core:3.5.3")
    // JVM unit tests of plain Kotlin.
    testImplementation("junit:junit:4.13.2")
}
