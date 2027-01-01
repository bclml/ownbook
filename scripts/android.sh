#!/usr/bin/env bash
# Builds the Android app into bin/yourbook.apk, without Gradle.
#
# It needs Go, a JDK, and the Android SDK with build-tools 36 and platform 36:
#   ANDROID_HOME=/path/to/sdk scripts/android.sh
# For an emulator, add EMULATOR=1. That also needs the NDK (ANDROID_NDK), because
# Go can't link for Android on such a processor by itself.
# To sign a release, set KEYSTORE, and KEYSTORE_PASS as apksigner takes it, such
# as env:NAME or file:PATH. Otherwise a key for testing is made and used.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${ANDROID_HOME:?say where the Android SDK is}"
tools=$ANDROID_HOME/build-tools/36.0.0
platform=$ANDROID_HOME/platforms/android-36/android.jar
version=${VERSION:-0.1.0}
code=${VERSION_CODE:-1}
jdk=${JAVA_HOME:+$JAVA_HOME/bin/}
work=bin/android
mark=
[[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || mark="-X github.com/bclml/yourbook/src/update.Version=$version"
mkdir -p "$work"
rm -rf "${work:?}/apk" "${work:?}/classes" "${work:?}/gen"
mkdir -p "$work/apk/lib/arm64-v8a" "$work/classes" "$work/gen"

# Android only unpacks and runs programs that are named like a library.
GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $mark" -o "$work/apk/lib/arm64-v8a/libyourbook.so" ./src/cmd/yourbook
if [ -n "${EMULATOR:-}" ]; then
    mkdir -p "$work/apk/lib/x86_64"
    clang=$(ls "${ANDROID_NDK:?say where the NDK is}"/toolchains/llvm/prebuilt/*/bin/clang* | grep -E '/clang(\.exe)?$')
    GOOS=android GOARCH=amd64 CGO_ENABLED=1 CC="$clang --target=x86_64-linux-android30" \
        go build -trimpath -ldflags "-s -w $mark" -o "$work/apk/lib/x86_64/libyourbook.so" ./src/cmd/yourbook
fi

run() { # a tool that is a .bat file on Windows
    if [ -f "$tools/$1.bat" ]; then local name=$1; shift; cmd //c "$(cygpath -w "$tools/$name.bat")" "$@"; else "$tools/$1" "${@:2}"; fi
}
"$tools/aapt2" compile --dir android/res -o "$work/res.zip"
"$tools/aapt2" link -o "$work/app.apk" -I "$platform" --manifest android/AndroidManifest.xml --java "$work/gen" \
    --min-sdk-version 30 --target-sdk-version 34 --version-name "$version" --version-code "$code" "$work/res.zip"
"${jdk}javac" -nowarn -source 11 -target 11 -Xlint:-options -encoding UTF-8 -classpath "$platform" -d "$work/classes" \
    $(find android/src "$work/gen" -name '*.java')
run d8 --release --min-api 30 --lib "$platform" --output "$work/apk" $(find "$work/classes" -name '*.class')
(cd "$work/apk" && "${jdk}jar" uMf ../app.apk classes.dex lib)
rm -f bin/yourbook.apk
"$tools/zipalign" -P 16 4 "$work/app.apk" bin/yourbook.apk

key=${KEYSTORE:-$work/testing.keystore}
pass=${KEYSTORE_PASS:-pass:android}
if [ -z "${KEYSTORE:-}" ] && [ ! -f "$key" ]; then
    "${jdk}keytool" -genkeypair -keystore "$key" -storepass android -alias testing -keyalg RSA -keysize 3072 -validity 10000 -dname "CN=YourBook testing"
fi
run apksigner sign --ks "$key" --ks-pass "$pass" --min-sdk-version 30 bin/yourbook.apk
run apksigner verify bin/yourbook.apk
echo "bin/yourbook.apk is ready"
