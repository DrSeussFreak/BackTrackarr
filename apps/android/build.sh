#!/bin/bash
# Builds a signed BackTrackarr APK with only the Android SDK and the Kotlin
# compiler that comes with Android Studio: no Gradle, and no libraries beyond
# the Kotlin standard library.
#
#   KEYSTORE=/safe/path/app.p12 KEYSTORE_PASS_FILE=/safe/path/app.pass \
#   SERVER_URL=https://backtrackarr.example.com OUT=/path/BackTrackarr.apk ./build.sh
#
# SERVER_URL is optional: without it the app asks on first launch. A missing
# keystore is created. Keep it: Android only installs updates signed by the
# same key. Never commit it.
set -euo pipefail
cd "$(dirname "$0")"

SDK="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
JBR="/Applications/Android Studio.app/Contents/jbr/Contents/Home"
[ -d "$JBR" ] && export JAVA_HOME="$JBR"
JAVA_BIN="${JAVA_HOME:+$JAVA_HOME/bin/}"
KOTLIN_HOME="${KOTLIN_HOME:-/Applications/Android Studio.app/Contents/plugins/Kotlin/kotlinc}"
KOTLINC="$KOTLIN_HOME/bin/kotlinc"
STDLIB="$KOTLIN_HOME/lib/kotlin-stdlib.jar"
if [ ! -x "$KOTLINC" ] || [ ! -f "$STDLIB" ]; then
  echo "No Kotlin compiler at $KOTLIN_HOME (set KOTLIN_HOME)" >&2
  exit 1
fi
TOOLS="$SDK/build-tools/$(ls "$SDK/build-tools" | sort -V | tail -1)"
PLATFORM="$SDK/platforms/$(ls "$SDK/platforms" | grep '^android-36' | sort -V | tail -1)/android.jar"

# The "What's new" card must describe this version.
VERSION="$(sed -n 's/.*android:versionName="\([^"]*\)".*/\1/p' AndroidManifest.xml)"
NEWS="$(sed -n 's/.*Release("\([^"]*\)".*/\1/p' src/com/drseussfreak/backtrackarr/WhatsNew.kt | head -1)"
if [ "$VERSION" != "$NEWS" ]; then
  echo "WhatsNew.kt starts at ${NEWS:-nothing}, but this is $VERSION: say what's new in it first" >&2
  exit 1
fi

WORK="$(mktemp -d)"
trap 'rm -rf -- "$WORK"' EXIT
OUT="${OUT:-$PWD/build/BackTrackarr.apk}"
KEYSTORE="${KEYSTORE:-$PWD/.signing/backtrackarr.p12}"
PASS_FILE="${KEYSTORE_PASS_FILE:-$PWD/.signing/backtrackarr.pass}"
mkdir -p "$(dirname "$OUT")" "$(dirname "$KEYSTORE")" "$(dirname "$PASS_FILE")"

if [ ! -f "$KEYSTORE" ]; then
  umask 077
  openssl rand -hex 24 > "$PASS_FILE"
  "${JAVA_BIN}keytool" -genkeypair -keystore "$KEYSTORE" -storetype PKCS12 -storepass:file "$PASS_FILE" \
    -alias backtrackarr -keyalg RSA -keysize 4096 -validity 10000 -dname "CN=BackTrackarr" 2>/dev/null
fi

# Icons, from the app's own logo.
LOGO="../../internal/web/static/logo-512.png"
cp -R res "$WORK/res"
# Adaptive icon artwork (res/mipmap-anydpi-v26). The PNG mipmaps below are the plain fallback.
mkdir -p "$WORK/res/drawable-nodpi"
cp "$LOGO" "$WORK/res/drawable-nodpi/ic_launcher_logo.png"
for pair in mdpi:48 hdpi:72 xhdpi:96 xxhdpi:144 xxxhdpi:192; do
  dir="$WORK/res/mipmap-${pair%%:*}"
  mkdir -p "$dir"
  sips -z "${pair##*:}" "${pair##*:}" "$LOGO" --out "$dir/ic_launcher.png" >/dev/null
done

# The optional default address is generated, so none is stored in the source.
mkdir -p "$WORK/gen/com/drseussfreak/backtrackarr" "$WORK/classes" "$WORK/kclasses" "$WORK/appdex" "$WORK/stddex" "$WORK/dex"
ESCAPED="$(printf '%s' "${SERVER_URL:-}" | sed 's/\\/\\\\/g; s/"/\\"/g; s/\$/\\$/g')"
cat > "$WORK/gen/com/drseussfreak/backtrackarr/Defaults.kt" <<EOF
package com.drseussfreak.backtrackarr
object Defaults { const val SERVER = "$ESCAPED" }
EOF

"$TOOLS/aapt2" compile --dir "$WORK/res" -o "$WORK/res.zip"
"$TOOLS/aapt2" link -o "$WORK/base.apk" -I "$PLATFORM" --manifest AndroidManifest.xml \
  --java "$WORK/gen" --min-sdk-version 26 --target-sdk-version 36 "$WORK/res.zip"

# aapt2 writes R.java, which is plain Java with no Android types in it. The app
# itself is Kotlin, compiled against android.jar (which also supplies java.*).
"${JAVA_BIN}javac" --release 11 -d "$WORK/classes" "$WORK/gen/com/drseussfreak/backtrackarr/R.java"
find src "$WORK/gen" -name '*.kt' > "$WORK/sources"
# Metadata version 2.2 is the newest this build-tools' d8 reads; the code is the same.
"$KOTLINC" -no-jdk -no-reflect -jvm-target 11 -Xmetadata-version=2.2.0 -Werror \
  -cp "$PLATFORM:$WORK/classes" -d "$WORK/kclasses" "@$WORK/sources"
find "$WORK/classes" "$WORK/kclasses" -name '*.class' > "$WORK/classlist"
"$TOOLS/d8" --release --min-api 26 --lib "$PLATFORM" --classpath "$STDLIB" --output "$WORK/appdex" "@$WORK/classlist"
# The Kotlin standard library is dexed on its own, then merged with the app.
# Its metadata (Kotlin 2.4) is newer than this d8 reads, and d8 says so for
# every class. It only needs that metadata to shrink code, which this build
# doesn't do, so its output is shown only if it fails.
if ! "$TOOLS/d8" --release --min-api 26 --lib "$PLATFORM" --output "$WORK/stddex" "$STDLIB" > "$WORK/stdlib-d8.log" 2>&1; then
  cat "$WORK/stdlib-d8.log" >&2
  exit 1
fi
"$TOOLS/d8" --release --min-api 26 --output "$WORK/dex" "$WORK/appdex/classes.dex" "$WORK/stddex/classes.dex"

cp "$WORK/base.apk" "$WORK/unsigned.apk"
(cd "$WORK/dex" && zip -q -j "$WORK/unsigned.apk" classes*.dex)
"$TOOLS/zipalign" -f -p 4 "$WORK/unsigned.apk" "$WORK/aligned.apk"
"$TOOLS/apksigner" -J-enable-native-access=ALL-UNNAMED sign --ks "$KEYSTORE" --ks-pass "file:$PASS_FILE" --ks-key-alias backtrackarr --out "$OUT" "$WORK/aligned.apk"
"$TOOLS/apksigner" -J-enable-native-access=ALL-UNNAMED verify "$OUT"
rm -f "$OUT.idsig"
echo "Built $OUT"
