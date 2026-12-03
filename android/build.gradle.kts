plugins {
    alias(libs.plugins.android.application) apply false
    // No kotlin-android plugin: AGP 9 compiles Kotlin itself, and KSP 2.3
    // supports that path. The compiler plugins (compose, serialization) are
    // still applied per module.
    alias(libs.plugins.kotlin.serialization) apply false
    alias(libs.plugins.compose.compiler) apply false
    alias(libs.plugins.ksp) apply false
    alias(libs.plugins.hilt) apply false
    alias(libs.plugins.ktlint) apply false
    alias(libs.plugins.detekt) apply false
}
