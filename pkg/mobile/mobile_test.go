package mobile

import "testing"

func TestMobileFacadeRoundTrip(t *testing.T) {
	seed, err := NewSeed()
	if err != nil {
		t.Fatalf("NewSeed: %v", err)
	}
	bk, err := CreateEncryptedWallet(seed, "android-pass", 3)
	if err != nil {
		t.Fatalf("CreateEncryptedWallet: %v", err)
	}
	addr, err := PrimaryAddress(bk, "android-pass")
	if err != nil {
		t.Fatalf("PrimaryAddress: %v", err)
	}
	if err := ValidateAddress(addr); err != nil {
		t.Fatalf("ValidateAddress: %v", err)
	}
	sum, err := SummaryJSON(bk, "android-pass")
	if err != nil || len(sum) == 0 {
		t.Fatalf("SummaryJSON: %v", err)
	}
}
