package com.xiaoxi.mycode.data

import android.content.Context
import android.provider.Settings
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import com.xiaoxi.mycode.model.AgentProvider
import com.xiaoxi.mycode.model.AppLanguage
import com.xiaoxi.mycode.model.AppThemeMode
import com.xiaoxi.mycode.model.PairedHostCredentials
import com.xiaoxi.mycode.model.PermissionMode
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import java.security.KeyStore
import java.security.MessageDigest
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

internal fun pairingClientId(stored: String?, androidId: String?): String {
    // Keep existing installations paired under their original UUID.
    if (!stored.isNullOrBlank()) return stored
    if (androidId.isNullOrBlank()) return UUID.randomUUID().toString()
    val digest = MessageDigest.getInstance("SHA-256")
        .digest("com.xiaoxi.mycode:pairing:$androidId".toByteArray(Charsets.UTF_8))
    return digest.joinToString("") { "%02x".format(it) }
}

interface MyCodePrefsStore {
    fun loadCredentials(): PairedHostCredentials?
    fun saveCredentials(creds: PairedHostCredentials)
    fun clearCredentials()

    fun getOrCreateClientId(): String

    var themeMode: AppThemeMode
    var language: AppLanguage
    var notifyApprovals: Boolean
    var requireBiometrics: Boolean
    var permissionMode: PermissionMode
    var lastTaskRepoPath: String?
    var lastTaskAgent: String?
    fun taskPermission(provider: AgentProvider): String?
    fun saveTaskPermission(provider: AgentProvider, value: String)
}

/** Pure in-memory store for deterministic JVM unit tests. */
class InMemoryPrefsStore : MyCodePrefsStore {
    private var creds: PairedHostCredentials? = null
    private var clientId: String = "test-client-" + UUID.randomUUID().toString()

    override fun loadCredentials(): PairedHostCredentials? = creds
    override fun saveCredentials(creds: PairedHostCredentials) { this.creds = creds }
    override fun clearCredentials() { this.creds = null }
    override fun getOrCreateClientId(): String = clientId

    override var themeMode: AppThemeMode = AppThemeMode.SYSTEM
    override var language: AppLanguage = AppLanguage.SYSTEM
    override var notifyApprovals: Boolean = true
    override var requireBiometrics: Boolean = true
    override var permissionMode: PermissionMode = PermissionMode.HOST
    override var lastTaskRepoPath: String? = null
    override var lastTaskAgent: String? = null
    private val taskPermissions = mutableMapOf<AgentProvider, String>()
    override fun taskPermission(provider: AgentProvider): String? = taskPermissions[provider]
    override fun saveTaskPermission(provider: AgentProvider, value: String) { taskPermissions[provider] = value }
}

@Serializable
private data class StoredCredsDTO(
    val baseURL: String,
    val token: String,
    val deviceID: String,
    val hostName: String
)

/**
 * Persists host credentials encrypted with an Android Keystore AES-256-GCM key,
 * alongside user preferences in private SharedPreferences.
 */
class AndroidMyCodePrefsStore(context: Context) : MyCodePrefsStore {
    private val resolver = context.applicationContext.contentResolver
    private val prefs = context.applicationContext.getSharedPreferences("mycode_mobile_prefs", Context.MODE_PRIVATE)
    private val json = Json { ignoreUnknownKeys = true }

    companion object {
        private const val KEY_ALIAS = "mycode_mobile_creds_aes_v1"
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val TRANSFORMATION = "AES/GCM/NoPadding"

        private const val PREF_CREDS_ENC = "creds_enc"
        private const val PREF_CREDS_IV = "creds_iv"
        private const val PREF_CLIENT_ID = "client_id"
        private const val PREF_THEME = "theme_mode"
        private const val PREF_LANG = "language"
        private const val PREF_NOTIFY = "notify_approvals"
        private const val PREF_BIOMETRIC = "require_biometrics"
        private const val PREF_PERM_MODE = "permission_mode"
    }

    private fun getOrCreateKey(): SecretKey {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        (ks.getKey(KEY_ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        gen.init(
            KeyGenParameterSpec.Builder(
                KEY_ALIAS,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
        )
        return gen.generateKey()
    }

    override fun loadCredentials(): PairedHostCredentials? {
        val encB64 = prefs.getString(PREF_CREDS_ENC, null) ?: return null
        val ivB64 = prefs.getString(PREF_CREDS_IV, null) ?: return null
        return runCatching {
            val cipher = Cipher.getInstance(TRANSFORMATION)
            val iv = Base64.decode(ivB64, Base64.NO_WRAP)
            cipher.init(Cipher.DECRYPT_MODE, getOrCreateKey(), GCMParameterSpec(128, iv))
            val plain = cipher.doFinal(Base64.decode(encB64, Base64.NO_WRAP))
            val dto = json.decodeFromString(StoredCredsDTO.serializer(), String(plain, Charsets.UTF_8))
            PairedHostCredentials(dto.baseURL, dto.token, dto.deviceID, dto.hostName)
        }.getOrNull()
    }

    override fun saveCredentials(creds: PairedHostCredentials) {
        try {
            val dto = StoredCredsDTO(creds.baseURL, creds.token, creds.deviceID, creds.hostName)
            val plain = json.encodeToString(StoredCredsDTO.serializer(), dto).toByteArray(Charsets.UTF_8)
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.ENCRYPT_MODE, getOrCreateKey())
            val encrypted = cipher.doFinal(plain)
            prefs.edit()
                .putString(PREF_CREDS_ENC, Base64.encodeToString(encrypted, Base64.NO_WRAP))
                .putString(PREF_CREDS_IV, Base64.encodeToString(cipher.iv, Base64.NO_WRAP))
                .apply()
        } catch (_: Exception) {
        }
    }

    override fun clearCredentials() {
        prefs.edit().remove(PREF_CREDS_ENC).remove(PREF_CREDS_IV).apply()
    }

    override fun getOrCreateClientId(): String {
        val stored = prefs.getString(PREF_CLIENT_ID, null)
        val id = pairingClientId(stored, Settings.Secure.getString(resolver, Settings.Secure.ANDROID_ID))
        if (id != stored) prefs.edit().putString(PREF_CLIENT_ID, id).apply()
        return id
    }

    override var themeMode: AppThemeMode
        get() = AppThemeMode.fromKey(prefs.getString(PREF_THEME, null))
        set(value) { prefs.edit().putString(PREF_THEME, value.key).apply() }

    override var language: AppLanguage
        get() = AppLanguage.fromTag(prefs.getString(PREF_LANG, null))
        set(value) { prefs.edit().putString(PREF_LANG, value.tag).apply() }

    override var notifyApprovals: Boolean
        get() = prefs.getBoolean(PREF_NOTIFY, true)
        set(value) { prefs.edit().putBoolean(PREF_NOTIFY, value).apply() }

    override var requireBiometrics: Boolean
        get() = prefs.getBoolean(PREF_BIOMETRIC, true)
        set(value) { prefs.edit().putBoolean(PREF_BIOMETRIC, value).apply() }

    override fun taskPermission(provider: AgentProvider): String? =
        prefs.getString("task_permission_${provider.apiId}", null)

    override fun saveTaskPermission(provider: AgentProvider, value: String) {
        prefs.edit().putString("task_permission_${provider.apiId}", value).apply()
    }

    override var lastTaskRepoPath: String?
        get() = prefs.getString("last_task_repo_path", null)
        set(value) { prefs.edit().putString("last_task_repo_path", value).apply() }

    override var lastTaskAgent: String?
        get() = prefs.getString("last_task_agent", null)
        set(value) { prefs.edit().putString("last_task_agent", value).apply() }

    override var permissionMode: PermissionMode
        get() = PermissionMode.fromKey(prefs.getString(PREF_PERM_MODE, null))
        set(value) { prefs.edit().putString(PREF_PERM_MODE, value.key).apply() }
}
