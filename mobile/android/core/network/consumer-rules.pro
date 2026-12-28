# ---------------------------------------------------------------------------
# Google Tink AES256-GCM / Ed25519 + Android Keystore
# ---------------------------------------------------------------------------
-keep class com.google.crypto.tink.** { *; }
-dontwarn com.google.crypto.tink.**
-dontwarn com.google.errorprone.annotations.**
-dontwarn javax.annotation.**

# ---------------------------------------------------------------------------
# OkHttp 4 & OkHttp-SSE
# ---------------------------------------------------------------------------
-dontwarn okhttp3.**
-dontwarn okio.**
-dontwarn org.conscrypt.**
-dontwarn org.bouncycastle.**
-dontwarn org.openjsse.**
-keepnames class okhttp3.internal.publicsuffix.PublicSuffixDatabase

# ---------------------------------------------------------------------------
# Jetpack DataStore & Kotlinx Serialization
# ---------------------------------------------------------------------------
-keepclassmembers class * extends androidx.datastore.preferences.protobuf.GeneratedMessageLite {
    <fields>;
}
-keep,includedescriptorclasses class ai.ello.android.core.model.**$$serializer { *; }
-keep @kotlinx.serialization.Serializable class ai.ello.android.core.model.** { *; }
-keepclassmembers enum ai.ello.android.core.model.** {
    public static **[] values();
    public static ** valueOf(java.lang.String);
}
-keep class * implements kotlinx.serialization.KSerializer { *; }
