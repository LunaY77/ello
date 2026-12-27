# ---------------------------------------------------------------------------
# Kotlinx Serialization & Ello Contract DTOs
# ---------------------------------------------------------------------------
-keepattributes *Annotation*, InnerClasses, EnclosingMethod, Signature, RuntimeVisibleAnnotations
-dontnote kotlinx.serialization.AnnotationsKt
-dontwarn org.codehaus.mojo.animal_sniffer.IgnoreJRERequirement

-keepclassmembers class kotlinx.serialization.json.** {
    *** Companion;
}
-keepclasseswithmembers class kotlinx.serialization.json.** {
    kotlinx.serialization.KSerializer serializer(...);
}

-keep,includedescriptorclasses class ai.ello.android.**$$serializer { *; }
-keepclassmembers class ai.ello.android.** {
    *** Companion;
}
-keepclasseswithmembers class ai.ello.android.** {
    kotlinx.serialization.KSerializer serializer(...);
}
-keep @kotlinx.serialization.Serializable class ai.ello.android.** { *; }
-keepclassmembers enum ai.ello.android.** {
    public static **[] values();
    public static ** valueOf(java.lang.String);
}
-keep class * implements kotlinx.serialization.KSerializer { *; }

# ---------------------------------------------------------------------------
# Hilt / Dagger DI
# ---------------------------------------------------------------------------
-keep class dagger.hilt.** { *; }
-keep class javax.inject.** { *; }
-keep class * extends dagger.hilt.android.internal.managers.ViewComponentManager$FragmentContextWrapper { *; }
-keepnames @dagger.hilt.android.lifecycle.HiltViewModel class * extends androidx.lifecycle.ViewModel

# ---------------------------------------------------------------------------
# CameraX & ML Kit Bundled Barcode Scanning (zero GMS dependency)
# ---------------------------------------------------------------------------
-keep class com.google.mlkit.** { *; }
-keep class com.google.android.libraries.barhopper.** { *; }
-keep class com.google.photos.vision.barhopper.** { *; }
-keep @com.google.android.gms.common.annotation.KeepName class *
-keepclassmembers class * {
    @com.google.android.gms.common.annotation.KeepName *;
}
-dontwarn com.google.mlkit.**
-dontwarn com.google.android.gms.**
-dontwarn androidx.camera.**

# ---------------------------------------------------------------------------
# Multiplatform Markdown Renderer & Coroutines
# ---------------------------------------------------------------------------
-dontwarn org.intellij.markdown.**
-dontwarn kotlinx.coroutines.debug.**
