package cryptoutil

import (
	"encoding/hex"
	"testing"
)

func TestRandomHelpers(t *testing.T) {
	if got := RandomBytes(0); got != nil {
		t.Fatalf("RandomBytes(0) = %v, want nil", got)
	}
	if got := RandomBytes(-5); got != nil {
		t.Fatalf("RandomBytes(-5) = %v, want nil", got)
	}
	if got := RandomBytes(16); len(got) != 16 {
		t.Fatalf("len(RandomBytes(16)) = %d, want 16", len(got))
	}

	h1 := RandomHex(16)
	h2 := RandomHex(16)
	if len(h1) != 32 || len(h2) != 32 {
		t.Fatalf("unexpected RandomHex lengths: %d, %d", len(h1), len(h2))
	}
	if h1 == h2 {
		t.Fatal("RandomHex produced identical values")
	}

	b1 := RandomBase64URL(32)
	b2 := RandomBase64URL(32)
	if len(b1) != 43 || len(b2) != 43 {
		t.Fatalf("unexpected RandomBase64URL lengths: %d, %d", len(b1), len(b2))
	}
	if b1 == b2 {
		t.Fatal("RandomBase64URL produced identical values")
	}
}

func TestHashesAndHMAC(t *testing.T) {
	const wantSHA256 = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got := SHA256Hex("hello"); got != wantSHA256 {
		t.Fatalf("SHA256Hex = %q, want %q", got, wantSHA256)
	}
	const wantSHA256Upper = "2CF24DBA5FB0A30E26E83B2AC5B9E29E1B161E5C1FA7425E73043362938B9824"
	if got := SHA256UpperHex("hello"); got != wantSHA256Upper {
		t.Fatalf("SHA256UpperHex = %q, want %q", got, wantSHA256Upper)
	}
	const wantMD5Upper = "5D41402ABC4B2A76B9719D911017C592"
	if got := MD5UpperHex("hello"); got != wantMD5Upper {
		t.Fatalf("MD5UpperHex = %q, want %q", got, wantMD5Upper)
	}

	// RFC 4231 test vector #2 ("Jefe" / "what do ya want for nothing?")
	mac := HMACSHA256([]byte("Jefe"), []byte("what do ya want for nothing?"))
	const wantHMAC = "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"
	if got := hex.EncodeToString(mac); got != wantHMAC {
		t.Fatalf("HMACSHA256 = %q, want %q", got, wantHMAC)
	}
}
