package macapp

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"debug/macho"
	"encoding/asn1"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// darwinBinary собирает крошечную программу под darwin/arm64 — как её
// собрал бы человек.
func darwinBinary(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	os.WriteFile(src, []byte("package main\n\nfunc main() { println(\"hi\") }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module hi\n\ngo 1.22\n"), 0o644)
	out := filepath.Join(dir, "hi")
	cmd := exec.Command("go", "build", "-o", out, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=0")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("go build для darwin/arm64 не вышел: %v\n%s", err, msg)
	}
	bin, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

func testIcon() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.NRGBA{uint8(x * 4), uint8(y * 4), 200, 255})
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

type parsedSig struct {
	cd           []byte
	requirements []byte
	entitlements []byte
	cms          []byte
}

// parseSignature разбирает подпись независимо от signMachO и сверяет всё,
// что проверит система.
func parseSignature(t *testing.T, bin []byte) parsedSig {
	t.Helper()
	f, err := macho.NewFile(bytes.NewReader(bin))
	if err != nil {
		t.Fatalf("debug/macho не открыл подписанный файл: %v", err)
	}
	var sigOff, sigSize uint32
	for _, l := range f.Loads {
		raw := l.Raw()
		if binary.LittleEndian.Uint32(raw) == lcCodeSigature {
			sigOff, sigSize = binary.LittleEndian.Uint32(raw[8:]), binary.LittleEndian.Uint32(raw[12:])
		}
	}
	if sigOff == 0 || int(sigOff+sigSize) != len(bin) {
		t.Fatalf("подпись %d+%d, файл %d", sigOff, sigSize, len(bin))
	}
	le := f.Segment("__LINKEDIT")
	if le.Offset+le.Filesz != uint64(len(bin)) {
		t.Fatalf("__LINKEDIT кончается на %d, файл %d", le.Offset+le.Filesz, len(bin))
	}
	if le.Memsz < le.Filesz || le.Memsz%linkeditAlign != 0 {
		t.Fatalf("__LINKEDIT vmsize %d при filesize %d", le.Memsz, le.Filesz)
	}

	be := binary.BigEndian
	sb := bin[sigOff:]
	if be.Uint32(sb) != csMagicSuperBlob {
		t.Fatal("нет SuperBlob")
	}
	var p parsedSig
	count := int(be.Uint32(sb[8:]))
	for i := 0; i < count; i++ {
		slot, off := be.Uint32(sb[12+8*i:]), be.Uint32(sb[16+8*i:])
		size := be.Uint32(sb[off+4:])
		b := sb[off : off+size]
		switch slot {
		case slotCodeDirectory:
			p.cd = b
		case slotRequirements:
			p.requirements = b
		case slotEntitlements:
			p.entitlements = b
		case slotSignature:
			p.cms = b[8:]
		}
	}
	cd := p.cd
	if be.Uint32(cd) != csMagicCodeDir || be.Uint32(cd[8:]) != cdVersion {
		t.Fatal("неверный CodeDirectory")
	}
	hashOff := int(be.Uint32(cd[16:]))
	nCode := int(be.Uint32(cd[28:]))
	codeLimit := int(be.Uint32(cd[32:]))
	if codeLimit != int(sigOff) {
		t.Fatalf("codeLimit %d, подпись с %d", codeLimit, sigOff)
	}
	for i := 0; i < nCode; i++ {
		end := (i + 1) * codePageSize
		if end > codeLimit {
			end = codeLimit
		}
		h := sha256.Sum256(bin[i*codePageSize : end])
		if !bytes.Equal(h[:], cd[hashOff+i*32:hashOff+i*32+32]) {
			t.Fatalf("хеш страницы %d не сходится", i)
		}
	}
	if (codeLimit+codePageSize-1)/codePageSize != nCode {
		t.Fatalf("страниц %d при codeLimit %d", nCode, codeLimit)
	}
	h := sha256.Sum256(p.requirements)
	if !bytes.Equal(h[:], cd[hashOff-slotRequirements*32:hashOff-slotRequirements*32+32]) {
		t.Fatal("хеш требований не сходится")
	}
	return p
}

func specialSlot(cd []byte, slot int) []byte {
	hashOff := int(binary.BigEndian.Uint32(cd[16:]))
	return cd[hashOff-slot*32 : hashOff-slot*32+32]
}

func TestBuildAdhoc(t *testing.T) {
	bin := darwinBinary(t)
	b, err := Build(Config{
		App:    App{ID: "com.example.hi", Name: "Привет", Scheme: "hi", Permissions: []string{"camera"}, Version: "1.2.3", Build: "7"},
		Binary: bin,
		Icon:   testIcon(),
	})
	if err != nil {
		t.Fatal(err)
	}
	exe := b.Files[b.Exec]
	p := parseSignature(t, exe)
	cd := p.cd
	if flags := binary.BigEndian.Uint32(cd[12:]); flags != csAdhoc {
		t.Fatalf("флаги %#x", flags)
	}
	ident := string(cd[cdHeaderSize : cdHeaderSize+bytes.IndexByte(cd[cdHeaderSize:], 0)])
	if ident != "com.example.hi" {
		t.Fatalf("идентификатор %q", ident)
	}
	info := b.Files["Contents/Info.plist"]
	if h := sha256.Sum256(info); !bytes.Equal(h[:], specialSlot(cd, slotInfo)) {
		t.Fatal("хеш Info.plist не сходится")
	}
	res := b.Files["Contents/_CodeSignature/CodeResources"]
	if h := sha256.Sum256(res); !bytes.Equal(h[:], specialSlot(cd, slotResources)) {
		t.Fatal("хеш CodeResources не сходится")
	}
	icns := b.Files["Contents/Resources/AppIcon.icns"]
	if h := sha256.Sum256(icns); !strings.Contains(string(res), b64(h[:])) {
		t.Fatal("иконки нет в печати ресурсов")
	}
	if strings.Contains(string(res), "Info.plist</key>") || strings.Contains(string(res), "MacOS/") {
		t.Fatal("в печати ресурсов лишнее")
	}
	for _, want := range []string{"<string>com.example.hi</string>", "<string>hi</string>", "NSCameraUsageDescription", "<string>1.2.3</string>", "<string>7</string>"} {
		if !strings.Contains(string(info), want) {
			t.Errorf("в Info.plist нет %s", want)
		}
	}
	if p.entitlements != nil {
		t.Fatal("ad-hoc без runtime не должен нести entitlements")
	}

	dir := t.TempDir()
	if err := b.WriteZip(filepath.Join(dir, "app.zip")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.WriteDir(dir); err != nil {
		t.Fatal(err)
	}
}

func b64(b []byte) string {
	var buf bytes.Buffer
	plistValue(&buf, b, 0)
	s := buf.String()
	return strings.TrimSpace(s[strings.Index(s, "\n")+1 : strings.LastIndex(s, "\n</data>")])
}

// Подпись поверх подписи — тот же результат: старая отрезается целиком.
func TestResign(t *testing.T) {
	bin := darwinBinary(t)
	p := signParams{identifier: "a.b", infoPlist: []byte("i"), codeResources: []byte("r")}
	once, err := signMachO(bin, p)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := signMachO(once, p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(once, twice) {
		t.Fatal("повторная подпись даёт другой файл")
	}
}

func selfSigned(t *testing.T) *Identity {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: "Developer ID Application: Test (TEAM123456)", OrganizationalUnit: []string{"TEAM123456"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &Identity{Cert: cert, Key: key}
}

func TestBuildIdentity(t *testing.T) {
	bin := darwinBinary(t)
	id := selfSigned(t)
	b, err := Build(Config{
		App:    App{ID: "com.example.hi", Name: "Hi", Permissions: []string{"microphone"}},
		Binary: bin,
		Sign:   Signing{Identity: id, Timestamp: "none"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := parseSignature(t, b.Files[b.Exec])
	cd := p.cd
	if flags := binary.BigEndian.Uint32(cd[12:]); flags != csRuntime {
		t.Fatalf("флаги %#x, ждали hardened runtime", flags)
	}
	teamOff := int(binary.BigEndian.Uint32(cd[48:]))
	if team := string(cd[teamOff : teamOff+10]); team != "TEAM123456" {
		t.Fatalf("команда %q", team)
	}
	if p.entitlements == nil || !bytes.Contains(p.entitlements, []byte("com.apple.security.device.audio-input")) {
		t.Fatal("нет entitlements микрофона")
	}
	if h := sha256.Sum256(p.entitlements); !bytes.Equal(h[:], specialSlot(cd, slotEntitlements)) {
		t.Fatal("хеш entitlements не сходится")
	}
	verifyCMS(t, p.cms, cd, id)
}

// verifyCMS проверяет CMS так, как её проверит система: дайджест
// CodeDirectory в атрибутах и подпись атрибутов ключом сертификата.
func verifyCMS(t *testing.T, cms, cd []byte, id *Identity) {
	t.Helper()
	var ci struct {
		Type    asn1.ObjectIdentifier
		Content asn1.RawValue `asn1:"explicit,tag:0"`
	}
	if _, err := asn1.Unmarshal(cms, &ci); err != nil || !ci.Type.Equal(oidSignedData) {
		t.Fatalf("ContentInfo: %v", err)
	}
	var sd struct {
		Version      int
		Digests      asn1.RawValue
		Encap        asn1.RawValue
		Certificates asn1.RawValue   `asn1:"tag:0"`
		Signers      []asn1.RawValue `asn1:"set"`
	}
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &sd); err != nil {
		t.Fatalf("SignedData: %v", err)
	}
	if len(sd.Signers) != 1 {
		t.Fatalf("подписантов %d", len(sd.Signers))
	}
	var si struct {
		Version   int
		SID       asn1.RawValue
		Digest    asn1.RawValue
		Attrs     asn1.RawValue `asn1:"tag:0"`
		SigAlg    asn1.RawValue
		Signature []byte
	}
	if _, err := asn1.Unmarshal(sd.Signers[0].FullBytes, &si); err != nil {
		t.Fatalf("SignerInfo: %v", err)
	}
	signed := append([]byte{0x31}, si.Attrs.FullBytes[1:]...)
	digest := sha256.Sum256(signed)
	if err := rsa.VerifyPKCS1v15(id.Cert.PublicKey.(*rsa.PublicKey), crypto.SHA256, digest[:], si.Signature); err != nil {
		t.Fatalf("подпись атрибутов не сходится: %v", err)
	}
	want := sha256.Sum256(cd)
	if !bytes.Contains(si.Attrs.Bytes, want[:]) {
		t.Fatal("в атрибутах нет хеша CodeDirectory")
	}
	if !bytes.Contains(si.Attrs.Bytes, derOID(oidCDHashes2)) || !bytes.Contains(si.Attrs.Bytes, derOID(oidCDHashes)) {
		t.Fatal("нет атрибутов cdhash Apple")
	}
}

func TestICNS(t *testing.T) {
	icns, err := ICNS(testIcon())
	if err != nil {
		t.Fatal(err)
	}
	if string(icns[:4]) != "icns" || int(binary.BigEndian.Uint32(icns[4:])) != len(icns) {
		t.Fatal("неверный заголовок icns")
	}
	seen := 0
	for off := 8; off < len(icns); {
		size := int(binary.BigEndian.Uint32(icns[off+4:]))
		if _, err := png.Decode(bytes.NewReader(icns[off+8 : off+size])); err != nil {
			t.Fatalf("%s: %v", icns[off:off+4], err)
		}
		off += size
		seen++
	}
	if seen != len(icnsTypes) {
		t.Fatalf("картинок %d", seen)
	}
}
