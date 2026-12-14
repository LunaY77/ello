package ai.ello.android.core.network

import ai.ello.android.core.model.Base64UrlCodec
import ai.ello.android.core.model.DeviceRole
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.HostCredentials
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.PairingExchangeCrypto
import ai.ello.android.core.model.PairingExchangeRequest
import ai.ello.android.core.model.PairingExchangeResponse
import androidx.datastore.preferences.core.PreferenceDataStoreFactory
import com.google.crypto.tink.Aead
import com.google.crypto.tink.KeyTemplates
import com.google.crypto.tink.KeysetHandle
import com.google.crypto.tink.RegistryConfiguration
import com.google.crypto.tink.aead.AeadConfig
import com.google.crypto.tink.subtle.Ed25519Sign
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.io.File
import java.util.UUID

/**
 * Integration-level unit tests for Tink Ed25519 pairing verification, Tink AEAD DataStore
 * corruption recovery, HTTP 401 selective token revocation, and HTTP 409 inbox resolve conflict.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class PairingAndApiClientTest {

    @get:Rule
    val tempFolder = TemporaryFolder()

    private lateinit var server: MockWebServer
    private lateinit var httpClient: OkHttpClient

    @Before
    fun setUp() {
        AeadConfig.register()
        server = MockWebServer()
        server.start()
        httpClient = OkHttpClient()
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    private class InMemoryTinkAeadProvider : TinkAeadProvider {
        var resetCount: Int = 0
            private set
        private var currentAead: Aead = newAead()

        fun rotateKeyToSimulateKeystoreCorruption() {
            currentAead = newAead()
        }

        override fun getOrCreateAead(): Aead = currentAead

        override fun resetCorruptedKeyset() {
            resetCount += 1
            currentAead = newAead()
        }

        private fun newAead(): Aead =
            KeysetHandle.generateNew(KeyTemplates.get("AES256_GCM"))
                .getPrimitive(RegistryConfiguration.get(), Aead::class.java)
    }

    @Test
    fun pairingSucceedsOnValidEd25519ProofAndRejectsTamperedProofWithoutSaving() = runTest {
        val dataStore = PreferenceDataStoreFactory.create(
            scope = backgroundScope,
            produceFile = { File(tempFolder.newFolder(), "creds_${UUID.randomUUID()}.preferences_pb") },
        )
        val aeadProvider = InMemoryTinkAeadProvider()
        val hostStore = EncryptedHostStore(dataStore, aeadProvider)
        val apiClient = ElloApiClient(httpClient, hostStore)
        val pairingService = PairingService(apiClient, TinkEd25519PairingVerifier(), hostStore)

        val endpoint = server.url("").toString().trimEnd('/')
        val keyPair = Ed25519Sign.KeyPair.newKeyPair()
        val signer = Ed25519Sign(keyPair.privateKey)
        val pubB64 = Base64UrlCodec.encodeNoPad(keyPair.publicKey)
        val fp = PairingExchangeCrypto.computePublicKeyFingerprint(keyPair.publicKey)
        val code = Base64UrlCodec.encodeNoPad(ByteArray(16) { (it + 5).toByte() })
        val uri = "ello://pair?v=1&e=${Base64UrlCodec.encodeNoPad(endpoint.toByteArray())}" +
            "&c=$code&fp=$fp&r=u&x=2500000000"
        val parsed = pairingService.parseForConfirmation(uri, nowEpochSeconds = 1_700_000_000L).getOrThrow()

        // 1) Tampered signature must fail and persist NOTHING
        server.enqueue(
            MockResponse().setResponseCode(200).setBody(
                ElloJson.encodeToString(
                    PairingExchangeResponse.serializer(),
                    PairingExchangeResponse(
                        deviceId = "dev_01JFAKE0000000000000000001",
                        deviceToken = "ello_dev_01JFAKE0000000000000000001.tampered",
                        role = DeviceRole.UI_CLIENT,
                        scopes = listOf("api:read", "api:write"),
                        serverId = "srv_01JFAKE0000000000000000099",
                        serverName = "Spoofed Brain",
                        serverPublicKey = pubB64,
                        serverFingerprint = fp,
                        challengeSignature = Base64UrlCodec.encodeNoPad(ByteArray(64) { 1 }),
                    ),
                ),
            ),
        )

        val rejected = pairingService.completePairing(parsed, deviceName = "Pixel 9", nowEpochSeconds = 1_700_000_000L)
        assertTrue(rejected.isFailure)
        assertTrue(rejected.exceptionOrNull() is PairingSecurityException)
        assertTrue(hostStore.hostProfiles.first().isEmpty())
        server.takeRequest()

        // 2) Valid Ed25519 challenge signature succeeds and encrypts token into DataStore
        server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
            override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse {
                val reqBody = ElloJson.decodeFromString(
                    PairingExchangeRequest.serializer(),
                    request.body.readUtf8(),
                )
                val serverId = "srv_01JREAL0000000000000000001"
                val deviceId = "dev_01JREAL0000000000000000002"
                val msg = PairingExchangeCrypto.buildExchangeMessage(
                    challenge = reqBody.challenge,
                    serverId = serverId,
                    deviceId = deviceId,
                    code = reqBody.code,
                )
                val sigB64 = Base64UrlCodec.encodeNoPad(signer.sign(msg))
                val resp = PairingExchangeResponse(
                    deviceId = deviceId,
                    deviceToken = "ello_dev_01JREAL0000000000000000002.valid_secret_token_value",
                    role = DeviceRole.UI_CLIENT,
                    scopes = listOf("api:read", "api:write"),
                    serverId = serverId,
                    serverName = "Windows Main Brain",
                    serverPublicKey = pubB64,
                    serverFingerprint = fp,
                    challengeSignature = sigB64,
                )
                return MockResponse()
                    .setResponseCode(200)
                    .setBody(ElloJson.encodeToString(PairingExchangeResponse.serializer(), resp))
            }
        }

        val accepted = pairingService.completePairing(parsed, deviceName = "Pixel 9", nowEpochSeconds = 1_700_000_000L)
        assertTrue(accepted.isSuccess)
        val savedProfile = accepted.getOrThrow()
        assertEquals("Windows Main Brain", savedProfile.serverName)
        val savedCreds = hostStore.getCredentials(savedProfile.id)
        assertNotNull(savedCreds)
        assertEquals("ello_dev_01JREAL0000000000000000002.valid_secret_token_value", savedCreds!!.deviceToken)
    }

    @Test
    fun encryptedStoreRecoversGracefullyFromAeadKeystoreCorruption() = runTest {
        val dataStore = PreferenceDataStoreFactory.create(
            scope = backgroundScope,
            produceFile = { File(tempFolder.newFolder(), "corrupt_${UUID.randomUUID()}.preferences_pb") },
        )
        val aeadProvider = InMemoryTinkAeadProvider()
        val hostStore = EncryptedHostStore(dataStore, aeadProvider)

        val profile = HostProfile(
            id = "host_1",
            serverId = "srv_1",
            serverName = "Windows Brain",
            endpoint = "http://100.84.12.9:8765",
            serverFingerprint = "AAAAAAAAAAA",
            deviceId = "dev_1",
            tokenPrefix = "01JFAKE1",
            addedAtEpochMs = 1L,
        )
        val creds = HostCredentials(
            hostProfileId = "host_1",
            deviceId = "dev_1",
            deviceToken = "ello_dev_secret",
            serverPublicKey = "pub",
            serverFingerprint = "AAAAAAAAAAA",
        )
        hostStore.savePairedHost(profile, creds)
        assertEquals("ello_dev_secret", hostStore.getCredentials("host_1")?.deviceToken)

        // Simulate OEM ROM keystore wipe -> AEAD decryption fails with GeneralSecurityException
        aeadProvider.rotateKeyToSimulateKeystoreCorruption()

        val recovered = hostStore.getCredentials("host_1")
        assertNull(recovered)
        assertTrue(hostStore.keystoreResetNotice.value)
        assertEquals(1, aeadProvider.resetCount)
    }

    @Test
    fun http401ClearsOnlyRevokedHostAndHttp409SurfacesInboxConflict() = runTest {
        val dataStore = PreferenceDataStoreFactory.create(
            scope = backgroundScope,
            produceFile = { File(tempFolder.newFolder(), "http_${UUID.randomUUID()}.preferences_pb") },
        )
        val hostStore = EncryptedHostStore(dataStore, InMemoryTinkAeadProvider())
        val apiClient = ElloApiClient(httpClient, hostStore)
        val endpoint = server.url("").toString().trimEnd('/')

        val hostA = HostProfile("host_a", "srv_a", "Host A", endpoint, "AAAAAAAAAAA", "dev_a", "aaaaaaaa", addedAtEpochMs = 1L)
        val hostB = HostProfile("host_b", "srv_b", "Host B", endpoint, "BBBBBBBBBBB", "dev_b", "bbbbbbbb", addedAtEpochMs = 2L)
        hostStore.savePairedHost(hostA, HostCredentials("host_a", "dev_a", "ello_dev_token_a", "pubA", "AAAAAAAAAAA"))
        hostStore.savePairedHost(hostB, HostCredentials("host_b", "dev_b", "ello_dev_token_b", "pubB", "BBBBBBBBBBB"))

        // 401 on hostA clears only hostA's token, preserving hostB
        server.enqueue(MockResponse().setResponseCode(401).setBody("""{"detail":"revoked"}"""))
        val err401 = runCatching { apiClient.bootstrap(hostA) }.exceptionOrNull() as? ElloHttpException
        assertNotNull(err401)
        assertTrue(err401!!.isUnauthorized)
        assertNull(hostStore.getCredentials("host_a"))
        assertEquals("ello_dev_token_b", hostStore.getCredentials("host_b")?.deviceToken)
        server.takeRequest()

        // 409 on inbox resolve sends Idempotency-Key + optimistic lock fields and exposes isConflict
        server.enqueue(MockResponse().setResponseCode(409).setBody("""{"detail":"already resolved"}"""))
        val err409 = runCatching {
            apiClient.resolveInbox(
                host = hostB,
                itemId = "inb_123",
                request = InboxResolveRequest.Cmd(
                    decision = "allow",
                    rememberScope = "once",
                    expectedRevision = 4,
                    expectedArgsHash = "sha256:xyz",
                ),
                idempotencyKey = "idem-409-test",
            )
        }.exceptionOrNull() as? ElloHttpException
        assertNotNull(err409)
        assertTrue(err409!!.isConflict)

        val recorded = server.takeRequest()
        assertEquals("idem-409-test", recorded.getHeader("Idempotency-Key"))
        assertEquals("Bearer ello_dev_token_b", recorded.getHeader("Authorization"))
        val sentBody = recorded.body.readUtf8()
        assertTrue(sentBody.contains("\"kind\":\"cmd\""))
        assertTrue(sentBody.contains("\"decided_via\":\"app\""))
        assertTrue(sentBody.contains("\"expected_revision\":4"))
    }
}
