package index

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/smallstep/pkcs7"
)

// Signer holds the repo index signing key and certificate.
type Signer struct {
	Key  *rsa.PrivateKey
	Cert *x509.Certificate
}

// Fingerprint is the uppercase hex SHA-256 of the certificate DER, as F-Droid clients pin it.
func (s *Signer) Fingerprint() string { return CertFingerprint(s.Cert) }

// CertFingerprint returns the uppercase hex SHA-256 of a certificate's DER.
func CertFingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

const (
	keyFile  = "repo.key"
	certFile = "repo.crt"
)

// LoadOrCreateSigner loads the key pair from dir, generating a new RSA-4096 one if absent.
func LoadOrCreateSigner(dir string) (*Signer, bool, error) {
	kp, cp := filepath.Join(dir, keyFile), filepath.Join(dir, certFile)
	if _, err := os.Stat(kp); err == nil {
		s, err := LoadSigner(dir)
		return s, false, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}
	key, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		return nil, false, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tmpl := &x509.Certificate{
		SerialNumber:       serial,
		Subject:            pkix.Name{CommonName: "StavStore repo", Organization: []string{"StavStore"}},
		NotBefore:          time.Now().Add(-time.Hour),
		NotAfter:           time.Now().AddDate(30, 0, 0),
		SignatureAlgorithm: x509.SHA256WithRSA,
		KeyUsage:           x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, false, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: mustPKCS8(key)})
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(kp, keyPEM, 0o600); err != nil {
		return nil, false, err
	}
	if err := os.WriteFile(cp, certPEM, 0o644); err != nil {
		return nil, false, err
	}
	s, err := LoadSigner(dir)
	return s, true, err
}

func mustPKCS8(k *rsa.PrivateKey) []byte {
	b, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		panic(err)
	}
	return b
}

// LoadSigner loads an existing key pair from dir.
func LoadSigner(dir string) (*Signer, error) {
	kb, err := os.ReadFile(filepath.Join(dir, keyFile))
	if err != nil {
		return nil, err
	}
	cb, err := os.ReadFile(filepath.Join(dir, certFile))
	if err != nil {
		return nil, err
	}
	kblk, _ := pem.Decode(kb)
	cblk, _ := pem.Decode(cb)
	if kblk == nil || cblk == nil {
		return nil, errors.New("invalid PEM in key dir")
	}
	k, err := x509.ParsePKCS8PrivateKey(kblk.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("repo key is not RSA")
	}
	c, err := x509.ParseCertificate(cblk.Bytes)
	if err != nil {
		return nil, err
	}
	return &Signer{Key: rk, Cert: c}, nil
}

const sigBase = "META-INF/STAVSTOR"

// SignJar builds a JAR containing files, signed with a v1 JAR signature
// (SHA-256 digests, SHA256withRSA PKCS#7 detached signature without signed attributes),
// which is what java.util.jar.JarFile and F-Droid clients verify.
func (s *Signer) SignJar(files map[string][]byte) ([]byte, error) {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)

	var mf bytes.Buffer
	mf.WriteString("Manifest-Version: 1.0\r\nCreated-By: StavStore\r\n\r\n")
	var sfEntries bytes.Buffer
	for _, n := range names {
		d := sha256.Sum256(files[n])
		section := mfLine("Name", n) + mfLine("SHA-256-Digest", base64.StdEncoding.EncodeToString(d[:])) + "\r\n"
		mf.WriteString(section)
		sd := sha256.Sum256([]byte(section))
		sfEntries.WriteString(mfLine("Name", n) + mfLine("SHA-256-Digest", base64.StdEncoding.EncodeToString(sd[:])) + "\r\n")
	}
	mfBytes := mf.Bytes()
	mfDigest := sha256.Sum256(mfBytes)
	mainEnd := bytes.Index(mfBytes, []byte("\r\n\r\n")) + 4
	mainDigest := sha256.Sum256(mfBytes[:mainEnd])

	var sf bytes.Buffer
	sf.WriteString("Signature-Version: 1.0\r\nCreated-By: StavStore\r\n")
	sf.WriteString(mfLine("SHA-256-Digest-Manifest", base64.StdEncoding.EncodeToString(mfDigest[:])))
	sf.WriteString(mfLine("SHA-256-Digest-Manifest-Main-Attributes", base64.StdEncoding.EncodeToString(mainDigest[:])) + "\r\n")
	sf.Write(sfEntries.Bytes())
	sfBytes := sf.Bytes()

	sd, err := pkcs7.NewSignedData(sfBytes)
	if err != nil {
		return nil, err
	}
	sd.SetDigestAlgorithm(pkcs7.OIDDigestAlgorithmSHA256)
	sd.SetEncryptionAlgorithm(pkcs7.OIDEncryptionAlgorithmRSA)
	if err := sd.SignWithoutAttr(s.Cert, s.Key, pkcs7.SignerInfoConfig{}); err != nil {
		return nil, err
	}
	sd.Detach()
	sig, err := sd.Finish()
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	add := func(name string, b []byte) error {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Unix(0, 0).UTC()})
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	}
	if err := add("META-INF/MANIFEST.MF", mfBytes); err != nil {
		return nil, err
	}
	if err := add(sigBase+".SF", sfBytes); err != nil {
		return nil, err
	}
	if err := add(sigBase+".RSA", sig); err != nil {
		return nil, err
	}
	for _, n := range names {
		if err := add(n, files[n]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// VerifyJar verifies a v1-signed JAR (as produced by fdroidserver or SignJar) and returns the
// signer certificate and the content of the requested entry. It checks the PKCS#7 signature
// over the .SF file, the .SF manifest digest, and the entry digest in the manifest.
func VerifyJar(jar []byte, entry string) (*x509.Certificate, []byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(jar), int64(len(jar)))
	if err != nil {
		return nil, nil, err
	}
	files := map[string][]byte{}
	var sfName, sigName string
	for _, f := range zr.File {
		up := strings.ToUpper(f.Name)
		isMeta := strings.HasPrefix(up, "META-INF/")
		if !isMeta && f.Name != entry {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, nil, err
		}
		b, err := io.ReadAll(io.LimitReader(rc, 512<<20))
		rc.Close()
		if err != nil {
			return nil, nil, err
		}
		files[f.Name] = b
		switch {
		case isMeta && strings.HasSuffix(up, ".SF"):
			sfName = f.Name
		case isMeta && (strings.HasSuffix(up, ".RSA") || strings.HasSuffix(up, ".EC") || strings.HasSuffix(up, ".DSA")):
			sigName = f.Name
		}
	}
	mf, ok := files["META-INF/MANIFEST.MF"]
	if !ok || sfName == "" || sigName == "" {
		return nil, nil, errors.New("jar is not signed")
	}
	content, ok := files[entry]
	if !ok {
		return nil, nil, fmt.Errorf("jar has no entry %s", entry)
	}
	p7, err := pkcs7.Parse(files[sigName])
	if err != nil {
		return nil, nil, fmt.Errorf("parse signature: %w", err)
	}
	p7.Content = files[sfName]
	if err := p7.Verify(); err != nil {
		return nil, nil, fmt.Errorf("signature invalid: %w", err)
	}
	signer := p7.GetOnlySigner()
	if signer == nil {
		return nil, nil, errors.New("expected exactly one signer")
	}
	sf := parseManifest(files[sfName])
	mfDigest, okMF := sf.main["SHA-256-Digest-Manifest"]
	if !okMF {
		return nil, nil, errors.New(".SF lacks SHA-256-Digest-Manifest")
	}
	got := sha256.Sum256(mf)
	if base64.StdEncoding.EncodeToString(got[:]) != mfDigest {
		return nil, nil, errors.New("manifest digest mismatch")
	}
	m := parseManifest(mf)
	want, ok := m.entries[entry]["SHA-256-Digest"]
	if !ok {
		return nil, nil, fmt.Errorf("manifest lacks digest for %s", entry)
	}
	cd := sha256.Sum256(content)
	if base64.StdEncoding.EncodeToString(cd[:]) != want {
		return nil, nil, fmt.Errorf("digest mismatch for %s", entry)
	}
	return signer, content, nil
}

type manifest struct {
	main    map[string]string
	entries map[string]map[string]string
}

// parseManifest parses a JAR manifest (handles 72-byte line continuations).
func parseManifest(b []byte) manifest {
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n ", "")
	m := manifest{main: map[string]string{}, entries: map[string]map[string]string{}}
	for i, sec := range strings.Split(text, "\n\n") {
		attrs := map[string]string{}
		for _, line := range strings.Split(sec, "\n") {
			k, v, ok := strings.Cut(line, ": ")
			if ok {
				attrs[k] = v
			}
		}
		if i == 0 {
			m.main = attrs
		} else if name, ok := attrs["Name"]; ok {
			m.entries[name] = attrs
		}
	}
	return m
}

// mfLine renders "key: value" wrapped to 72-byte lines as the JAR spec requires.
func mfLine(k, v string) string {
	line := k + ": " + v
	var b strings.Builder
	limit := 72
	for len(line) > limit {
		b.WriteString(line[:limit])
		b.WriteString("\r\n ")
		line = line[limit:]
		limit = 71 // continuation lines start with a space
	}
	b.WriteString(line)
	b.WriteString("\r\n")
	return b.String()
}
