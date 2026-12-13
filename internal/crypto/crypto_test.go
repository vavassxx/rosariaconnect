package crypto

import (
	"errors"
	"testing"
)

func TestTaggedHashDomainSeparation(t *testing.T) {
	a := TaggedHash(DomainTag(1, 1, "txid"), []byte("payload"))
	b := TaggedHash(DomainTag(3, 1, "txid"), []byte("payload"))
	c := TaggedHash(DomainTag(1, 2, "txid"), []byte("payload"))
	if a == b || a == c || b == c {
		t.Fatalf("expected distinct hashes across network_id and schema_version")
	}
}

func TestSchnorrSignAndVerify(t *testing.T) {
	priv, pub, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	msg := TaggedHash(DomainTag(3, 1, "test"), []byte("hello rosaria"))
	sig, err := Sign(priv, msg)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := Verify(pub, msg, sig); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}

	// Mutated message must fail verification.
	badMsg := msg
	badMsg[0] ^= 0xff
	if err := Verify(pub, badMsg, sig); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
}
