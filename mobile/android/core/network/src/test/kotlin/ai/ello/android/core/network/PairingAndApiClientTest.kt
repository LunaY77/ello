package ai.ello.android.core.network

import ai.ello.android.core.model.Base64UrlCodec
import ai.ello.android.core.model.ClassifiedApiError
import ai.ello.android.core.model.DeviceRole
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.HostCredentials
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.PairingExchangeCrypto
import ai.ello.android.core.model.PairingExchangeRequest
import ai.ello.android.core.model.PairingExchangeResponse
import ai.ello.android.core.model.PairingUriException
import ai.ello.android.core.model.WorkItemArtifactView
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
import okhttp3.Request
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
import java.io.IOException
import java.util.UUID

/**
 * Integration-level unit tests for Tink Ed25519 pairing verification, loopback QR blocking,
 * Tink AEAD DataStore corruption recovery, HTTP 401 single-host revocation, RFC 9457 three-way
 * HTTP 409 inbox conflict classification, and `run.activity` Global SSE parsing.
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
        httpClient = NetworkModule.createHardenedOkHttpClient()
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
    fun pairingBlocksLoopbackQrByDefaultAndSucceedsOnValidEd25519Proof() = runTest {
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

        // Default mobile QR scan blocks loopback without firing any HTTP request
        val loopbackBlocked = pairingService.parseForConfirmation(uri, nowEpochSeconds = 1_700_000_000L)
        assertTrue(loopbackBlocked.exceptionOrNull() is PairingUriException.LoopbackEndpointNotReachable)
        assertEquals(0, server.requestCount)

        val parsed = pairingService.parseForConfirmation(
            rawUri = uri,
            nowEpochSeconds = 1_700_000_000L,
            allowLoopback = true,
        ).getOrThrow()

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
                        serverName = "Spoofed Host",
                        serverPublicKey = pubB64,
                        serverFingerprint = fp,
                        challengeSignature = Base64UrlCodec.encodeNoPad(ByteArray(64) { 1 }),
                    ),
                ),
            ),
        )

        val rejected = pairingService.completePairing(
            parsedUri = parsed,
            deviceName = "Pixel 9",
            nowEpochSeconds = 1_700_000_000L,
            allowLoopback = true,
        )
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
                    serverName = "MacBook Pro",
                    serverPublicKey = pubB64,
                    serverFingerprint = fp,
                    challengeSignature = sigB64,
                )
                return MockResponse()
                    .setResponseCode(200)
                    .setBody(ElloJson.encodeToString(PairingExchangeResponse.serializer(), resp))
            }
        }

        val accepted = pairingService.completePairing(
            parsedUri = parsed,
            deviceName = "Pixel 9",
            nowEpochSeconds = 1_700_000_000L,
            allowLoopback = true,
        )
        assertTrue(accepted.isSuccess)
        val savedProfile = accepted.getOrThrow()
        assertEquals("MacBook Pro", savedProfile.serverName)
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
            serverName = "Mac Studio",
            endpoint = "http://100.84.12.9:18421",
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

        aeadProvider.rotateKeyToSimulateKeystoreCorruption()

        val recovered = hostStore.getCredentials("host_1")
        assertNull(recovered)
        assertTrue(hostStore.keystoreResetNotice.value)
        assertEquals(1, aeadProvider.resetCount)
    }

    @Test
    fun http401ClearsOnlyRevokedHostAndRfc9457Http409ClassifiesThreeWayInboxConflicts() = runTest {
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
        server.enqueue(
            MockResponse().setResponseCode(401).setBody(
                """{"type":"urn:ello:error:auth.unauthenticated","title":"Unauthenticated","status":401,"detail":"Revoked","code":"auth.unauthenticated","origin":"client","retryable":false}""",
            ),
        )
        val err401 = runCatching { apiClient.bootstrap(hostA) }.exceptionOrNull() as? ApiHttpException
        assertNotNull(err401)
        assertTrue(err401!!.isUnauthorized)
        assertTrue(err401.classified is ClassifiedApiError.UnauthorizedHostRevoked)
        assertNull(hostStore.getCredentials("host_a"))
        assertEquals("ello_dev_token_b", hostStore.getCredentials("host_b")?.deviceToken)
        server.takeRequest()

        // 409 collab.already_resolved -> InboxAlreadyResolved
        server.enqueue(
            MockResponse().setResponseCode(409).setBody(
                """{"type":"urn:ello:error:collab.already_resolved","title":"Already Resolved","status":409,"detail":"Already resolved","code":"collab.already_resolved","origin":"client","retryable":false}""",
            ),
        )
        val errAlready = runCatching {
            apiClient.resolveInbox(
                host = hostB,
                itemId = "inb_123",
                request = InboxResolveRequest.Cmd(
                    decision = "allow",
                    rememberScope = "once",
                    expectedRevision = 4L,
                    expectedArgsHash = "sha256:xyz",
                ),
                idempotencyKey = "idem-409-test",
            )
        }.exceptionOrNull() as? ApiHttpException
        assertNotNull(errAlready)
        assertTrue(errAlready!!.isConflict)
        assertTrue(errAlready.classified is ClassifiedApiError.InboxAlreadyResolved)

        val recorded = server.takeRequest()
        assertEquals("idem-409-test", recorded.getHeader("Idempotency-Key"))
        assertEquals("Bearer ello_dev_token_b", recorded.getHeader("Authorization"))
        val sentBody = recorded.body.readUtf8()
        assertTrue(sentBody.contains("\"kind\":\"cmd\""))
        assertTrue(sentBody.contains("\"decided_via\":\"app\""))
        assertTrue(sentBody.contains("\"expected_revision\":4"))

        // 409 common.conflict expected_args_hash_mismatch -> InboxParameterChanged
        server.enqueue(
            MockResponse().setResponseCode(409).setBody(
                """{"type":"urn:ello:error:common.conflict","title":"Conflict","status":409,"detail":"Mismatch","code":"common.conflict","origin":"client","retryable":false,"details":{"reason":"expected_args_hash_mismatch"}}""",
            ),
        )
        val errParamChanged = runCatching {
            apiClient.resolveInbox(
                host = hostB,
                itemId = "inb_123",
                request = InboxResolveRequest.SoulEdit(decision = "allow", expectedRevision = 4L),
            )
        }.exceptionOrNull() as? ApiHttpException
        assertTrue(errParamChanged?.classified is ClassifiedApiError.InboxParameterChanged)
        server.takeRequest()

        // Pure-memory Global SSE run.activity frame decoding
        val runActivityFrame = SseStreamMessage.Event(
            id = "205",
            type = "run.activity",
            data = """
                {
                  "seq": 205,
                  "event": "run.activity",
                  "entity": "run",
                  "entity_id": "run_99",
                  "op": "activity",
                  "payload": {
                    "run_id": "run_99",
                    "session_id": "ses_1",
                    "bot_id": "bot_dev",
                    "status": "running",
                    "current_activity": "Running gradle tests"
                  }
                }
            """.trimIndent(),
        )
        val parsedActivity = runActivityFrame.decodeRunActivityOrNull()
        assertNotNull(parsedActivity)
        assertEquals("bot_dev", parsedActivity!!.botId)
        assertEquals("Running gradle tests", parsedActivity.currentActivity)
        assertTrue(parsedActivity.isActiveRun)
    }

    @Test
    fun pairingRejectsExecutionNodeRoleAndInvalidTokenPrefixEvenWithValidEd25519Signature() = runTest {
        val dataStore = PreferenceDataStoreFactory.create(
            scope = backgroundScope,
            produceFile = { File(tempFolder.newFolder(), "role_${UUID.randomUUID()}.preferences_pb") },
        )
        val hostStore = EncryptedHostStore(dataStore, InMemoryTinkAeadProvider())
        val apiClient = ElloApiClient(httpClient, hostStore)
        val pairingService = PairingService(apiClient, TinkEd25519PairingVerifier(), hostStore)

        val endpoint = server.url("").toString().trimEnd('/')
        val keyPair = Ed25519Sign.KeyPair.newKeyPair()
        val signer = Ed25519Sign(keyPair.privateKey)
        val pubB64 = Base64UrlCodec.encodeNoPad(keyPair.publicKey)
        val fp = PairingExchangeCrypto.computePublicKeyFingerprint(keyPair.publicKey)
        val code = Base64UrlCodec.encodeNoPad(ByteArray(16) { (it + 7).toByte() })
        val uri = "ello://pair?v=1&e=${Base64UrlCodec.encodeNoPad(endpoint.toByteArray())}" +
            "&c=$code&fp=$fp&r=u&x=2500000000"
        val parsed = pairingService.parseForConfirmation(
            rawUri = uri,
            nowEpochSeconds = 1_700_000_000L,
            allowLoopback = true,
        ).getOrThrow()

        fun installDispatcher(role: DeviceRole, token: String) {
            server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
                override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse {
                    val reqBody = ElloJson.decodeFromString(
                        PairingExchangeRequest.serializer(),
                        request.body.readUtf8(),
                    )
                    val serverId = "srv_role_test"
                    val deviceId = "dev_role_test"
                    val msg = PairingExchangeCrypto.buildExchangeMessage(
                        challenge = reqBody.challenge,
                        serverId = serverId,
                        deviceId = deviceId,
                        code = reqBody.code,
                    )
                    val sigB64 = Base64UrlCodec.encodeNoPad(signer.sign(msg))
                    val resp = PairingExchangeResponse(
                        deviceId = deviceId,
                        deviceToken = token,
                        role = role,
                        scopes = listOf("api:read"),
                        serverId = serverId,
                        serverName = "Host",
                        serverPublicKey = pubB64,
                        serverFingerprint = fp,
                        challengeSignature = sigB64,
                    )
                    return MockResponse()
                        .setResponseCode(200)
                        .setBody(ElloJson.encodeToString(PairingExchangeResponse.serializer(), resp))
                }
            }
        }

        installDispatcher(DeviceRole.EXECUTION_NODE, "ello_dev_valid_secret")
        val wrongRole = pairingService.completePairing(parsed, nowEpochSeconds = 1_700_000_000L, allowLoopback = true)
        assertTrue(wrongRole.exceptionOrNull() is PairingSecurityException)
        assertTrue(hostStore.hostProfiles.first().isEmpty())

        installDispatcher(DeviceRole.UI_CLIENT, "not_an_ello_token")
        val wrongToken = pairingService.completePairing(parsed, nowEpochSeconds = 1_700_000_000L, allowLoopback = true)
        assertTrue(wrongToken.exceptionOrNull() is PairingSecurityException)
        assertTrue(hostStore.hostProfiles.first().isEmpty())
    }

    @Test
    fun repairingSameServerIdCleansOldCredentialsAndNotifiesCacheHookAndHandlesIoExceptionAnd401Callback() = runTest {
        val dataStore = PreferenceDataStoreFactory.create(
            scope = backgroundScope,
            produceFile = { File(tempFolder.newFolder(), "repair_${UUID.randomUUID()}.preferences_pb") },
        )
        var throwIoOnRead = false
        val baseProvider = InMemoryTinkAeadProvider()
        val ioFaultProvider = object : TinkAeadProvider {
            override fun getOrCreateAead(): Aead {
                if (throwIoOnRead) {
                    throwIoOnRead = false
                    throw IOException("Corrupted protobuf keyset pref")
                }
                return baseProvider.getOrCreateAead()
            }

            override fun resetCorruptedKeyset() {
                baseProvider.resetCorruptedKeyset()
            }
        }
        val hostStore = EncryptedHostStore(dataStore, ioFaultProvider)
        val cleanedProfileIds = mutableListOf<String>()
        hostStore.setReplacedHostCleanupHook { ids -> cleanedProfileIds.addAll(ids) }

        val endpoint = server.url("").toString().trimEnd('/')
        val oldProfile = HostProfile("host_old", "srv_same", "Host", endpoint, "AAAAAAAAAAA", "dev_1", "11111111", addedAtEpochMs = 1L)
        val newProfile = HostProfile("host_new", "srv_same", "Host", endpoint, "AAAAAAAAAAA", "dev_2", "22222222", addedAtEpochMs = 2L)
        hostStore.savePairedHost(oldProfile, HostCredentials("host_old", "dev_1", "ello_dev_old", "pub", "AAAAAAAAAAA"))

        val replaced = hostStore.savePairedHost(newProfile, HostCredentials("host_new", "dev_2", "ello_dev_new", "pub", "AAAAAAAAAAA"))
        assertEquals(listOf("host_old"), replaced)
        assertEquals(listOf("host_old"), cleanedProfileIds)
        assertNull(hostStore.getCredentials("host_old"))
        assertEquals("ello_dev_new", hostStore.getCredentials("host_new")?.deviceToken)

        throwIoOnRead = true
        assertNull(hostStore.getCredentials("host_new"))
        assertTrue(hostStore.keystoreResetNotice.value)
        assertEquals(1, baseProvider.resetCount)

        hostStore.savePairedHost(newProfile, HostCredentials("host_new", "dev_2", "ello_dev_live", "pub", "AAAAAAAAAAA"))
        val apiClient = ElloApiClient(httpClient, hostStore)
        val unauthorizedIds = mutableListOf<String>()
        apiClient.setUnauthorizedListener { hostId -> unauthorizedIds.add(hostId) }

        server.enqueue(MockResponse().setResponseCode(401).setBody("""{"detail":"revoked"}"""))
        val err = runCatching { apiClient.listPendingInbox(newProfile) }.exceptionOrNull()
        assertTrue("Expected 401 ApiHttpException, got $err", err is ApiHttpException && err.isUnauthorized)
        assertEquals(listOf("host_new"), unauthorizedIds)
        server.takeRequest()

        val publicHost = newProfile.copy(endpoint = "http://8.8.8.8:8765")
        val blocked = runCatching { apiClient.bootstrap(publicHost) }.exceptionOrNull()
        assertTrue(
            "Expected CleartextPublicEndpointNotAllowed, got $blocked",
            blocked is PairingUriException.CleartextPublicEndpointNotAllowed,
        )
        assertEquals(listOf("host_new"), unauthorizedIds)
    }

    @Test
    fun readWorkItemArtifactTextUsesLiteralItemPrefixWithoutStrippingExistingPrefix() = runTest {
        val dataStore = PreferenceDataStoreFactory.create(
            scope = backgroundScope,
            produceFile = { File(tempFolder.newFolder(), "art_${UUID.randomUUID()}.preferences_pb") },
        )
        val hostStore = EncryptedHostStore(dataStore, InMemoryTinkAeadProvider())
        val apiClient = ElloApiClient(httpClient, hostStore)
        val endpoint = server.url("").toString().trimEnd('/')
        val host = HostProfile("host_art", "srv_art", "Host", endpoint, "AAAAAAAAAAA", "dev_1", "11111111", addedAtEpochMs = 1L)
        hostStore.savePairedHost(host, HostCredentials("host_art", "dev_1", "ello_dev_art", "pub", "AAAAAAAAAAA"))

        server.enqueue(
            MockResponse().setResponseCode(200).setBody(
                """{"path":"reports/summary.md","content":"# OK","etag":"e1","language":"markdown","size_bytes":4,"is_binary":false,"truncated":false}""",
            ),
        )
        val fileResp = apiClient.readWorkItemArtifactText(host, "item_01JXYZ", "reports/summary.md")
        assertEquals("# OK", fileResp.content)

        val recorded = server.takeRequest()
        val reqUrl = recorded.requestUrl!!
        assertEquals("/v1/worktrees/item_item_01JXYZ/files/content", reqUrl.encodedPath)
        assertEquals("reports/summary.md", reqUrl.queryParameter("path"))
        assertEquals("true", reqUrl.queryParameter("allow_truncated"))
    }

    @Test
    fun hardenedOkHttpClientBlocks302And307RedirectsToPublicCleartextAndNeverReplaysPairingCode() = runTest {
        val dataStore = PreferenceDataStoreFactory.create(
            scope = backgroundScope,
            produceFile = { File(tempFolder.newFolder(), "redir_${UUID.randomUUID()}.preferences_pb") },
        )
        val hostStore = EncryptedHostStore(dataStore, InMemoryTinkAeadProvider())
        val apiClient = ElloApiClient(httpClient, hostStore)
        val pairingService = PairingService(apiClient, TinkEd25519PairingVerifier(), hostStore)
        val endpoint = server.url("").toString().trimEnd('/')

        val keyPair = Ed25519Sign.KeyPair.newKeyPair()
        val fp = PairingExchangeCrypto.computePublicKeyFingerprint(keyPair.publicKey)
        val code = Base64UrlCodec.encodeNoPad(ByteArray(16) { (it + 9).toByte() })
        val uri = "ello://pair?v=1&e=${Base64UrlCodec.encodeNoPad(endpoint.toByteArray())}" +
            "&c=$code&fp=$fp&r=u&x=2500000000"
        val parsed = pairingService.parseForConfirmation(
            rawUri = uri,
            nowEpochSeconds = 1_700_000_000L,
            allowLoopback = true,
        ).getOrThrow()

        // 1) HTTP 302 on /v1/pairing/exchange MUST NOT follow redirect to http://8.8.8.8/...
        server.enqueue(
            MockResponse()
                .setResponseCode(302)
                .addHeader("Location", "http://8.8.8.8/v1/pairing/exchange"),
        )
        val pair302 = pairingService.completePairing(parsed, nowEpochSeconds = 1_700_000_000L, allowLoopback = true)
        assertTrue(pair302.isFailure)
        val pairErr = pair302.exceptionOrNull() as? ApiHttpException
        assertNotNull("Expected ApiHttpException for 302 without following redirect", pairErr)
        assertEquals(302, pairErr!!.statusCode)
        assertEquals(1, server.requestCount)
        assertTrue(hostStore.hostProfiles.first().isEmpty())
        server.takeRequest()

        // 2) HTTP 307 on authenticated /v1/bootstrap MUST NOT follow redirect to http://8.8.8.8/...
        val host = HostProfile("host_r", "srv_r", "Host", endpoint, fp, "dev_r", "rrrrrrrr", addedAtEpochMs = 1L)
        hostStore.savePairedHost(host, HostCredentials("host_r", "dev_r", "ello_dev_secret_r", "pub", fp))
        server.enqueue(
            MockResponse()
                .setResponseCode(307)
                .addHeader("Location", "http://8.8.8.8/v1/bootstrap"),
        )
        val boot307 = runCatching { apiClient.bootstrap(host) }.exceptionOrNull() as? ApiHttpException
        assertNotNull("Expected ApiHttpException for 307 without following redirect", boot307)
        assertEquals(307, boot307!!.statusCode)
        server.takeRequest()

        // 3) Network-layer EndpointSecurityNetworkInterceptor directly blocks raw public cleartext HTTP
        val directErr = runCatching {
            httpClient.newCall(
                Request.Builder().url("http://8.8.8.8/v1/bootstrap").get().build(),
            ).execute()
        }.exceptionOrNull()
        assertTrue("Expected IOException from EndpointSecurityNetworkInterceptor, got $directErr", directErr is IOException)
        assertTrue(
            "Expected CleartextPublicEndpointNotAllowed cause, got ${directErr?.cause}",
            directErr?.cause is PairingUriException.CleartextPublicEndpointNotAllowed,
        )
    }

    @Test
    fun sseClientSets45SecondReadTimeoutAndArtifactDownloadPreservesSubdirectoryPath() = runTest {
        val dataStore = PreferenceDataStoreFactory.create(
            scope = backgroundScope,
            produceFile = { File(tempFolder.newFolder(), "sse_art_${UUID.randomUUID()}.preferences_pb") },
        )
        val hostStore = EncryptedHostStore(dataStore, InMemoryTinkAeadProvider())
        val sseClient = SseStreamClient(httpClient)
        assertEquals(45_000L, sseClient.readTimeoutMillis)

        val apiClient = ElloApiClient(httpClient, hostStore)
        val endpoint = server.url("").toString().trimEnd('/')
        val host = HostProfile("host_sub", "srv_sub", "Host", endpoint, "AAAAAAAAAAA", "dev_1", "11111111", addedAtEpochMs = 1L)
        hostStore.savePairedHost(host, HostCredentials("host_sub", "dev_1", "ello_dev_sub", "pub", "AAAAAAAAAAA"))

        // 1) Subdirectory artifact screenshots/01.png hits /v1/items/:id/artifacts/screenshots/01.png
        val expectedPng = byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47)
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody(okio.Buffer().write(expectedPng)),
        )
        val subdirArtifact = WorkItemArtifactView(
            itemId = "item_7",
            relPath = "screenshots/01.png",
            filename = "01.png",
            contentType = "image/png",
            sizeBytes = 4L,
            source = "artifacts",
            uri = "/v1/items/item_7/artifacts/screenshots/01.png",
        )
        val downloaded = apiClient.downloadWorkItemArtifactBytes(host, "item_7", subdirArtifact)
        assertTrue(expectedPng.contentEquals(downloaded))
        assertEquals("/v1/items/item_7/artifacts/screenshots/01.png", server.takeRequest().path)

        // 2) Root attachment proof.png hits /v1/items/:id/attachments/proof.png
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody(okio.Buffer().write(expectedPng)),
        )
        val rootArtifact = WorkItemArtifactView(
            itemId = "item_7",
            relPath = "proof.png",
            filename = "proof.png",
            contentType = "image/png",
            sizeBytes = 4L,
            source = "attachments",
            uri = "/v1/items/item_7/attachments/proof.png",
        )
        apiClient.downloadWorkItemArtifactBytes(host, "item_7", rootArtifact)
        assertEquals("/v1/items/item_7/attachments/proof.png", server.takeRequest().path)

        // 3) listSessions with botId = null omits bot_id query parameter for whole-host activity hydration
        server.enqueue(
            MockResponse().setResponseCode(200).setBody(
                """{"items":[{"id":"ses_1","bot_id":"bot_dev","bot_name":"developer-mac","session_kind":"home","harness_id":"native","title":"主会话","last_message_preview":"已完成修复","latest_seq":12,"created_at":"2026-12-27T09:00:00Z","updated_at":"2026-12-27T10:00:00Z"}],"has_more":false}""",
            ),
        )
        val sessionsResp = apiClient.listSessions(host, botId = null, includeHome = true, limit = 200)
        assertEquals(1, sessionsResp.items.size)
        assertEquals("已完成修复", sessionsResp.items.first().lastMessagePreview)
        val reqUrl = server.takeRequest().requestUrl!!
        assertNull(reqUrl.queryParameter("bot_id"))
        assertEquals("true", reqUrl.queryParameter("include_home"))
        assertEquals("200", reqUrl.queryParameter("limit"))
    }
}
