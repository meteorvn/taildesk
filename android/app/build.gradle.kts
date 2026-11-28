plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// Giao diện dùng chung với bản web: chép thư mục ../web vào assets/web khi build.
val webAssetsDir = layout.buildDirectory.dir("generated/webassets")
val copyWeb by tasks.registering(Sync::class) {
    from("$rootDir/../web") { exclude("admin.html", "sw.js") }
    into(webAssetsDir.map { it.dir("web") })
}

android {
    namespace = "com.taildesk.client"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.taildesk.client"
        minSdk = 24
        targetSdk = 35
        versionCode = (System.getenv("TAILDESK_BUILD") ?: "1").toInt()
        versionName = System.getenv("TAILDESK_VERSION") ?: "1.0.0"
    }

    signingConfigs {
        create("release") {
            val ks = System.getenv("ANDROID_KEYSTORE_FILE")
            if (ks != null && file(ks).exists()) {
                storeFile = file(ks)
                storePassword = System.getenv("ANDROID_KEYSTORE_PASSWORD")
                keyAlias = System.getenv("ANDROID_KEY_ALIAS")
                keyPassword = System.getenv("ANDROID_KEY_PASSWORD")
            } else {
                // Chưa cấu hình khoá riêng: ký bằng khoá debug để cài thử trực tiếp.
                val dbg = getByName("debug")
                storeFile = dbg.storeFile; storePassword = dbg.storePassword
                keyAlias = dbg.keyAlias; keyPassword = dbg.keyPassword
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = signingConfigs.getByName("release")
        }
    }

    sourceSets["main"].assets.srcDir(webAssetsDir)

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions { jvmTarget = "17" }
}

tasks.named("preBuild") { dependsOn(copyWeb) }

dependencies {
    implementation("androidx.core:core-ktx:1.13.1")
    implementation("androidx.activity:activity-ktx:1.9.3")
    implementation("androidx.webkit:webkit:1.12.1")
}
