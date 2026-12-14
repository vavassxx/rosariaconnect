package p2p

import (
	"bytes"
	"testing"
)

func FuzzReadFrameAndDecodeBatch(f *testing.F) {
	var buf bytes.Buffer
	_ = writeFrame(&buf, msgStatus, make([]byte, 72))
	f.Add(buf.Bytes())
	f.Add([]byte{0x00, 0x00, 0x00, 0x05, 0x01, 0x02, 0x03, 0x04, 0x05})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff})

	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _, _ = readFrame(bytes.NewReader(data))
		_, _ = decodeBlocksBatch(data)
		_, _, _, _ = decodeStatus(data)
	})
}
