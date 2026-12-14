package messenger

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

func FuzzEnvelopeDecrypt(f *testing.F) {
	priv, pub, _ := crypto.GenerateKey()
	env, _ := EncryptEnvelope(priv, pub, MsgKindText, [32]byte{}, []byte("seed"), time.Hour)
	b, _ := json.Marshal(env)
	f.Add(b)
	f.Add([]byte(`{"ciphertext":"bad"}`))

	f.Fuzz(func(_ *testing.T, data []byte) {
		var e Envelope
		if err := json.Unmarshal(data, &e); err == nil {
			_, _, _, _, _ = DecryptEnvelope(priv, e)
		}
	})
}
