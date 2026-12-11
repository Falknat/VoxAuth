// Прокладка Android для vwebview. Собирается один раз (build.ps1), результат —
// ../shim.apk — лежит в git, и дальше APK приложений собирает только Go.

pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}

dependencyResolutionManagement {
    repositories {
        google()
        mavenCentral()
    }
}

rootProject.name = "vwv-shim"
include(":app")
