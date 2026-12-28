import com.android.build.gradle.internal.api.BaseVariantOutputImpl
import java.io.File
import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

val signingProps = Properties().apply {
    val f = rootProject.file("signing.properties")
    if (f.exists()) f.inputStream().use { load(it) }
}
val sharedKeystoreFile = listOfNotNull(
    signingProps.getProperty("storeFile")?.let { File(it) },
    File("/storage/emulated/0/AntigravityWorkspace/.secrets/bionicforge-debug.keystore"),
    File("C:/projects/.keys/bionicforge-debug.keystore"),
    File("${System.getProperty("user.home")}/.android/bionicforge-debug.keystore")
).firstOrNull { it.exists() }

android {
    namespace = "com.bionicforge.agent"
    compileSdk = 35
    buildToolsVersion = "35.0.1"

    defaultConfig {
        applicationId = "com.bionicforge.agent"
        minSdk = 26
        targetSdk = 35
        versionCode = 26
        versionName = "1.2.14"

        ndk {
            abiFilters += listOf("arm64-v8a")
        }
    }

    signingConfigs {
        if (sharedKeystoreFile != null) {
            create("sharedDebug") {
                storeFile = sharedKeystoreFile
                storePassword = signingProps.getProperty("storePassword", "android")
                keyAlias = signingProps.getProperty("keyAlias", "androiddebugkey")
                keyPassword = signingProps.getProperty("keyPassword", "android")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro"
            )
        }
        debug {
            isDebuggable = true
            signingConfigs.findByName("sharedDebug")?.let { signingConfig = it }
        }
    }

    packaging {
        jniLibs {
            useLegacyPackaging = true
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_1_8
        targetCompatibility = JavaVersion.VERSION_1_8
    }
    kotlinOptions {
        jvmTarget = "1.8"
    }

    buildFeatures {
        buildConfig = true
        aidl = true
    }

    applicationVariants.all {
        val variant = this
        variant.outputs.all {
            val out = this as BaseVariantOutputImpl
            out.outputFileName = "bionicforge-v${variant.versionName}-${variant.buildType.name}.apk"
        }
    }
}

dependencies {
    implementation("androidx.core:core-ktx:1.9.0")
    implementation("androidx.appcompat:appcompat:1.6.1")
    implementation("androidx.activity:activity-ktx:1.10.1")
    implementation("dev.rikka.shizuku:api:13.1.5")
    implementation("dev.rikka.shizuku:provider:13.1.5")

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20231013")
}
