package main

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWalletCLIInitRestoreAndAddress(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "rosaria-wallet")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build rosaria-wallet: %v\n%s", err, string(out))
	}

	w1 := filepath.Join(tmp, "w1.json")
	out1, err := exec.Command(bin, "init", "--wallet", w1, "--pass", "secret123").CombinedOutput()
	if err != nil {
		t.Fatalf("init: %v\n%s", err, string(out1))
	}
	var res1 map[string]any
	if err := json.Unmarshal(out1, &res1); err != nil {
		t.Fatalf("json init: %v", err)
	}

	w2 := filepath.Join(tmp, "w2.json")
	out2, err := exec.Command(bin, "restore", "--wallet", w2, "--seed", res1["seed"].(string), "--pass", "newpass").CombinedOutput()
	if err != nil {
		t.Fatalf("restore: %v\n%s", err, string(out2))
	}
	var res2 map[string]any
	if err := json.Unmarshal(out2, &res2); err != nil {
		t.Fatalf("json restore: %v", err)
	}
	if res1["address"] != res2["address"] {
		t.Fatalf("restored address mismatch: %v != %v", res1["address"], res2["address"])
	}

	outSig, err := exec.Command(bin, "sign", "--wallet", w1, "--pass", "secret123", "--challenge", "test-login-123").CombinedOutput()
	if err != nil {
		t.Fatalf("sign: %v\n%s", err, string(outSig))
	}
	var sigRes map[string]string
	if err := json.Unmarshal(outSig, &sigRes); err != nil || sigRes["pubkey"] != res1["address"] || len(sigRes["signature"]) != 128 {
		t.Fatalf("unexpected sign response: %s (err=%v)", string(outSig), err)
	}
}
