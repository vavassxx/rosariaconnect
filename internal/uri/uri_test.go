package uri

import (
	"encoding/hex"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

func TestParseAndBuildRosariaURIs(t *testing.T) {
	_, pub, _ := crypto.GenerateKey()
	pubHex := hex.EncodeToString(pub[:])

	connRaw := "rosaria://connect?name=EchoBot&rpc=http://192.168.1.10:19778&scope=sign"
	cReq, err := Parse(connRaw)
	if err != nil {
		t.Fatalf("Parse connect: %v", err)
	}
	if cReq.Action != ActionConnect || cReq.Name != "EchoBot" || cReq.Scope != "sign" {
		t.Fatalf("unexpected connect req: %+v", cReq)
	}
	if _, err := Parse(cReq.Build()); err != nil {
		t.Fatalf("roundtrip connect: %v", err)
	}

	payRaw := "rosaria://pay?to=" + pubHex + "&amount=12.5&fee=1500&memo=coffee"
	pReq, err := Parse(payRaw)
	if err != nil {
		t.Fatalf("Parse pay: %v", err)
	}
	if pReq.Action != ActionPay || pReq.To != pubHex || pReq.Amount != "12.5" || pReq.Fee != 1500 || pReq.Memo != "coffee" {
		t.Fatalf("unexpected pay req: %+v", pReq)
	}

	chatRaw := "rosaria://chat?to=" + pubHex + "&text=hello"
	chReq, err := Parse(chatRaw)
	if err != nil {
		t.Fatalf("Parse chat: %v", err)
	}
	if chReq.Action != ActionChat || chReq.Text != "hello" {
		t.Fatalf("unexpected chat req: %+v", chReq)
	}

	signRaw := "rosaria://sign?challenge=login-nonce-42&callback=https://svc.example/cb"
	sReq, err := Parse(signRaw)
	if err != nil {
		t.Fatalf("Parse sign: %v", err)
	}
	if sReq.Action != ActionSign || sReq.Challenge != "login-nonce-42" {
		t.Fatalf("unexpected sign req: %+v", sReq)
	}

	if _, err := Parse("https://example.com"); err == nil {
		t.Fatalf("expected non-rosaria scheme to fail")
	}
	if _, err := Parse("rosaria://pay?to=badkey"); err == nil {
		t.Fatalf("expected bad pubkey to fail")
	}
}
