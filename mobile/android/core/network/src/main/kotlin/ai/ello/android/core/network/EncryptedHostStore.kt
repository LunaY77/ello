package ai.ello.android.core.network

import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.HostCredentials
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.ThemeMode
import android.content.Context
import android.util.Base64
import androidx.datastore.core.DataStore
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.core.booleanPreferencesKey
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.preferencesDataStore
import com.google.crypto.tink.Aead
import com.google.crypto.tink.KeyTemplates
import com.google.crypto.tink.RegistryConfiguration
import com.google.crypto.tink.aead.AeadConfig
import com.google.crypto.tink.integration.android.AndroidKeysetManager
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer
import java.security.GeneralSecurityException
import java.security.KeyStoreException
import javax.crypto.AEADBadTagException
import javax.inject.Inject
import javax.inject.Singleton

private val Context.elloCredentialDataStore: DataStore<Preferences> by preferencesDataStore(
    name = "ello_secure_store",
)

/** Abstraction over Tink AEAD provider so unit tests can inject a deterministic keyset. */
interface TinkAeadProvider {
    fun getOrCreateAead(): Aead
    fun resetCorruptedKeyset()
}

/**
 * Hardware-backed Android Keystore + Google Tink AES256-GCM AEAD provider.
 *
 * Replaces deprecated `EncryptedSharedPreferences` with Tink's [AndroidKeysetManager].
 */
@Singleton
class AndroidKeystoreAeadProvider @Inject constructor(
    @ApplicationContext private val context: Context,
) : TinkAeadProvider {

    companion object {
        private const val KEYSET_NAME = "ello_credential_keyset"
        private const val PREF_FILE_NAME = "ello_tink_keyset_prefs"
        private const val MASTER_KEY_URI = "android-keystore://ello_companion_master_key"
    }

    @Volatile
    private var cachedAead: Aead? = null

    init {
        AeadConfig.register()
    }

    @Synchronized
    override fun getOrCreateAead(): Aead {
        cachedAead?.let { return it }
        val handle = try {
            buildKeysetHandle()
        } catch (e: GeneralSecurityException) {
            // OEM ROM update or keystore invalidation: wipe corrupted keyset and regenerate cleanly.
            resetCorruptedKeyset()
            buildKeysetHandle()
        }
        val aead = handle.getPrimitive(RegistryConfiguration.get(), Aead::class.java)
        cachedAead = aead
        return aead
    }

    @Synchronized
    override fun resetCorruptedKeyset() {
        cachedAead = null
        context.getSharedPreferences(PREF_FILE_NAME, Context.MODE_PRIVATE)
            .edit()
            .clear()
            .apply()
    }

    private fun buildKeysetHandle() = AndroidKeysetManager.Builder()
        .withSharedPref(context, KEYSET_NAME, PREF_FILE_NAME)
        .withKeyTemplate(KeyTemplates.get("AES256_GCM"))
        .withMasterKeyUri(MASTER_KEY_URI)
        .build()
        .keysetHandle
}

/**
 * Stores paired host metadata in Jetpack DataStore and encrypts sensitive `ello_dev_` tokens
 * and Ed25519 server public keys with Google Tink AES256-GCM AEAD + Android Keystore.
 *
 * Never writes plaintext tokens to disk. Gracefully catches [AEADBadTagException] and
 * [KeyStoreException], clearing only the damaged encrypted blob and raising [keystoreResetNotice]
 * so the user is smoothly guided to re-scan instead of crash-looping.
 */
@Singleton
class EncryptedHostStore(
    private val dataStore: DataStore<Preferences>,
    private val aeadProvider: TinkAeadProvider,
) {
    @Inject
    constructor(
        @ApplicationContext context: Context,
        aeadProvider: AndroidKeystoreAeadProvider,
    ) : this(context.elloCredentialDataStore, aeadProvider)

    companion object {
        private val KEY_HOST_PROFILES = stringPreferencesKey("host_profiles_json")
        private val KEY_ACTIVE_HOST_ID = stringPreferencesKey("active_host_id")
        private val KEY_ENCRYPTED_CREDENTIALS = stringPreferencesKey("encrypted_credentials_b64")
        private val KEY_THEME_MODE = stringPreferencesKey("theme_mode")
        private val KEY_BG_ALERTS = booleanPreferencesKey("background_approval_alerts")
        private val ASSOCIATED_DATA = "ello_android_host_credentials_v1".toByteArray(Charsets.UTF_8)

        private val profileListSerializer = ListSerializer(HostProfile.serializer())
        private val credentialMapSerializer = MapSerializer(String.serializer(), HostCredentials.serializer())
    }

    private val _keystoreResetNotice = MutableStateFlow(false)
    val keystoreResetNotice: StateFlow<Boolean> = _keystoreResetNotice.asStateFlow()

    val hostProfiles: Flow<List<HostProfile>> = dataStore.data.map { prefs ->
        decodeProfiles(prefs[KEY_HOST_PROFILES])
    }

    val activeHostId: Flow<String?> = dataStore.data.map { prefs ->
        prefs[KEY_ACTIVE_HOST_ID]
    }

    val themeMode: Flow<ThemeMode> = dataStore.data.map { prefs ->
        prefs[KEY_THEME_MODE]?.let { raw ->
            runCatching { ThemeMode.valueOf(raw) }.getOrDefault(ThemeMode.SYSTEM)
        } ?: ThemeMode.SYSTEM
    }

    val backgroundApprovalAlerts: Flow<Boolean> = dataStore.data.map { prefs ->
        prefs[KEY_BG_ALERTS] ?: false
    }

    fun dismissKeystoreResetNotice() {
        _keystoreResetNotice.value = false
    }

    /** Persists a newly verified host profile alongside its AEAD-encrypted credentials and selects it. */
    suspend fun savePairedHost(profile: HostProfile, credentials: HostCredentials) {
        val existingCreds = readCredentialsMapSafely().toMutableMap()
        existingCreds[profile.id] = credentials
        val encrypted = encryptCredentialsMap(existingCreds)

        dataStore.edit { prefs ->
            val currentProfiles = decodeProfiles(prefs[KEY_HOST_PROFILES])
                .filterNot { it.id == profile.id || it.serverId == profile.serverId }
            val updated = listOf(profile) + currentProfiles
            prefs[KEY_HOST_PROFILES] = ElloJson.encodeToString(profileListSerializer, updated)
            prefs[KEY_ACTIVE_HOST_ID] = profile.id
            prefs[KEY_ENCRYPTED_CREDENTIALS] = encrypted
        }
    }

    /** Switches the active host profile id. */
    suspend fun setActiveHost(hostProfileId: String) {
        dataStore.edit { prefs ->
            prefs[KEY_ACTIVE_HOST_ID] = hostProfileId
        }
    }

    /** Reads the decrypted [HostCredentials] for [hostProfileId], or `null` if revoked/missing. */
    suspend fun getCredentials(hostProfileId: String): HostCredentials? {
        return readCredentialsMapSafely()[hostProfileId]
    }

    /**
     * Clears ONLY the revoked host's token (triggered on HTTP 401), keeping other paired
     * hosts and their credentials completely untouched.
     */
    suspend fun clearCredentialsForHost(hostProfileId: String) {
        val currentCreds = readCredentialsMapSafely().toMutableMap()
        if (currentCreds.remove(hostProfileId) == null) return
        val encrypted = encryptCredentialsMap(currentCreds)
        dataStore.edit { prefs ->
            prefs[KEY_ENCRYPTED_CREDENTIALS] = encrypted
        }
    }

    /** Completely removes a paired host profile and its encrypted credentials. */
    suspend fun removeHost(hostProfileId: String) {
        val currentCreds = readCredentialsMapSafely().toMutableMap()
        currentCreds.remove(hostProfileId)
        val encrypted = encryptCredentialsMap(currentCreds)

        dataStore.edit { prefs ->
            val remaining = decodeProfiles(prefs[KEY_HOST_PROFILES]).filterNot { it.id == hostProfileId }
            prefs[KEY_HOST_PROFILES] = ElloJson.encodeToString(profileListSerializer, remaining)
            prefs[KEY_ENCRYPTED_CREDENTIALS] = encrypted
            if (prefs[KEY_ACTIVE_HOST_ID] == hostProfileId) {
                val nextId = remaining.firstOrNull()?.id
                if (nextId != null) {
                    prefs[KEY_ACTIVE_HOST_ID] = nextId
                } else {
                    prefs.remove(KEY_ACTIVE_HOST_ID)
                }
            }
        }
    }

    suspend fun setThemeMode(mode: ThemeMode) {
        dataStore.edit { prefs ->
            prefs[KEY_THEME_MODE] = mode.name
        }
    }

    suspend fun setBackgroundApprovalAlerts(enabled: Boolean) {
        dataStore.edit { prefs ->
            prefs[KEY_BG_ALERTS] = enabled
        }
    }

    private suspend fun readCredentialsMapSafely(): Map<String, HostCredentials> {
        val prefs = dataStore.data.first()
        val rawB64 = prefs[KEY_ENCRYPTED_CREDENTIALS] ?: return emptyMap()
        return try {
            val ciphertext = Base64.decode(rawB64, Base64.NO_WRAP)
            val aead = aeadProvider.getOrCreateAead()
            val plaintext = aead.decrypt(ciphertext, ASSOCIATED_DATA)
            ElloJson.decodeFromString(credentialMapSerializer, plaintext.toString(Charsets.UTF_8))
        } catch (e: Exception) {
            when (e) {
                is AEADBadTagException,
                is KeyStoreException,
                is GeneralSecurityException,
                is IllegalArgumentException,
                -> {
                    // Corrupted keystore or unreadable ciphertext: reset securely without crashing.
                    aeadProvider.resetCorruptedKeyset()
                    dataStore.edit { it.remove(KEY_ENCRYPTED_CREDENTIALS) }
                    _keystoreResetNotice.value = true
                    emptyMap()
                }
                else -> throw e
            }
        }
    }

    private fun encryptCredentialsMap(map: Map<String, HostCredentials>): String {
        val plaintext = ElloJson.encodeToString(credentialMapSerializer, map).toByteArray(Charsets.UTF_8)
        val ciphertext = aeadProvider.getOrCreateAead().encrypt(plaintext, ASSOCIATED_DATA)
        return Base64.encodeToString(ciphertext, Base64.NO_WRAP)
    }

    private fun decodeProfiles(raw: String?): List<HostProfile> {
        if (raw.isNullOrBlank()) return emptyList()
        return runCatching {
            ElloJson.decodeFromString(profileListSerializer, raw)
        }.getOrDefault(emptyList())
    }
}
