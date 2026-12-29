package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func witness(ctx context.Context, args []string) error {
	var r report
	var receipt *call
	switch len(args) {
	case 2:
		if err := readWitnessReport(args[1], &r); err != nil {
			return err
		}
	case 4:
		if matches(os.Environ()) != 0 {
			return errors.New("refusing gateway access with credential-like variables")
		}
		g := gateway{http: privateClient, record: func(c call) error { receipt = &c; return nil }}
		id := strings.TrimSuffix(filepath.Base(args[0]), ".zip")
		var err error
		r, err = g.pinnedReport(ctx, args[1], args[2], args[3], id)
		if err != nil {
			return err
		}
	default:
		return errors.New("usage: pilot witness ZIP REPORT.json | pilot witness RUN_ID.zip PROVIDER/CONNECTION OWNER/REPO COMMIT")
	}
	if err := checkArchive(args[0], r); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"run_id": r.ID, "audit_verified": true, "rows": 1000, "request": receipt})
}

func readWitnessReport(path string, r *report) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(r)
}

func checkArchive(path string, r report) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 2<<20))
	if err != nil {
		return err
	}
	return verifyAudit(data, r)
}

func (g *gateway) pinnedReport(ctx context.Context, route, repo, commit, id string) (report, error) {
	provider, connection, _ := strings.Cut(route, "/")
	owner, project, _ := strings.Cut(repo, "/")
	for _, part := range []string{connection, owner, project, id} {
		if part == "" || part == "." || part == ".." || strings.Trim(part, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") != "" {
			return report{}, errors.New("invalid provider, repository or run")
		}
	}
	if len(commit) != 40 || strings.Trim(commit, "0123456789abcdef") != "" {
		return report{}, errors.New("expected a full lowercase commit SHA")
	}
	file := "site/public/evidence/" + id + ".json"
	var path string
	switch provider {
	case "github":
		path = "/repos/" + repo + "/contents/" + file
	case "gitlab":
		path = "/api/v4/projects/" + url.PathEscape(repo) + "/repository/files/" + url.PathEscape(file)
	default:
		return report{}, errors.New("expected github or gitlab")
	}
	raw, err := g.request(ctx, "GET", route, path+"?ref="+commit, "", nil)
	if err != nil {
		return report{}, err
	}
	var blob struct{ Content, Encoding string }
	if json.Unmarshal(raw, &blob) != nil || blob.Encoding != "base64" {
		return report{}, errors.New("missing base64 report")
	}
	body, err := base64.StdEncoding.DecodeString(blob.Content)
	var r report
	if err != nil || json.Unmarshal(body, &r) != nil || r.ID != id {
		return report{}, errors.New("unexpected repository report")
	}
	return r, nil
}

// The independently obtained report anchors the per-run signing key.
func verifyAudit(data []byte, r report) error {
	if r.ID == "" || fmt.Sprintf("%x", sha256.Sum256(data)) != r.BundleSHA {
		return errors.New("archive digest mismatch")
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 8 {
		return errors.New("invalid audit archive")
	}
	files := map[string][]byte{}
	for _, f := range z.File {
		if _, ok := files[f.Name]; ok || f.UncompressedSize64 > 1<<20 {
			return errors.New("duplicate or oversized audit entry")
		}
		reader, err := f.Open()
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
		reader.Close()
		if err != nil || len(b) > 1<<20 {
			return errors.New("invalid audit entry")
		}
		files[f.Name] = b
	}
	block, _ := pem.Decode(files["public.pem"])
	if block == nil {
		return errors.New("missing audit public key")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	pub, ok := key.(ed25519.PublicKey)
	if err != nil || !ok || !ed25519.Verify(pub, files["SHA256SUMS"], files["signature.bin"]) {
		return errors.New("invalid manifest signature")
	}
	var sums bytes.Buffer
	for _, name := range []string{"report.json", "diff.json", "rows.csv", "rollback.sql", "flow.svg"} {
		if len(files[name]) == 0 {
			return fmt.Errorf("missing %s", name)
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(files[name]), name)
	}
	if !bytes.Equal(sums.Bytes(), files["SHA256SUMS"]) {
		return errors.New("manifest mismatch")
	}
	var signed report
	if json.Unmarshal(files["report.json"], &signed) != nil || signed.ID != r.ID || signed.State != "verified" || len(signed.Events) != 5 || len(r.Events) != 5 {
		return errors.New("unexpected audit report")
	}
	rows := strings.Split(strings.TrimSuffix(string(files["rows.csv"]), "\n"), "\n")
	if len(rows) != 1001 || rows[0] != "order_id,bson_sha256" {
		return errors.New("expected 1000 row hashes")
	}
	h := sha256.New()
	for i, line := range rows[1:] {
		id, digest, _ := strings.Cut(line, ",")
		raw, err := hex.DecodeString(digest)
		if id != strconv.Itoa(i) || err != nil || len(raw) != sha256.Size {
			return fmt.Errorf("invalid row hash at %d", i)
		}
		h.Write(raw)
	}
	for _, v := range []report{r, signed} {
		e := v.Events[4]
		if e.Phase != "verify" || !e.Published || e.Rows != 1000 || e.Digest != hex.EncodeToString(h.Sum(nil)) {
			return errors.New("ordered row digest mismatch")
		}
	}
	return nil
}
