package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
)

const rollbackSQL = `-- Disposable pilot database only. Preview quarantine, then undo it.
-- Actual recovery uses the cold checkpoint. This script never runs automatically.
BEGIN;
DO $$ BEGIN
 IF current_database() <> 'pilot' OR to_regnamespace('pilot_fixture') IS NULL THEN
  RAISE EXCEPTION 'Expected the Pilot fixture';
 END IF;
END $$;
ALTER TABLE IF EXISTS public.pilot_orders RENAME TO pilot_orders_quarantined;
ROLLBACK;
`

func (r *report) bundle(hashes []byte) ([]byte, error) {
	if r.State != "verified" || len(r.Events) != 5 || r.Events[2].Diff == nil {
		return nil, errors.New("incomplete rehearsal")
	}
	v := r.Events[4]
	if v.Phase != "verify" || !v.Published || v.Rows != 1000 || len(hashes) != sha256.Size*v.Rows || fmt.Sprintf("%x", sha256.Sum256(hashes)) != v.Digest {
		return nil, errors.New("invalid row evidence")
	}
	var rows strings.Builder
	rows.WriteString("order_id,bson_sha256\n")
	for i := 0; i < v.Rows; i++ {
		fmt.Fprintf(&rows, "%d,%x\n", i, hashes[i*sha256.Size:(i+1)*sha256.Size])
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	diff, err := json.MarshalIndent(r.Events[2].Diff, "", "  ")
	if err != nil {
		return nil, err
	}
	var flow strings.Builder
	flow.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 860 144" font-family="sans-serif" text-anchor="middle"><rect width="860" height="144" fill="white"/><path d="M80 72H780" stroke="#9898ad"/>`)
	for i, e := range r.Events {
		color := "#5045cc"
		if e.Phase == "fault" {
			color = "#b53730"
		}
		fmt.Fprintf(&flow, `<g transform="translate(%d 72)"><rect x="-68" y="-35" width="136" height="70" rx="10" fill="%s"/><text fill="white" y="-3">%s</text><text fill="white" font-size="12" y="18">%d ms</text></g>`, 90+170*i, color, e.Phase, e.Millis)
	}
	flow.WriteString("</svg>")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	defer clear(priv)
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	var buf, manifest bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(name string, content []byte) error {
		w, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(content)
		return err
	}
	for _, f := range []struct {
		name string
		data []byte
	}{
		{"report.json", data}, {"diff.json", diff}, {"rows.csv", []byte(rows.String())}, {"rollback.sql", []byte(rollbackSQL)}, {"flow.svg", []byte(flow.String())},
	} {
		if err = add(f.name, f.data); err != nil {
			return nil, err
		}
		fmt.Fprintf(&manifest, "%x  %s\n", sha256.Sum256(f.data), f.name)
	}
	if err = add("SHA256SUMS", manifest.Bytes()); err != nil {
		return nil, err
	}
	if err = add("signature.bin", ed25519.Sign(priv, manifest.Bytes())); err != nil {
		return nil, err
	}
	if err = add("public.pem", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})); err != nil {
		return nil, err
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	if err = os.WriteFile(".pilot/"+r.ID+".zip", buf.Bytes(), 0600); err != nil {
		return nil, err
	}
	r.BundleSHA = fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	return buf.Bytes(), nil
}
