package macapp

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// Подпись сертификатом — CMS SignedData без содержимого: подписан хеш
// CodeDirectory, к нему атрибуты Apple со списком cdhash и метка времени
// (нотаризация без неё не примет).

var (
	oidData          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidSignedData    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidContentType   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 3}
	oidMessageDigest = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 4}
	oidSigningTime   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 5}
	oidTimeStamp     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 2, 14}
	oidSHA256        = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidRSA           = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
	oidECDSASHA256   = asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}
	oidCDHashes      = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 9, 1}
	oidCDHashes2     = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 9, 2}
)

// DefaultTimestampURL — служба меток времени Apple.
const DefaultTimestampURL = "http://timestamp.apple.com/ts01"

// Identity — сертификат «Developer ID Application» с ключом.
type Identity struct {
	Cert  *x509.Certificate
	Chain []*x509.Certificate // промежуточные и корневой, без самого Cert
	Key   crypto.Signer
}

// TeamID — команда разработчика: поле OU сертификата.
func (id *Identity) TeamID() string {
	if len(id.Cert.Subject.OrganizationalUnit) > 0 {
		return id.Cert.Subject.OrganizationalUnit[0]
	}
	return ""
}

// LoadIdentity читает сертификат (с цепочкой или без) и ключ из PEM. Ключ —
// PKCS#8, PKCS#1 или EC. Недостающие промежуточные сертификаты Apple
// скачиваются по ссылке из самого сертификата.
func LoadIdentity(certPath, keyPath string) (*Identity, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	var certs []*x509.Certificate
	for rest := certPEM; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", certPath, err)
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, errors.New(certPath + ": нет сертификата")
	}
	key, err := parseKey(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", keyPath, err)
	}
	id := &Identity{Key: key}
	// Сертификат подписи — тот, чей открытый ключ совпадает с ключом.
	for i, c := range certs {
		if samePublicKey(c.PublicKey, key.Public()) {
			id.Cert = c
			id.Chain = append(append([]*x509.Certificate{}, certs[:i]...), certs[i+1:]...)
			break
		}
	}
	if id.Cert == nil {
		return nil, errors.New("ключ не подходит ни к одному сертификату")
	}
	id.completeChain()
	return id, nil
}

func parseKey(data []byte) (crypto.Signer, error) {
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("нет закрытого ключа в PEM")
		}
		var (
			k   any
			err error
		)
		switch block.Type {
		case "PRIVATE KEY":
			k, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		case "RSA PRIVATE KEY":
			k, err = x509.ParsePKCS1PrivateKey(block.Bytes)
		case "EC PRIVATE KEY":
			k, err = x509.ParseECPrivateKey(block.Bytes)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if s, ok := k.(crypto.Signer); ok {
			return s, nil
		}
		return nil, errors.New("ключ не умеет подписывать")
	}
}

func samePublicKey(a, b crypto.PublicKey) bool {
	ea, ok := a.(interface{ Equal(crypto.PublicKey) bool })
	return ok && ea.Equal(b)
}

// completeChain дотягивает цепочку до корня по ссылкам caIssuers (AIA).
// Не вышло — подпись уйдёт с тем, что есть: системе хватает
// промежуточного сертификата, если он в цепочке.
func (id *Identity) completeChain() {
	cur := id.Cert
	if len(id.Chain) > 0 {
		cur = id.Chain[len(id.Chain)-1]
	}
	client := &http.Client{Timeout: 15 * time.Second}
	for i := 0; i < 4; i++ {
		if bytes.Equal(cur.RawIssuer, cur.RawSubject) || len(cur.IssuingCertificateURL) == 0 {
			return
		}
		var next *x509.Certificate
		for _, u := range cur.IssuingCertificateURL {
			if c, err := fetchCert(client, u); err == nil {
				next = c
				break
			}
		}
		if next == nil {
			return
		}
		id.Chain = append(id.Chain, next)
		cur = next
	}
}

func fetchCert(client *http.Client, url string) (*x509.Certificate, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if block, _ := pem.Decode(raw); block != nil {
		raw = block.Bytes
	}
	return x509.ParseCertificate(raw)
}

// --- DER. ---

func tlv(tag byte, content ...[]byte) []byte {
	n := 0
	for _, c := range content {
		n += len(c)
	}
	out := []byte{tag}
	switch {
	case n < 0x80:
		out = append(out, byte(n))
	case n < 0x100:
		out = append(out, 0x81, byte(n))
	case n < 0x10000:
		out = append(out, 0x82, byte(n>>8), byte(n))
	default:
		out = append(out, 0x83, byte(n>>16), byte(n>>8), byte(n))
	}
	for _, c := range content {
		out = append(out, c...)
	}
	return out
}

func seq(content ...[]byte) []byte { return tlv(0x30, content...) }

// set — SET OF в DER: элементы по возрастанию кодировки.
func set(content ...[]byte) []byte {
	sorted := append([][]byte(nil), content...)
	sort.Slice(sorted, func(i, j int) bool { return bytes.Compare(sorted[i], sorted[j]) < 0 })
	return tlv(0x31, sorted...)
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func derOID(o asn1.ObjectIdentifier) []byte { return must(asn1.Marshal(o)) }
func derInt(v *big.Int) []byte              { return must(asn1.Marshal(v)) }
func derOctets(b []byte) []byte             { return tlv(0x04, b) }
func derNull() []byte                       { return []byte{0x05, 0x00} }

func algSHA256() []byte { return seq(derOID(oidSHA256)) }

func attribute(oid asn1.ObjectIdentifier, values ...[]byte) []byte {
	return seq(derOID(oid), set(values...))
}

// cdHashesPlist — атрибут 1.2.840.113635.100.9.1: plist со списком cdhash
// (у SHA-256 — первые 20 байт).
func cdHashesPlist(cd []byte) []byte {
	return plistDoc(dict{"cdhashes": []any{cdHash(cd)[:20]}})
}

// signCMS — подпись CodeDirectory сертификатом. tsa — адрес службы меток
// времени, пусто — без метки.
func (id *Identity) signCMS(cd []byte, tsa string) ([]byte, error) {
	now := time.Now().UTC()
	signingTime := must(asn1.MarshalWithParams(now, "utc"))

	attrs := [][]byte{
		attribute(oidContentType, derOID(oidData)),
		attribute(oidSigningTime, signingTime),
		attribute(oidMessageDigest, derOctets(sha(cd))),
		attribute(oidCDHashes, derOctets(cdHashesPlist(cd))),
		attribute(oidCDHashes2, seq(derOID(oidSHA256), derOctets(cdHash(cd)))),
	}
	signed := set(attrs...)
	digest := sha256.Sum256(signed)

	var (
		sigAlg []byte
		sig    []byte
		err    error
	)
	switch id.Key.Public().(type) {
	case *rsa.PublicKey:
		sigAlg = seq(derOID(oidRSA), derNull())
		sig, err = id.Key.Sign(rand.Reader, digest[:], crypto.SHA256)
	case *ecdsa.PublicKey:
		sigAlg = seq(derOID(oidECDSASHA256))
		sig, err = id.Key.Sign(rand.Reader, digest[:], crypto.SHA256)
	default:
		return nil, errors.New("ключ не RSA и не ECDSA")
	}
	if err != nil {
		return nil, err
	}

	signer := [][]byte{
		derInt(big.NewInt(1)),
		seq(id.Cert.RawIssuer, derInt(id.Cert.SerialNumber)),
		algSHA256(),
		// [0] IMPLICIT — те же атрибуты, что подписаны, с другим тегом.
		append([]byte{0xa0}, signed[1:]...),
		sigAlg,
		derOctets(sig),
	}
	if tsa != "" {
		token, err := timestamp(tsa, sig)
		if err != nil {
			return nil, fmt.Errorf("метка времени: %w", err)
		}
		signer = append(signer, tlv(0xa1, attribute(oidTimeStamp, token)))
	}

	var certs [][]byte
	for _, c := range append([]*x509.Certificate{id.Cert}, id.Chain...) {
		certs = append(certs, c.Raw)
	}
	signedData := seq(
		derInt(big.NewInt(1)),
		set(algSHA256()),
		seq(derOID(oidData)),
		tlv(0xa0, certs...),
		set(seq(signer...)),
	)
	return seq(derOID(oidSignedData), tlv(0xa0, signedData)), nil
}

// timestamp — метка времени RFC 3161 на подпись: токен (ContentInfo) как есть.
func timestamp(url string, signature []byte) ([]byte, error) {
	nonce, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 63))
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(signature)
	req := seq(
		derInt(big.NewInt(1)),
		seq(algSHA256(), derOctets(h[:])),
		derInt(nonce),
		[]byte{0x01, 0x01, 0xff}, // certReq TRUE
	)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Post(url, "application/timestamp-query", bytes.NewReader(req))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	// TimeStampResp ::= SEQUENCE { status PKIStatusInfo, timeStampToken OPTIONAL },
	// PKIStatusInfo ::= SEQUENCE { status INTEGER, … }.
	var outer, status, token asn1.RawValue
	if _, err := asn1.Unmarshal(raw, &outer); err != nil {
		return nil, fmt.Errorf("ответ службы: %w", err)
	}
	rest, err := asn1.Unmarshal(outer.Bytes, &status)
	if err != nil {
		return nil, fmt.Errorf("ответ службы: %w", err)
	}
	code := -1
	asn1.Unmarshal(status.Bytes, &code)
	if len(rest) > 0 {
		asn1.Unmarshal(rest, &token)
	}
	if code < 0 || code > 1 || len(token.FullBytes) == 0 {
		return nil, fmt.Errorf("служба отказала (статус %d)", code)
	}
	return token.FullBytes, nil
}

// String — имя сертификата: для сообщений.
func (id *Identity) String() string {
	return strings.TrimSpace(id.Cert.Subject.CommonName)
}
