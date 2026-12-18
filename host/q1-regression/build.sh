set -e
test -f "$ANDROID_JAR"
mkdir -p qaout
lib=/opt/prism-phone/tools/build-tools/34.0.0/lib
java -m jdk.compiler/com.sun.tools.javac.Main -source 8 -target 8 -cp "$ANDROID_JAR" -d qaout Main.java
java -cp "$lib/d8.jar" com.android.tools.r8.D8 --min-api 29 --lib "$ANDROID_JAR" --output . qaout/test/qphone/qa/*.class
python3 -B build.py
keytool -genkeypair -keystore qa-test.p12 -alias temp -dname CN=Q1ShortTest -keyalg RSA -validity 3650 -storepass android -keypass android
java -jar "$lib/apksigner.jar" sign --ks qa-test.p12 --ks-pass pass:android --out q1check.apk probe-unsigned.apk
java -jar "$lib/apksigner.jar" verify q1check.apk
echo APK_OK
