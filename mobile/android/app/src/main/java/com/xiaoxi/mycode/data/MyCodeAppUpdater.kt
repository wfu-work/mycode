package com.xiaoxi.mycode.data

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Settings
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.File
import java.io.FileOutputStream
import java.security.MessageDigest
import java.util.concurrent.TimeUnit

data class AppReleaseInfo(
    val tag: String,
    val version: String,
    val assetName: String,
    val apkDownloadUrl: String,
    val apkSizeBytes: Long,
    val checksumsUrl: String?,
    val releaseNotes: String,
    val htmlUrl: String
)

sealed class AppUpdateState {
    data object Idle : AppUpdateState()
    data object Checking : AppUpdateState()
    data class UpToDate(val currentVersion: String) : AppUpdateState()
    data class Available(val release: AppReleaseInfo) : AppUpdateState()
    data class Downloading(val release: AppReleaseInfo, val progress: Float) : AppUpdateState()
    data class ReadyToInstall(val release: AppReleaseInfo, val apkFile: File) : AppUpdateState()
    data class Error(val message: String) : AppUpdateState()
}

/**
 * SemVer 2.0.0 comparator supporting desktop tags (`v0.2.3`) as well as
 * standalone mobile release tags (`mobile-v0.2.3`, `android-v0.2.3`) and prereleases.
 */
object MyCodeSemVer {
    data class Parsed(
        val major: Int,
        val minor: Int,
        val patch: Int,
        val prerelease: List<String>
    ) : Comparable<Parsed> {
        override fun compareTo(other: Parsed): Int {
            if (major != other.major) return major.compareTo(other.major)
            if (minor != other.minor) return minor.compareTo(other.minor)
            if (patch != other.patch) return patch.compareTo(other.patch)
            if (prerelease.isEmpty() && other.prerelease.isEmpty()) return 0
            if (prerelease.isEmpty()) return 1 // final > prerelease
            if (other.prerelease.isEmpty()) return -1
            val len = minOf(prerelease.size, other.prerelease.size)
            for (i in 0 until len) {
                val a = prerelease[i]
                val b = other.prerelease[i]
                val ai = a.toIntOrNull()
                val bi = b.toIntOrNull()
                val cmp = when {
                    ai != null && bi != null -> ai.compareTo(bi)
                    ai != null -> -1
                    bi != null -> 1
                    else -> a.compareTo(b)
                }
                if (cmp != 0) return cmp
            }
            return prerelease.size.compareTo(other.prerelease.size)
        }
    }

    fun normalize(raw: String): String {
        var s = raw.trim()
        for (prefix in listOf("android-", "ios-", "mobile-")) {
            if (s.startsWith(prefix, ignoreCase = true)) {
                s = s.drop(prefix.length)
            }
        }
        if (s.startsWith("v", ignoreCase = true)) s = s.drop(1)
        return s.substringBefore('+')
    }

    fun parse(raw: String): Parsed? {
        val norm = normalize(raw)
        if (norm.isEmpty()) return null
        val dashIdx = norm.indexOf('-')
        val core = if (dashIdx >= 0) norm.substring(0, dashIdx) else norm
        val pre = if (dashIdx >= 0) norm.substring(dashIdx + 1).split('.').filter { it.isNotEmpty() } else emptyList()
        val parts = core.split('.')
        if (parts.size != 3) return null
        val maj = parts[0].toIntOrNull() ?: return null
        val min = parts[1].toIntOrNull() ?: return null
        val pat = parts[2].toIntOrNull() ?: return null
        return Parsed(maj, min, pat, pre)
    }

    fun isNewer(candidate: String, current: String): Boolean {
        val c = parse(candidate) ?: return false
        val cur = parse(current) ?: return false
        return c > cur
    }
}

/**
 * GitHub Releases updater for MyCode Android.
 * Queries `/releases?per_page=100` (not `/releases/latest`) and paginates past
 * desktop-only (`v*.*.*`) releases so standalone Android releases (`android-v*.*.*` /
 * `mobile-v*.*.*`) remain discoverable even when desktop ships frequently.
 */
class MyCodeAppUpdater(
    private val repoSlug: String = "xiaoxi/mycode",
    private val apiBaseUrl: String = "https://api.github.com",
    // Keep default system proxy here so GitHub remains reachable when the user routes internet via proxy.
    private val httpClient: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(60, TimeUnit.SECONDS)
        .followRedirects(true)
        .build(),
    private val perPage: Int = 100,
    private val maxPages: Int = 5
) {
    private val json = Json { ignoreUnknownKeys = true }

    suspend fun checkForUpdate(currentVersion: String): AppReleaseInfo? = withContext(Dispatchers.IO) {
        var best: Pair<MyCodeSemVer.Parsed, AppReleaseInfo>? = null
        var sawStableApkRelease = false

        for (page in 1..maxPages) {
            val url = "${apiBaseUrl.trimEnd('/')}/repos/$repoSlug/releases?per_page=$perPage&page=$page"
            val req = Request.Builder()
                .url(url)
                .header("Accept", "application/vnd.github+json")
                .header("User-Agent", "MyCodeAndroid/$currentVersion")
                .get()
                .build()

            val body = httpClient.newCall(req).execute().use { resp ->
                val text = resp.body.string()
                if (resp.code !in 200..299) {
                    throw IllegalStateException("GitHub API HTTP ${resp.code}")
                }
                text
            }

            val releases = json.decodeFromString<List<GhReleaseDTO>>(body)
            for (rel in releases) {
                if (rel.draft || rel.prerelease) continue
                val apkAsset = rel.assets.firstOrNull {
                    it.name.endsWith("-android.apk", ignoreCase = true) || it.name.endsWith(".apk", ignoreCase = true)
                } ?: continue
                sawStableApkRelease = true
                val parsedVer = MyCodeSemVer.parse(rel.tagName) ?: continue
                if (!MyCodeSemVer.isNewer(rel.tagName, currentVersion)) continue

                val checksumAsset = rel.assets.firstOrNull { it.name.equals("SHA256SUMS.txt", ignoreCase = true) }
                val info = AppReleaseInfo(
                    tag = rel.tagName,
                    version = MyCodeSemVer.normalize(rel.tagName),
                    assetName = apkAsset.name,
                    apkDownloadUrl = apkAsset.browserDownloadUrl,
                    apkSizeBytes = apkAsset.size,
                    checksumsUrl = checksumAsset?.browserDownloadUrl,
                    releaseNotes = rel.body.orEmpty().trim(),
                    htmlUrl = rel.htmlUrl
                )
                if (best == null || parsedVer > best.first) {
                    best = parsedVer to info
                }
            }
            // GitHub returns releases newest-first; once we've seen a stable APK
            // release (or hit the last page), older pages won't hold a newer build.
            if (sawStableApkRelease || releases.size < perPage) {
                break
            }
        }
        best?.second
    }

    suspend fun downloadAndVerify(
        release: AppReleaseInfo,
        updatesDir: File,
        onProgress: (Float) -> Unit
    ): File = withContext(Dispatchers.IO) {
        updatesDir.mkdirs()

        // Fetch expected SHA-256 from SHA256SUMS.txt when published alongside the APK.
        val expectedHash = release.checksumsUrl?.let { fetchExpectedSha256(it, release.assetName) }

        val targetFile = File(updatesDir, release.assetName)
        val tmpFile = File(updatesDir, "${release.assetName}.part")
        if (tmpFile.exists()) tmpFile.delete()

        val req = Request.Builder()
            .url(release.apkDownloadUrl)
            .header("User-Agent", "MyCodeAndroid")
            .get()
            .build()

        val actualHash = httpClient.newCall(req).execute().use { resp ->
            if (resp.code !in 200..299) {
                throw IllegalStateException("APK download failed (HTTP ${resp.code})")
            }
            val body = resp.body
            val total = if (body.contentLength() > 0) body.contentLength() else release.apkSizeBytes
            val digest = MessageDigest.getInstance("SHA-256")
            var downloaded = 0L

            body.byteStream().use { input ->
                FileOutputStream(tmpFile).use { output ->
                    val buf = ByteArray(16 * 1024)
                    while (true) {
                        val n = input.read(buf)
                        if (n < 0) break
                        output.write(buf, 0, n)
                        digest.update(buf, 0, n)
                        downloaded += n
                        if (total > 0) {
                            onProgress((downloaded.toFloat() / total.toFloat()).coerceIn(0f, 1f))
                        }
                    }
                }
            }
            digest.digest().joinToString("") { "%02x".format(it) }
        }

        if (expectedHash != null && !expectedHash.equals(actualHash, ignoreCase = true)) {
            tmpFile.delete()
            throw SecurityException("SHA-256 verification failed for ${release.assetName}")
        }

        if (targetFile.exists()) targetFile.delete()
        if (!tmpFile.renameTo(targetFile)) {
            tmpFile.copyTo(targetFile, overwrite = true)
            tmpFile.delete()
        }
        onProgress(1f)
        targetFile
    }

    private fun fetchExpectedSha256(url: String, assetName: String): String? {
        val req = Request.Builder().url(url).header("User-Agent", "MyCodeAndroid").get().build()
        val text = httpClient.newCall(req).execute().use { resp ->
            if (resp.code !in 200..299) return null
            resp.body.string()
        }
        return parseSha256Sums(text, assetName)
    }

    companion object {
        fun parseSha256Sums(content: String, assetName: String): String? {
            for (line in content.lineSequence()) {
                val trimmed = line.trim()
                if (trimmed.isEmpty()) continue
                val parts = trimmed.split(Regex("\\s+"), limit = 2)
                if (parts.size != 2) continue
                val hash = parts[0].trim()
                val file = parts[1].trim().removePrefix("*").substringAfterLast('/')
                if (file == assetName && hash.length == 64) {
                    return hash.lowercase()
                }
            }
            return null
        }

        /**
         * Launches Android's native package installer for a verified APK, or opens
         * the per-app "Install unknown apps" permission screen when first needed.
         * Returns true if the installer was launched, false if user permission is required first.
         */
        fun launchApkInstaller(context: Context, apkFile: File): Boolean {
            if (!context.packageManager.canRequestPackageInstalls()) {
                val permIntent = Intent(
                    Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                    Uri.parse("package:${context.packageName}")
                ).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                context.startActivity(permIntent)
                return false
            }
            val uri = FileProvider.getUriForFile(
                context,
                "${context.packageName}.fileprovider",
                apkFile
            )
            val installIntent = Intent(Intent.ACTION_VIEW).apply {
                setDataAndType(uri, "application/vnd.android.package-archive")
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            context.startActivity(installIntent)
            return true
        }
    }
}

@Serializable
private data class GhReleaseDTO(
    @SerialName("tag_name") val tagName: String = "",
    val draft: Boolean = false,
    val prerelease: Boolean = false,
    val body: String? = null,
    @SerialName("html_url") val htmlUrl: String = "",
    val assets: List<GhAssetDTO> = emptyList()
)

@Serializable
private data class GhAssetDTO(
    val name: String = "",
    val size: Long = 0L,
    @SerialName("browser_download_url") val browserDownloadUrl: String = ""
)
