package apk

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"sort"
)

// Подпись JAR, которую Play принимает у Android App Bundle. Ключ тот же,
// что и у APK: release.key.pem и release.cert.pem.

func jarSign(files []Entry, signer *Signer) ([]Entry, error) {
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	main := "Manifest-Version: 1.0\r\nCreated-By: vwebview\r\n\r\n"
	var sections []string
	for _, f := range files {
		sum := sha256.Sum256(f.Data)
		sections = append(sections, jarSection(f.Name, sum[:]))
	}
	mf := []byte(main + join(sections))
	mainSum := sha256.Sum256([]byte(main))
	mfSum := sha256.Sum256(mf)

	sf := "Signature-Version: 1.0\r\nCreated-By: vwebview\r\n" +
		"SHA-256-Digest-Manifest: " + b64(mfSum[:]) + "\r\n" +
		"SHA-256-Digest-Manifest-Main-Attributes: " + b64(mainSum[:]) + "\r\n\r\n"
	var sfSec []string
	for _, sec := range sections {
		sum := sha256.Sum256([]byte(sec))
		name := secName(sec)
		sfSec = append(sfSec, jarSection(name, sum[:]))
	}
	sfBytes := []byte(sf + join(sfSec))
	rsaBlock, err := pkcs7Sign(signer.Key, signer.Cert, sfBytes)
	if err != nil {
		return nil, err
	}
	return []Entry{
		{Name: "META-INF/MANIFEST.MF", Data: mf},
		{Name: "META-INF/CERT.SF", Data: sfBytes},
		{Name: "META-INF/CERT.RSA", Data: rsaBlock},
	}, nil
}

func join(ss []string) string {
	b := ""
	for _, s := range ss {
		b += s
	}
	return b
}

func secName(sec string) string {
	const p = "Name: "
	rest := sec[len(p):]
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\r' {
			return rest[:i]
		}
	}
	return rest
}

func jarSection(name string, sum []byte) string {
	return wrap72("Name: "+name) + wrap72("SHA-256-Digest: "+b64(sum)) + "\r\n"
}

func wrap72(line string) string {
	if len(line) <= 72 {
		return line + "\r\n"
	}
	var b bytes.Buffer
	b.WriteString(line[:72])
	b.WriteString("\r\n")
	rest := line[72:]
	for len(rest) > 0 {
		n := 71
		if n > len(rest) {
			n = len(rest)
		}
		b.WriteByte(' ')
		b.WriteString(rest[:n])
		b.WriteString("\r\n")
		rest = rest[n:]
	}
	return b.String()
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func pkcs7Sign(key *rsa.PrivateKey, cert *x509.Certificate, content []byte) ([]byte, error) {
	digest := sha256.Sum256(content)
	attrs := authAttrs(digest[:])
	sum := sha256.Sum256(attrs)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return nil, err
	}
	signed := derSeq(
		derIntBytes([]byte{1}),
		derSet(algSHA256()),
		derSeq(derOID(oidData)),
		derCtx(0, cert.Raw),
		derSet(derSeq(
			derIntBytes([]byte{1}),
			derSeq(cert.RawIssuer, derIntBytes(cert.SerialNumber.Bytes())),
			algSHA256(),
			derCtx(0, derBody(attrs)),
			algSHA256RSA(),
			derOctet(sig),
		)),
	)
	return derSeq(derOID(oidSignedData), derCtx(0, signed)), nil
}

func authAttrs(digest []byte) []byte {
	ct := derSeq(derOID(oidContentType), derSet(derOID(oidData)))
	md := derSeq(derOID(oidMsgDigest), derSet(derOctet(digest)))
	if bytes.Compare(ct, md) > 0 {
		ct, md = md, ct
	}
	return derSet(ct, md)
}

var (
	oidData        = []byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x07, 0x01}
	oidSignedData  = []byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x07, 0x02}
	oidSHA256      = []byte{0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x02, 0x01}
	oidSHA256RSA   = []byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x01, 0x0b}
	oidContentType = []byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x09, 0x03}
	oidMsgDigest   = []byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x09, 0x04}
)

func algSHA256() []byte    { return derSeq(derOID(oidSHA256), []byte{0x05, 0x00}) }
func algSHA256RSA() []byte { return derSeq(derOID(oidSHA256RSA), []byte{0x05, 0x00}) }

func derBody(encoded []byte) []byte {
	i := 1
	if encoded[i] < 128 {
		return encoded[i+1:]
	}
	n := int(encoded[i] & 0x7f)
	return encoded[i+1+n:]
}

func derOID(b []byte) []byte        { return derTag(0x06, b) }
func derOctet(b []byte) []byte      { return derTag(0x04, b) }
func derSeq(parts ...[]byte) []byte { return derTag(0x30, cat(parts...)) }
func derSet(parts ...[]byte) []byte { return derTag(0x31, cat(parts...)) }
func derCtx(n int, content []byte) []byte {
	return derTag(0xA0|byte(n), content)
}

// implicit заменяет тег SET (0x31) на контекстный [0], сохраняя длину и тело.
func implicit(n int, body []byte) []byte {
	return derTag(0xA0|byte(n), body)
}

func derIntBytes(b []byte) []byte {
	if len(b) == 0 {
		b = []byte{0}
	}
	if b[0]&0x80 != 0 {
		b = append([]byte{0}, b...)
	}
	return derTag(0x02, b)
}

func derTag(tag byte, content []byte) []byte {
	return append(append([]byte{tag}, derLen(len(content))...), content...)
}

func derLen(n int) []byte {
	if n < 128 {
		return []byte{byte(n)}
	}
	var b []byte
	for x := n; x > 0; x >>= 8 {
		b = append([]byte{byte(x)}, b...)
	}
	return append([]byte{0x80 | byte(len(b))}, b...)
}

func cat(parts ...[]byte) []byte {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	out := make([]byte, 0, n)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
