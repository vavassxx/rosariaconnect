package main

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/types"
)

func runCLI(t *testing.T, bin string, args ...string) map[string]any {
	t.Helper()
	cmd := exec.Command(bin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rosariad %v failed (%v):\n%s", args, err, string(out))
	}
	var res map[string]any
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("invalid json from rosariad %v: %v\n%s", args, err, string(out))
	}
	return res
}

func TestTwoIndependentProcessesIdenticalState(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "rosariad")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build rosariad: %v\n%s", err, string(out))
	}

	dbA := filepath.Join(tmp, "nodeA.db")
	dbB := filepath.Join(tmp, "nodeB.db")

	// Generate keys for Alice and Bob.
	alice := runCLI(t, bin, "keygen")
	bob := runCLI(t, bin, "keygen")
	alicePriv := alice["priv"].(string)
	alicePub := alice["pub"].(string)
	bobPriv := bob["priv"].(string)
	bobPub := bob["pub"].(string)

	// Block 1: Node A mines coinbase to Alice; Node B applies the canonical block.
	b1 := runCLI(t, bin, "mine", "--db", dbA, "--pub", alicePub)
	runCLI(t, bin, "apply-block", "--db", dbB, "--block", b1["block_hex"].(string))

	// Alice sends 20 RSRIA to Bob with 1 RSRIA fee; Node A mines block 2, Node B applies it.
	tx1 := runCLI(t, bin, "send", "--db", dbA,
		"--priv", alicePriv,
		"--to", bobPub,
		"--amount", strconv.FormatUint(20*types.Coin, 10),
		"--fee", strconv.FormatUint(1*types.Coin, 10),
	)
	b2 := runCLI(t, bin, "mine", "--db", dbA, "--pub", alicePub, "--txs", tx1["tx_hex"].(string))
	runCLI(t, bin, "apply-block", "--db", dbB, "--block", b2["block_hex"].(string))

	// Bob burns 5 RSRIA with 0.5 RSRIA fee; Node A mines block 3, Node B applies it.
	tx2 := runCLI(t, bin, "send", "--db", dbA,
		"--priv", bobPriv,
		"--burn",
		"--amount", strconv.FormatUint(5*types.Coin, 10),
		"--fee", strconv.FormatUint(types.Coin/2, 10),
	)
	b3 := runCLI(t, bin, "mine", "--db", dbA, "--pub", alicePub, "--txs", tx2["tx_hex"].(string))
	runCLI(t, bin, "apply-block", "--db", dbB, "--block", b3["block_hex"].(string))

	// Both independent processes must report identical tip, utxo_count, state_hash, and balances.
	statusA := runCLI(t, bin, "status", "--db", dbA)
	statusB := runCLI(t, bin, "status", "--db", dbB)

	for _, field := range []string{"tip_height", "tip_hash", "utxo_count", "state_hash"} {
		if statusA[field] != statusB[field] {
			t.Fatalf("status mismatch on %s: nodeA=%v nodeB=%v", field, statusA[field], statusB[field])
		}
	}
	if statusA["tip_height"].(float64) != 3 {
		t.Fatalf("expected tip_height 3, got %v", statusA["tip_height"])
	}

	balBobA := runCLI(t, bin, "balance", "--db", dbA, "--pub", bobPub)
	balBobB := runCLI(t, bin, "balance", "--db", dbB, "--pub", bobPub)
	if balBobA["balance"] != balBobB["balance"] || uint64(balBobA["balance"].(float64)) != 14*types.Coin+types.Coin/2 {
		t.Fatalf("bob balance mismatch: A=%v B=%v", balBobA["balance"], balBobB["balance"])
	}
}
