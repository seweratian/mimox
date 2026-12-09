import java.util.Base64

plugins {
    id("com.android.application")
    // The Flutter Gradle Plugin must be applied after the Android and Kotlin Gradle plugins.
    id("dev.flutter.flutter-gradle-plugin")
}

android {
    namespace = "io.github.seweratian.mimox"
    compileSdk = flutter.compileSdkVersion
    // Pinned to the NDK core/build_android.ps1 builds the Go core with.
    ndkVersion = "27.0.12077973"

    // SPEC §6.4: libxray.so is an executable the core starts from
    // nativeLibraryDir, so native libraries must be extracted on install.
    packaging {
        jniLibs {
            useLegacyPackaging = true
        }
    }

    // V3 control plane packaging. The V3 app is the default, so
    // build/v3/android/jniLibs is packaged whenever it exists, unless the
    // build falls back with --dart-define=MIMOX_V3_DAEMON=false.
    // -PmimoxV3ControlPlane=true makes the libraries mandatory, so a V3
    // release cannot silently ship without them. Plain builds (CI's
    // compileDebugKotlin / testDebugUnitTest) never require the directory.
    val v3JniLibsDir = rootProject.file("../build/v3/android/jniLibs")
    val v3Fallback = providers.gradleProperty("dart-defines")
        .map { raw ->
            raw.split(",").any { item ->
                runCatching {
                    String(Base64.getDecoder().decode(item.trim()), Charsets.UTF_8)
                }.getOrNull() == "MIMOX_V3_DAEMON=false"
            }
        }
        .orElse(false)
        .get()
    val requireV3ControlPlane = providers.gradleProperty("mimoxV3ControlPlane")
        .map { it.equals("true", ignoreCase = true) }
        .orElse(false)
        .get()
    if (requireV3ControlPlane && !v3JniLibsDir.isDirectory) {
        throw GradleException(
            "V3 control plane packaging requires ${v3JniLibsDir.absolutePath}. " +
                "Run tools/build_v3_android.ps1 or controlplane/build_android.ps1 first.",
        )
    }
    if (requireV3ControlPlane || !v3Fallback && v3JniLibsDir.isDirectory) {
        sourceSets {
            getByName("main") {
                jniLibs.srcDir(v3JniLibsDir)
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
        minSdk = 26 // SPEC §11: Android 8.0
        targetSdk = flutter.targetSdkVersion
        // Uses the version code from pubspec.yaml. When using split APKs, 1000 * ABI_VERSION
        // is added automatically by Flutter. (https://developer.android.com/studio/build/configure-apk-splits#configure-APK-versions)
        // You can force using the value of versionCode by specifying the `-P force-version-code-ignoring-abi=true`
        // flag during build.
        versionCode = flutter.versionCode
        versionName = flutter.versionName
    }

    buildTypes {
        release {
            // TODO: Add your own signing config for the release build.
            // Signing with the debug keys for now, so `flutter run --release` works.
            signingConfig = signingConfigs.getByName("debug")
        }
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
    // JVM unit tests of plain Kotlin (M4-AND-01 session frames).
    testImplementation("junit:junit:4.13.2")
}
