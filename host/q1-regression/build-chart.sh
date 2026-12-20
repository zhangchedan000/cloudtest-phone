#!/bin/sh
# Build separately so that the plain client never includes the QA Activity.
set -eu
cd "$(dirname "$0")"
: "${ANDROID_JAR:?set ANDROID_JAR}"
lib=${ANDROID_BUILD_LIB:-/opt/prism-phone/tools/build-tools/34.0.0/lib}
work=$(mktemp -d)
out="$PWD/chart.apk"
umask 077
trap 'rm -f "$work/chart.p12" "$work/classes.dex" "$work/probe-unsigned.apk" "$work/test/qphone/chart/Chart.class"; rmdir "$work/test/qphone/chart" "$work/test/qphone" "$work/test" "$work" 2>/dev/null || :' EXIT
java -m jdk.compiler/com.sun.tools.javac.Main -source 8 -target 8 -cp "$ANDROID_JAR" -d "$work" Chart.java
java -cp "$lib/d8.jar" com.android.tools.r8.D8 --min-api 29 --lib "$ANDROID_JAR" --output "$work" "$work/test/qphone/chart/Chart.class"
python3 -B -c 'import os,runpy,sys; os.chdir(sys.argv.pop(1)); runpy.run_path(sys.argv.pop(1), run_name="__main__")' "$work" "$PWD/build.py" --chart
keytool -genkeypair -keystore "$work/chart.p12" -alias chart -dname CN=Chart -keyalg RSA -validity 3650 -storepass android -keypass android
java -jar "$lib/apksigner.jar" sign --ks "$work/chart.p12" --ks-pass pass:android --v4-signing-enabled false --out "$out" "$work/probe-unsigned.apk"
java -jar "$lib/apksigner.jar" verify "$out"
sha256sum "$out"
