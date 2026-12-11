package apk

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"os"
)

// Подпись APK схемы v2: блок подписи вставляется между данными zip и
// центральным каталогом. Схема описана в source.android.com «APK Signature
// Scheme v2»; проверяется официальным apksigner.

const (
	blockIDv2      = 0x7109871a
	algRSASHA256   = 0x0103 // RSASSA-PKCS1-v1_5 с SHA2-256
	chunkSize      = 1 << 20
	signingMagic   = "APK Sig Block 42"
	eocdSize       = 22
	eocdCDOffsetAt = 16
)

// Signer — ключ и сертификат подписи.
type Signer struct {
	Key  *rsa.PrivateKey
	Cert *x509.Certificate
}

// LoadSigner читает ключ (PKCS#8) и сертификат из PEM.
func LoadSigner(keyPath, certPath string) (*Signer, error) {
	kb, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	cb, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	kp, _ := pem.Decode(kb)
	cp, _ := pem.Decode(cb)
	if kp == nil || cp == nil {
		return nil, errors.New("apk: ключ или сертификат не в PEM")
	}
	key, err := x509.ParsePKCS8PrivateKey(kp.Bytes)
	if err != nil {
		return nil, err
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("apk: поддерживается только RSA-ключ")
	}
	cert, err := x509.ParseCertificate(cp.Bytes)
	if err != nil {
		return nil, err
	}
	return &Signer{Key: rsaKey, Cert: cert}, nil
}

// lp — значение с префиксом длины uint32 LE.
func lp(b []byte) []byte {
	out := make([]byte, 4+len(b))
	binary.LittleEndian.PutUint32(out, uint32(len(b)))
	copy(out[4:], b)
	return out
}

func u32(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

func u64(v uint64) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, v)
	return b
}

// digest — дайджест v2 по трём частям файла кусками по 1 МБ.
func digest(sections ...[]byte) []byte {
	var chunks [][]byte
	for _, s := range sections {
		for i := 0; i < len(s); i += chunkSize {
			end := i + chunkSize
			if end > len(s) {
				end = len(s)
			}
			chunks = append(chunks, s[i:end])
		}
	}
	top := &bytes.Buffer{}
	top.WriteByte(0x5a)
	top.Write(u32(uint32(len(chunks))))
	for _, c := range chunks {
		h := sha256.New()
		h.Write([]byte{0xa5})
		h.Write(u32(uint32(len(c))))
		h.Write(c)
		top.Write(h.Sum(nil))
	}
	sum := sha256.Sum256(top.Bytes())
	return sum[:]
}

// Sign вставляет блок подписи v2 в собранный Zip.
func (s *Signer) Sign(data []byte, cdOffset int) ([]byte, error) {
	eocdOffset := len(data) - eocdSize
	if eocdOffset < cdOffset || binary.LittleEndian.Uint32(data[eocdOffset:]) != 0x06054b50 {
		return nil, errors.New("apk: не найден конец центрального каталога")
	}
	contents := data[:cdOffset]
	cd := data[cdOffset:eocdOffset]
	// В EOCD смещение каталога для дайджеста указывает на начало блока
	// подписи — это и есть нынешнее cdOffset: блок встанет ровно туда.
	eocd := append([]byte(nil), data[eocdOffset:]...)

	d := digest(contents, cd, eocd)

	// Подписанные данные: дайджесты, сертификаты, доп. атрибуты (пусто).
	digests := lp(append(u32(algRSASHA256), lp(d)...))
	certs := lp(s.Cert.Raw)
	signedData := append(append(lp(digests), lp(certs)...), lp(nil)...)

	hash := sha256.Sum256(signedData)
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.Key, crypto.SHA256, hash[:])
	if err != nil {
		return nil, err
	}
	signatures := lp(append(u32(algRSASHA256), lp(sig)...))

	pub, err := x509.MarshalPKIXPublicKey(&s.Key.PublicKey)
	if err != nil {
		return nil, err
	}
	signer := append(append(lp(signedData), lp(signatures)...), lp(pub)...)
	value := lp(lp(signer)) // последовательность подписантов из одного

	pair := append(append(u64(uint64(4+len(value))), u32(blockIDv2)...), value...)
	blockSize := uint64(len(pair) + 8 + len(signingMagic))
	block := &bytes.Buffer{}
	block.Write(u64(blockSize))
	block.Write(pair)
	block.Write(u64(blockSize))
	block.WriteString(signingMagic)

	out := &bytes.Buffer{}
	out.Write(contents)
	out.Write(block.Bytes())
	out.Write(cd)
	// Каталог сдвинулся на длину блока.
	binary.LittleEndian.PutUint32(eocd[eocdCDOffsetAt:], uint32(cdOffset+block.Len()))
	out.Write(eocd)
	return out.Bytes(), nil
}
