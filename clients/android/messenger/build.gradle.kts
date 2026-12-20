plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "com.rosariaconnect.messenger"
    compileSdk = 34

    defaultConfig {
        applicationId = "com.rosariaconnect.messenger"
        minSdk = 26
        targetSdk = 34
        versionCode = (System.getenv("ANDROID_VERSION_CODE")?.toIntOrNull() ?: 1).coerceAtLeast(1)
        versionName = "0.1.0-devnet"
    }

    val ksPath = (System.getenv("MESSENGER_KEYSTORE_PATH") ?: System.getenv("ANDROID_KEYSTORE_PATH"))?.trim().orEmpty()
    val ksPass = System.getenv("MESSENGER_KEYSTORE_PASSWORD") ?: System.getenv("ANDROID_KEYSTORE_PASSWORD").orEmpty()
    val ksAlias = System.getenv("MESSENGER_KEY_ALIAS") ?: System.getenv("ANDROID_KEY_ALIAS").orEmpty()
    val ksKeyPass = System.getenv("MESSENGER_KEY_PASSWORD") ?: System.getenv("ANDROID_KEY_PASSWORD").orEmpty()
    val hasReleaseSigning = ksPath.isNotEmpty() && file(ksPath).exists() && ksPass.isNotEmpty() && ksAlias.isNotEmpty()

    signingConfigs {
        if (hasReleaseSigning) {
            create("release") {
                storeFile = file(ksPath)
                storePassword = ksPass
                keyAlias = ksAlias
                keyPassword = ksKeyPass.ifEmpty { ksPass }
                storeType = "PKCS12"
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            if (hasReleaseSigning) {
                signingConfig = signingConfigs.getByName("release")
            }
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
}

dependencies {
    implementation(fileTree(mapOf("dir" to "libs", "include" to listOf("*.aar"))))
    implementation("androidx.core:core-ktx:1.13.1")
    implementation("androidx.appcompat:appcompat:1.7.0")
    implementation("androidx.fragment:fragment-ktx:1.7.1")
    implementation("com.google.android.material:material:1.12.0")
}
