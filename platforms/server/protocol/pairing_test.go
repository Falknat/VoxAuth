package protocol

import (
	"strings"
	"testing"
)

func testPairing(t *testing.T) Pairing {
	k, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := EncodePublic(&k.PublicKey)
	return Pairing{
		Name: "Мой сайт", Comment: "Иван, телефон",
		URLs: []string{"https://site.ru/vauth", "http://1.2.3.4:8443/vauth"},
		Key:  pub, Token: "x7GqZ0aB3cD4eF5gH6iJ7k", PIN: true,
	}
}

func TestPairingRoundTrip(t *testing.T) {
	p := testPairing(t)
	s := p.String()
	if !strings.HasPrefix(s, PairingPrefix) {
		t.Fatalf("нет префикса: %s", s)
	}
	// ручной ввод: переносы и пробелы
	got, err := ParsePairing(" " + s[:20] + "\n " + s[20:] + " ")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != p.Name || got.Comment != p.Comment || got.Token != p.Token || !got.PIN ||
		len(got.URLs) != 2 || got.URLs[1] != p.URLs[1] || got.Key != p.Key || got.V != 1 {
		t.Fatalf("не совпало: %+v", got)
	}
}

func TestPairingTypo(t *testing.T) {
	s := testPairing(t).String()
	i := len(PairingPrefix) + 10
	c := byte('A')
	if s[i] == 'A' {
		c = 'B'
	}
	bad := s[:i] + string(c) + s[i+1:]
	if _, err := ParsePairing(bad); err == nil {
		t.Fatal("опечатка не поймана")
	}
	for _, s := range []string{"", "vauth1:", "vauth2:abc", "hello", s[:len(s)-3]} {
		if _, err := ParsePairing(s); err == nil {
			t.Fatalf("принята испорченная строка %q", s)
		}
	}
}
