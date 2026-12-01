package supervisoripc

import (
	"bytes"
	"testing"
)

func TestFrameRejectsOversizeAndTruncation(t *testing.T) {
	var b bytes.Buffer
	if err := writeEnvelope(&b, Envelope{ProtocolVersion: ProtocolVersion, MessageType: Hello, IPCRequestID: "x"}, 4); err == nil {
		t.Fatal("oversized frame accepted")
	}
	if _, err := readFrame(bytes.NewReader([]byte{0, 0, 0, 4, 1}), 16); err == nil {
		t.Fatal("truncated frame accepted")
	}
}

func TestFrameRoundTrip(t *testing.T) {
	var b bytes.Buffer
	want := Envelope{ProtocolVersion: ProtocolVersion, MessageType: Hello, IPCRequestID: "00000000-0000-4000-8000-000000000001"}
	if err := writeEnvelope(&b, want, 1024); err != nil {
		t.Fatal(err)
	}
	raw, err := readFrame(&b, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"message_type":"HELLO"`)) {
		t.Fatalf("unexpected frame %s", raw)
	}
}
