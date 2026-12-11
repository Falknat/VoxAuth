package qr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ёмкость в байтах данных (codewords) из стандарта: ловит опечатку в таблицах блоков.
func TestCapacity(t *testing.T) {
	want := map[[2]int]int{
		{1, int(L)}: 19, {1, int(M)}: 16, {1, int(Q)}: 13, {1, int(H)}: 9,
		{10, int(M)}: 216, {20, int(M)}: 669, {40, int(L)}: 2956,
		{40, int(M)}: 2334, {40, int(Q)}: 1666, {40, int(H)}: 1276,
	}
	for k, w := range want {
		if got := dataCodewords(k[0], Level(k[1])); got != w {
			t.Errorf("версия %d уровень %d: %d, ждём %d", k[0], k[1], got, w)
		}
	}
	// у каждой версии и уровня блоки делятся без остатка в пределах одного байта
	for lvl := L; lvl <= H; lvl++ {
		for v := 1; v <= 40; v++ {
			if dataCodewords(v, lvl) < numBlocks[lvl][v] {
				t.Errorf("версия %d уровень %d: блоков больше, чем данных", v, lvl)
			}
		}
	}
}

// QR_SAMPLES=dir — записать образцы PNG для проверки внешним декодером.
func TestSamples(t *testing.T) {
	dir := os.Getenv("QR_SAMPLES")
	if dir == "" {
		t.Skip("QR_SAMPLES не задан")
	}
	samples := map[string]string{
		"short":  "vauth",
		"ver7":   strings.Repeat("Привет-", 12),
		"medium": "vauth1:" + strings.Repeat("AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_", 11),
		"long":   strings.Repeat("0123456789abcdef", 100),
	}
	for name, s := range samples {
		c, err := Encode([]byte(s), M)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), c.PNG(4), 0o644); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, name+".txt"), []byte(s), 0o644)
		t.Logf("%s: версия %d", name, c.Version)
	}
}
