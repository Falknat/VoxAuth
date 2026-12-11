// Package config — vauth.json рядом с бинарником. Нет файла — создаётся с параметрами по
// умолчанию: сервер запускается сразу, остаётся вписать IP в public.
package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config — параметры сервера. Относительные пути (data, tls_*) — от папки конфига.
type Config struct {
	Name     string `json:"name"`      // имя первого проекта и сертификата
	Public   string `json:"public"`    // IP:порт для программ; по нему же программы и подключаются
	Domain   string `json:"domain"`    // сервер за nginx: https://auth.site.ru — программы идут сюда, а не на public
	HTTPS    bool   `json:"https"`     // public по https; без tls_cert — самоподписанный сертификат в data
	API      string `json:"api"`       // адрес API для кода проектов
	APIGuard bool   `json:"api_guard"` // 10 неверных ключей с IP — IP закрыт на 30 минут
	Data     string `json:"data"`      // база: проекты и привязки
	TLSCert  string `json:"tls_cert"`  // свой сертификат для https; пусто — самоподписанный
	TLSKey   string `json:"tls_key"`
	// Proxy — сервер за nginx: IP клиента для лимитов берётся из X-Real-IP / X-Forwarded-For.
	// Без прокси включать нельзя: заголовок подделает кто угодно и обойдёт лимиты.
	Proxy bool `json:"proxy"`

	file string
}

// Default — путь конфига по умолчанию: vauth.json рядом с бинарником.
func Default() string {
	exe, err := os.Executable()
	if err != nil {
		return "vauth.json"
	}
	return filepath.Join(filepath.Dir(exe), "vauth.json")
}

// Load читает конфиг; нет файла — создаёт по умолчанию (created = true).
func Load(file string) (c *Config, created bool, err error) {
	file, _ = filepath.Abs(file)
	c = &Config{Public: ":8443", HTTPS: true, API: "127.0.0.1:8090", Data: "data"}
	b, err := os.ReadFile(file)
	switch {
	case errors.Is(err, os.ErrNotExist):
		host, _ := os.Hostname()
		c.Name = host
		c.file = file
		if err := c.Save(); err != nil {
			return nil, false, err
		}
		created = true
	case err != nil:
		return nil, false, err
	default:
		if err := json.Unmarshal(b, c); err != nil {
			return nil, false, errors.New("config: " + file + ": " + err.Error())
		}
		c.file = file
	}
	if c.Name == "" {
		return nil, false, errors.New("config: name пуст")
	}
	return c, created, nil
}

// URL — адрес сервера для программ: domain, иначе public. Без IP в public (":8443", "0.0.0.0:8443") — пусто.
func (c *Config) URL() string {
	if d := strings.TrimRight(c.Domain, "/"); d != "" {
		if !strings.Contains(d, "://") {
			d = "https://" + d
		}
		return d
	}
	host, _, err := net.SplitHostPort(c.Public)
	if err != nil || host == "" || host == "0.0.0.0" || host == "::" {
		return ""
	}
	if c.HTTPS {
		return "https://" + c.Public
	}
	return "http://" + c.Public
}

// TLSFiles — сертификат и ключ для https: tls_cert/tls_key или самоподписанный в data
// (создаётся при первом запуске, дальше тот же).
func (c *Config) TLSFiles() (cert, key string, err error) {
	if c.TLSCert != "" {
		return c.Abs(c.TLSCert), c.Abs(c.TLSKey), nil
	}
	cert, key = filepath.Join(c.Abs(c.Data), "tls.crt"), filepath.Join(c.Abs(c.Data), "tls.key")
	if _, err := os.Stat(cert); err == nil {
		return cert, key, nil
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: c.Name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if host, _, err := net.SplitHostPort(c.Public); err == nil && host != "" {
		if ip := net.ParseIP(host); ip != nil {
			tpl.IPAddresses = []net.IP{ip}
		} else {
			tpl.DNSNames = []string{host}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &priv.PublicKey, priv)
	if err != nil {
		return "", "", err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	if err := WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})); err != nil {
		return "", "", err
	}
	return cert, key, WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// File — полный путь конфига.
func (c *Config) File() string { return c.file }

// Abs — путь из конфига от папки конфига.
func (c *Config) Abs(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(filepath.Dir(c.file), p)
}

// Save записывает конфиг (через временный файл: оборванная запись не портит прежний).
func (c *Config) Save() error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(c.file, append(b, '\n'))
}

// WriteFile — атомарная запись с правами 0600.
func WriteFile(file string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}
