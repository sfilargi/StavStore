package index

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func testSigner(t *testing.T) *Signer {
	t.Helper()
	s, created, err := LoadOrCreateSigner(t.TempDir())
	if err != nil || !created {
		t.Fatalf("signer: %v created=%v", err, created)
	}
	return s
}

func TestSignVerifyRoundTrip(t *testing.T) {
	s := testSigner(t)
	payload := []byte(`{"hello":"` + strings.Repeat("x", 5000) + `"}`)
	jar, err := s.SignJar(map[string][]byte{"index-v1.json": payload})
	if err != nil {
		t.Fatal(err)
	}
	cert, content, err := VerifyJar(jar, "index-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != string(payload) {
		t.Fatal("content mismatch")
	}
	if CertFingerprint(cert) != s.Fingerprint() || len(s.Fingerprint()) != 64 {
		t.Fatalf("fingerprint mismatch %s vs %s", CertFingerprint(cert), s.Fingerprint())
	}
}

func TestVerifyRejectsTamper(t *testing.T) {
	s := testSigner(t)
	jar, _ := s.SignJar(map[string][]byte{"entry.json": []byte(`{"a":1}`)})
	// Re-sign a different payload with another key and swap content: simplest tamper is a
	// different signer's jar with the same entry name; verify must still succeed but with
	// a different fingerprint, and corrupted bytes must fail.
	bad := append([]byte{}, jar...)
	bad[len(bad)/2] ^= 0xff
	if _, _, err := VerifyJar(bad, "entry.json"); err == nil {
		t.Fatal("expected failure on corrupted jar")
	}
}

func TestMfLineWrap(t *testing.T) {
	got := mfLine("SHA-256-Digest-Manifest-Main-Attributes", strings.Repeat("A", 44))
	for _, line := range strings.Split(strings.TrimSuffix(got, "\r\n"), "\r\n") {
		if len(line) > 72 {
			t.Fatalf("line too long: %d", len(line))
		}
	}
	m := parseManifest([]byte(got + "\r\n"))
	if m.main["SHA-256-Digest-Manifest-Main-Attributes"] != strings.Repeat("A", 44) {
		t.Fatalf("unwrap failed: %q", m.main)
	}
}

// TestJarsignerAccepts runs the JDK jarsigner -verify when available (dev container).
// -strict is not used: F-Droid repo certs are self-signed by design, which -strict reports.
func TestJarsignerAccepts(t *testing.T) {
	js, err := exec.LookPath("jarsigner")
	if err != nil {
		t.Skip("jarsigner not available")
	}
	s := testSigner(t)
	jar, err := s.SignJar(map[string][]byte{"index-v1.json": []byte(`{"repo":{}}`)})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "index-v1.jar")
	if err := os.WriteFile(p, jar, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(js, "-verify", "-verbose", p).CombinedOutput()
	if err != nil {
		t.Fatalf("jarsigner failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "jar verified") {
		t.Fatalf("unexpected jarsigner output:\n%s", out)
	}
}
