package apk

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testKeystore(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPem := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	certPem := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	os.WriteFile(filepath.Join(dir, "release.key.pem"), keyPem, 0o600)
	os.WriteFile(filepath.Join(dir, "release.cert.pem"), certPem, 0o600)
	return dir
}

func testApp() App {
	return App{
		ID: "app.test.android", Name: "Тест", Site: "https://example.com", Scheme: "test",
		Links: []string{"example.com"}, Version: "0.0.3", VersionCode: 3, Color: "#0d0d12",
		Permissions: []string{"microphone", "notifications", "background", "install", "android.permission.BLUETOOTH_CONNECT"},
		Cleartext:   []string{"10.0.2.2"},
	}
}

func TestBuildAAB(t *testing.T) {
	out := filepath.Join(t.TempDir(), "app.apk")
	err := Build(Config{
		App: testApp(), Icon: defaultNotifyIcon(), Script: []byte("1"), Splash: []byte("<meta name=\"theme-color\" content=\"#fff6e4\">"),
		KeystoreDir: testKeystore(t), Out: out, Format: "both",
	})
	if err != nil {
		t.Fatal(err)
	}
	aab := filepath.Join(filepath.Dir(out), "app.aab")
	b, err := os.ReadFile(aab)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"BundleConfig.pb": false, "base/manifest/AndroidManifest.xml": false,
		"base/resources.pb": false, "base/dex/classes.dex": false,
		"base/assets/vwv/app.js": false, "META-INF/MANIFEST.MF": false, "META-INF/CERT.RSA": false,
	}
	var manifest []byte
	for _, f := range zr.File {
		if _, ok := want[f.Name]; ok {
			want[f.Name] = true
		}
		if f.Name == "base/manifest/AndroidManifest.xml" {
			r, _ := f.Open()
			manifest, _ = io.ReadAll(r)
			r.Close()
		}
	}
	for name, ok := range want {
		if !ok {
			t.Errorf("нет %s", name)
		}
	}
	if !bytes.Contains(manifest, []byte("app.test.android")) {
		t.Fatal("в манифесте бандла нет пакета")
	}
}

func TestBuildApk(t *testing.T) {
	out := filepath.Join(t.TempDir(), "app.apk")
	err := Build(Config{App: testApp(), Icon: defaultNotifyIcon(), Script: []byte("1"), KeystoreDir: testKeystore(t), Out: out})
	if err != nil {
		t.Fatal(err)
	}
	signed, _ := os.ReadFile(out)

	// Подпись не ломает zip: смещение каталога в EOCD указывает на него.
	zr, err := zip.NewReader(bytes.NewReader(signed), int64(len(signed)))
	if err != nil {
		t.Fatalf("zip не читается после подписи: %v", err)
	}
	want := map[string]bool{
		"AndroidManifest.xml": false, "classes.dex": false, "resources.arsc": false,
		iconPath: false, iconFgPath: false, notifyPath: false, networkPath: false, "assets/vwv/app.js": false,
	}
	for _, f := range zr.File {
		if _, ok := want[f.Name]; ok {
			want[f.Name] = true
		}
	}
	for name, ok := range want {
		if !ok {
			t.Errorf("нет %s", name)
		}
	}

	eocd := signed[len(signed)-eocdSize:]
	cdOff := int(binary.LittleEndian.Uint32(eocd[eocdCDOffsetAt:]))
	if magic := string(signed[cdOff-len(signingMagic) : cdOff]); magic != signingMagic {
		t.Errorf("перед каталогом нет блока подписи: %q", magic)
	}

	// APK_OUT — копия для проверки инструментами SDK (aapt2, apksigner).
	if keep := os.Getenv("APK_OUT"); keep != "" {
		os.WriteFile(keep, signed, 0o644)
	}
}

func TestPermissions(t *testing.T) {
	perms, features := testApp().permissions()
	has := func(list []string, v string) bool {
		for _, x := range list {
			if x == v {
				return true
			}
		}
		return false
	}
	for _, p := range []string{"android.permission.INTERNET", "android.permission.RECORD_AUDIO", "android.permission.POST_NOTIFICATIONS",
		"android.permission.FOREGROUND_SERVICE_SPECIAL_USE", "android.permission.REQUEST_INSTALL_PACKAGES", "android.permission.BLUETOOTH_CONNECT"} {
		if !has(perms, p) {
			t.Errorf("нет разрешения %s", p)
		}
	}
	if !has(features, "android.hardware.microphone") {
		t.Error("нет оборудования android.hardware.microphone")
	}
}

// zipFiles — имена и содержимое записей архива.
func zipFiles(t *testing.T, path string) map[string][]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		r, _ := f.Open()
		out[f.Name], _ = io.ReadAll(r)
		r.Close()
	}
	return out
}

// Строки в AXML — UTF-16LE.
func utf16le(s string) []byte {
	out := make([]byte, 0, len(s)*2)
	for _, r := range s {
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

func TestBuildNativeVpn(t *testing.T) {
	a := testApp()
	a.Native = "libapp.so"
	a.Permissions = append(a.Permissions, "vpn", "apps")
	out := filepath.Join(t.TempDir(), "app.apk")
	bin := []byte("\x7fELF программа")
	err := Build(Config{
		App: a, Icon: defaultNotifyIcon(), KeystoreDir: testKeystore(t), Out: out, Format: "both",
		Libs: map[string][]byte{"arm64-v8a/libapp.so": bin},
	})
	if err != nil {
		t.Fatal(err)
	}
	files := zipFiles(t, out)
	if !bytes.Equal(files["lib/arm64-v8a/libapp.so"], bin) {
		t.Fatal("в APK нет lib/arm64-v8a/libapp.so")
	}
	manifest := files["AndroidManifest.xml"]
	for _, s := range []string{"vwv.Vpn", "android.permission.BIND_VPN_SERVICE", "android.net.VpnService", "extractNativeLibs",
		"vwv.native", "libapp.so", "android.permission.QUERY_ALL_PACKAGES"} {
		if !bytes.Contains(manifest, utf16le(s)) {
			t.Errorf("в манифесте нет %s", s)
		}
	}
	aab := zipFiles(t, filepath.Join(filepath.Dir(out), "app.aab"))
	if _, ok := aab["base/lib/arm64-v8a/libapp.so"]; !ok {
		t.Error("в AAB нет base/lib/arm64-v8a/libapp.so")
	}
	if !bytes.Equal(aab["BundleConfig.pb"], bundleConfig(true)) {
		t.Error("в AAB нет запрета держать .so несжатыми")
	}
}

// Без native и vpn манифест прежний: приложения без них не меняются.
func TestBuildPlainHasNoNative(t *testing.T) {
	out := filepath.Join(t.TempDir(), "app.apk")
	if err := Build(Config{App: testApp(), Icon: defaultNotifyIcon(), KeystoreDir: testKeystore(t), Out: out}); err != nil {
		t.Fatal(err)
	}
	manifest := zipFiles(t, out)["AndroidManifest.xml"]
	for _, s := range []string{"vwv.Vpn", "extractNativeLibs", "vwv.native"} {
		if bytes.Contains(manifest, utf16le(s)) {
			t.Errorf("в манифесте лишнее %s", s)
		}
	}
}

func TestLibEntries(t *testing.T) {
	bad := []struct {
		libs   map[string][]byte
		native string
	}{
		{map[string][]byte{"arm64-v8a/app": {1}}, ""},
		{map[string][]byte{"mips/libapp.so": {1}}, ""},
		{map[string][]byte{"libapp.so": {1}}, ""},
		{map[string][]byte{"arm64-v8a/x/libapp.so": {1}}, ""},
		{map[string][]byte{"arm64-v8a/libapp.so": {}}, ""},
		{map[string][]byte{"arm64-v8a/libapp.so": {1}}, "libother.so"},
		{nil, "app"},
	}
	for _, c := range bad {
		if _, err := libEntries(c.libs, c.native); err == nil {
			t.Errorf("libEntries(%v, %q) — ждали ошибку", c.libs, c.native)
		}
	}
	got, err := libEntries(map[string][]byte{"x86_64/libapp.so": {2}, "arm64-v8a/libapp.so": {1}}, "libapp.so")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "lib/arm64-v8a/libapp.so" || got[1].Name != "lib/x86_64/libapp.so" {
		t.Fatalf("порядок или пути: %+v", got)
	}
}

func TestAttrsSortedByResID(t *testing.T) {
	got := sortedAttrs([]Attr{
		{Name: "roundIcon", ResID: 0x0101052c},
		{Name: "package"},
		{Name: "theme", ResID: 0x01010000},
		{Name: "label", ResID: 0x01010001},
	})
	want := []string{"theme", "label", "roundIcon", "package"}
	for i, a := range got {
		if a.Name != want[i] {
			t.Fatalf("позиция %d: %s, ожидали %s", i, a.Name, want[i])
		}
	}
}
