plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// Ничего от приложения здесь нет: ни бренда, ни версии, ни ресурсов. Из этой
// сборки берётся только код (classes.dex); манифест, таблицу ресурсов и иконку
// под конкретное приложение пишет Go (vwebview/apk).
android {
    namespace = "vwv"
    compileSdk = 35

    defaultConfig {
        applicationId = "vwv.shim"
        minSdk = 26
        targetSdk = 35
        versionCode = 1
        versionName = "1"
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    // Проверка lint на release молчит минутами и выглядит как зависание.
    lint {
        checkReleaseBuilds = false
    }
}

dependencies {
    // addDocumentStartJavaScript: мост и скрипт приложения должны появиться в
    // странице раньше её собственных скриптов.
    implementation("androidx.webkit:webkit:1.12.1")
    // WebSocket фоновой службы: переподключение, пинги, смена сети.
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    // Сканер QR (Scan.kt): один код без ресурсов и манифеста, в отличие от ML Kit.
    implementation("com.google.zxing:core:3.5.3")
}
