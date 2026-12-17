package pairing_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/LunaY77/ello/server/pkg/pairing"
)

func TestPairingURIRoundTripAndSignatureVerification(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	fp, err := pairing.ComputePublicKeyFingerprint(pub)
	if err != nil {
		t.Fatalf("ComputePublicKeyFingerprint: %v", err)
	}

	code := pairing.B64URLEncodeNoPad([]byte("0123456789abcdef"))
	challenge := pairing.B64URLEncodeNoPad([]byte("fedcba9876543210"))
	uri, err := pairing.FormatURI("http://100.84.12.9:18421", code, fp, "execution_node", 2000000000, "relay")
	if err != nil {
		t.Fatalf("FormatURI: %v", err)
	}
	parsed, err := pairing.ParseURI(uri)
	if err != nil {
		t.Fatalf("ParseURI: %v", err)
	}
	if parsed.Role != "execution_node" || parsed.TransportHint != "relay" || parsed.Fingerprint != fp {
		t.Fatalf("unexpected parsed URI: %+v", parsed)
	}

	sig := pairing.SignExchange(priv, challenge, "srv_1", "dev_1", pairing.ComputeCodeHash(code))
	if !pairing.VerifyExchangeSignature(pairing.B64URLEncodeNoPad(pub), fp, challenge, "srv_1", "dev_1", pairing.ComputeCodeHash(code), sig) {
		t.Fatal("VerifyExchangeSignature rejected valid signature")
	}
	if pairing.VerifyExchangeSignature(pairing.B64URLEncodeNoPad(pub), "AAAAAAAAAAA", challenge, "srv_1", "dev_1", pairing.ComputeCodeHash(code), sig) {
		t.Fatal("VerifyExchangeSignature accepted wrong fingerprint")
	}

	publicHTTP := "ello://pair?v=1&e=" + pairing.B64URLEncodeNoPad([]byte("http://8.8.8.8:18421")) + "&c=" + code + "&fp=" + fp + "&r=u&x=2000000000"
	if _, err := pairing.ParseURI(publicHTTP); err == nil {
		t.Fatal("expected ParseURI to reject public cleartext HTTP endpoint")
	}
}
