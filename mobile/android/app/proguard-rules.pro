# Keep kotlinx.serialization & Ello models intact
-keepattributes *Annotation*, InnerClasses
-dontnote kotlinx.serialization.AnnotationsKt
-keepclassmembers class kotlinx.serialization.json.** {
    *** Companion;
}
-keepclasseswithmembers class kotlinx.serialization.json.** {
    kotlinx.serialization.KSerializer serializer(...);
}
-keep,includedescriptorclasses class ai.ello.android.core.model.**$$serializer { *; }
-keepclassmembers class ai.ello.android.core.model.** {
    *** Companion;
}
-keepclasseswithmembers class ai.ello.android.core.model.** {
    kotlinx.serialization.KSerializer serializer(...);
}
