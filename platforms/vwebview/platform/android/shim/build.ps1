# Компиляция прокладки Android. Нужна только при правке её кода: результат —
# ../shim.apk — лежит в git, и APK приложений собирает один Go.
#
# Требует JDK 17 и Android SDK (платформа 35). После сборки каталоги Gradle
# (build, .gradle, .kotlin) удаляются — в исходниках остаётся только код.

$ErrorActionPreference = 'Stop'
$here = $PSScriptRoot

if (-not $env:JAVA_HOME -or -not (Test-Path "$env:JAVA_HOME\bin\java.exe")) {
    $jdk = Get-ChildItem "$env:USERPROFILE\.android-tools\jdk" -Directory -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $jdk) { throw 'Нет JDK 17: задайте JAVA_HOME' }
    $env:JAVA_HOME = $jdk.FullName
}
if (-not $env:ANDROID_HOME) { $env:ANDROID_HOME = "$env:LOCALAPPDATA\Android\Sdk" }
if (-not (Test-Path "$env:ANDROID_HOME\platforms")) { throw 'Нет Android SDK: задайте ANDROID_HOME' }

function Clean {
    foreach ($d in 'build', 'app\build', '.gradle', '.kotlin') {
        $p = Join-Path $here $d
        if (Test-Path -LiteralPath $p) { Remove-Item -LiteralPath $p -Recurse -Force }
    }
}

Push-Location $here
try {
    & cmd /c "gradlew.bat assembleRelease --no-daemon -q"
    if ($LASTEXITCODE -ne 0) { throw "Gradle завершился с кодом $LASTEXITCODE" }
    $apk = Join-Path $here 'app\build\outputs\apk\release\app-release-unsigned.apk'
    Copy-Item -LiteralPath $apk -Destination (Join-Path $here '..\shim.apk') -Force
    Write-Host "Готово: $(Resolve-Path (Join-Path $here '..\shim.apk'))"
} finally {
    Pop-Location
    Clean
}
