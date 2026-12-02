package proto

import (
	"bytes"
	"testing"
)

func TestBindRoundTrip(t *testing.T) {
	in := Bind{Server: "wss://relay.example.com/ws", Token: "tok en&=", ID: "123456789", Name: "家里电脑", Key: bytes.Repeat([]byte{0xfb}, 32)}
	out, err := ParseBind(in.URL())
	if err != nil {
		t.Fatal(err)
	}
	if out.Server != in.Server || out.Token != in.Token || out.ID != in.ID || out.Name != in.Name || !bytes.Equal(out.Key, in.Key) {
		t.Fatalf("round trip mismatch: %+v", out)
	}
	if _, err := ParseBind("https://example.com"); err == nil {
		t.Fatal("expected error")
	}
}
