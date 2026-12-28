package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/atharvamhaske/graft/pilot/internal/trial"
)

func TestSignedAudit(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".pilot", 0700); err != nil {
		t.Fatal(err)
	}
	hashes := make([]byte, 1000*sha256.Size)
	r := report{ID: "test", State: "verified", Events: []trial.Evidence{
		{Phase: "checkpoint"}, {Phase: "fork"}, {Phase: "fault", Diff: &trial.Difference{Order: 42, Source: 3, Staged: 4}},
		{Phase: "restore"}, {Phase: "verify", Rows: 1000, Published: true, Digest: fmt.Sprintf("%x", sha256.Sum256(hashes))},
	}}
	if _, err := r.bundle(hashes[:32]); err == nil {
		t.Fatal("accepted truncated proof")
	}
	data, err := r.bundle(hashes)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		file, err := z.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		b, err := io.ReadAll(file)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	key, _ := pem.Decode(read("public.pem"))
	pub, err := x509.ParsePKIXPublicKey(key.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	m, s := read("SHA256SUMS"), read("signature.bin")
	if !ed25519.Verify(pub.(ed25519.PublicKey), m, s) {
		t.Fatal("bad signature")
	}
	for _, name := range []string{"report.json", "rows.csv", "diff.json", "rollback.sql", "flow.svg"} {
		if !bytes.Contains(m, fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(read(name)), name)) {
			t.Fatal(name)
		}
	}
	m[0] ^= 1
	if ed25519.Verify(pub.(ed25519.PublicKey), m, s) {
		t.Fatal("accepted altered manifest")
	}
	if err = r.save(); err != nil {
		t.Fatal(err)
	}
	h := handler(".pilot", nil)
	for _, code := range []int{200, 409} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/audit?run=test", nil))
		if w.Code != code {
			t.Fatal(w.Code)
		}
		if err = os.WriteFile(".pilot/test.zip", []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}
