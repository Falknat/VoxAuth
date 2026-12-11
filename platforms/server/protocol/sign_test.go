package protocol

import "testing"

func TestSignVerify(t *testing.T) {
	k, _ := NewKey()
	pubS, _ := EncodePublic(&k.PublicKey)
	pub, err := DecodePublic(pubS)
	if err != nil {
		t.Fatal(err)
	}
	msg := AnswerMessage(pubS, "r_1", "allow", 1765000000)
	sig, err := Sign(k, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(pub, msg, sig); err != nil {
		t.Fatal(err)
	}
	if err := Verify(pub, msg, sig+"=="); err != nil {
		t.Fatalf("дополнение «=» не принято: %v", err)
	}
	if err := Verify(pub, AnswerMessage(pubS, "r_1", "deny", 1765000000), sig); err == nil {
		t.Fatal("подпись подошла к другой кнопке")
	}
	other, _ := NewKey()
	if err := Verify(&other.PublicKey, msg, sig); err == nil {
		t.Fatal("подпись подошла к чужому ключу")
	}
	for _, bad := range []string{"", "abc", sig[:40]} {
		if err := Verify(pub, msg, bad); err == nil {
			t.Fatalf("принята подпись %q", bad)
		}
	}
}
