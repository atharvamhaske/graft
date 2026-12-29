package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"
)

const gatewayRoot = "http://sprite.internal/v1/gateway/"
const signature = "FerretDB order quantity differs from mapped PostgreSQL bigint in a disposable rehearsal"
const recovery = "restore_clean_fork"

type gateway struct {
	idempotencyKey                    string
	box, folder, pine, metadata, file string
	http                              *http.Client
	record                            func(call) error
}
type call struct {
	Method        string `json:"method"`
	APIKey        bool   `json:"api_key_header"`
	Provider      string `json:"provider"`
	Path          string `json:"path"`
	Status        int    `json:"status"`
	Authorization bool   `json:"authorization_header"`
	Millis        int64  `json:"elapsed_ms"`
}

// checkGateway uses the same read path as a rehearsal without starting a fork.
func checkGateway(ctx context.Context, env []string, out io.Writer) (err error) {
	proof := struct {
		Count   int   `json:"credential_variable_matches"`
		Request *call `json:"request,omitempty"`
		OK      bool  `json:"ok"`
	}{Count: matches(env)}
	defer func() {
		proof.OK = err == nil
		err = errors.Join(err, json.NewEncoder(out).Encode(proof))
	}()
	if proof.Count != 0 {
		return errors.New("credential-like variables detected, refusing gateway check")
	}
	g, err := connectors(func(c call) error { proof.Request = &c; return nil })
	if err != nil {
		return err
	}
	_, err = g.recall(ctx)
	return err
}

func connectors(record func(call) error) (*gateway, error) {
	g := &gateway{box: os.Getenv("PILOT_BOX_ROUTE"), folder: os.Getenv("PILOT_BOX_FOLDER"), pine: os.Getenv("PILOT_PINECONE_ROUTE"), http: privateClient, record: record}
	g.metadata = os.Getenv("PILOT_BOX_METADATA_ROUTE")
	g.file = os.Getenv("PILOT_BOX_RUNBOOK")
	useBox := g.box != "" || g.metadata != "" || g.file != "" || g.folder != ""
	if useBox {
		if g.file == "" || strings.Trim(g.file, "0123456789") != "" {
			return nil, errors.New("PILOT_BOX_RUNBOOK must be numeric")
		}
		if g.folder == "" || strings.Trim(g.folder, "0123456789") != "" {
			return nil, errors.New("PILOT_BOX_FOLDER must be numeric")
		}
	}
	for _, endpoint := range []struct{ provider, route string }{{"box", g.box}, {"box", g.metadata}, {"pinecone", g.pine}} {
		provider, route := endpoint.provider, endpoint.route
		if provider == "box" && !useBox {
			continue
		}
		parts := strings.Split(route, "/")
		if provider == "pinecone" && (len(parts) != 4 || parts[2] != "indexes") {
			return nil, errors.New("expected pinecone/<connection>/indexes/<index>")
		}
		if len(parts) < 2 || parts[0] != provider {
			return nil, fmt.Errorf("expected %s connector route", provider)
		}
		for _, v := range parts {
			if v == "" || v == "." || v == ".." || strings.Trim(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") != "" {
				return nil, errors.New("invalid gateway route")
			}
		}
	}
	return g, nil
}

func (g *gateway) request(ctx context.Context, method, route, path, kind string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	provider, _, _ := strings.Cut(route, "/")
	req, err := http.NewRequestWithContext(ctx, method, gatewayRoot+route+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if g.idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", g.idempotencyKey)
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	if provider == "pinecone" {
		req.Header.Set("X-Pinecone-Api-Version", "2026-10")
	}
	_, rest, _ := strings.Cut(route, "/")
	_, suffix, _ := strings.Cut(rest, "/")
	publicPath := gatewayRoot + provider + "/[connection]"
	if method == "GET" && (provider == "github" || provider == "gitlab") {
		path = "/[repo]/[report]"
	}
	if suffix != "" {
		publicPath += "/" + suffix
	}
	if method == "GET" && provider == "box" {
		path = "/files/[runbook]?fields=description"
	}
	event := call{Method: method, APIKey: req.Header.Get("Api-Key") != "", Provider: provider, Path: publicPath + path, Authorization: req.Header.Get("Authorization") != ""}
	start := time.Now()
	resp, err := g.http.Do(req)
	event.Millis = time.Since(start).Milliseconds()
	if resp != nil {
		event.Status = resp.StatusCode
		defer resp.Body.Close()
	}
	if recordErr := g.record(event); recordErr != nil {
		return nil, recordErr
	}
	if err != nil {
		return nil, fmt.Errorf("%s gateway unavailable", provider)
	}
	if event.Status < 200 || event.Status >= 300 {
		return nil, fmt.Errorf("%s gateway HTTP %d", provider, event.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func (g *gateway) archive(ctx context.Context, id string, data []byte) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	name := "graft-" + id + ".zip"
	attrs, err := json.Marshal(map[string]any{"name": name, "parent": map[string]string{"id": g.folder}})
	if err != nil {
		return "", err
	}
	if err = w.WriteField("attributes", string(attrs)); err != nil {
		return "", err
	}
	part, err := w.CreateFormFile("file", name)
	if err != nil {
		return "", err
	}
	if _, err = part.Write(data); err != nil {
		return "", err
	}
	if err = w.Close(); err != nil {
		return "", err
	}
	raw, err := g.request(ctx, http.MethodPost, g.box, "/files/content", w.FormDataContentType(), body.Bytes())
	if err != nil {
		return "", err
	}
	var receipt struct{ Entries []struct{ ID, Name string } }
	if json.Unmarshal(raw, &receipt) != nil || len(receipt.Entries) != 1 || receipt.Entries[0].Name != name || receipt.Entries[0].ID == "" || strings.Trim(receipt.Entries[0].ID, "0123456789") != "" {
		return "", errors.New("unconfirmed Box upload")
	}
	return receipt.Entries[0].ID, nil
}

const searchPath = "/namespaces/graft/documents/search"

type searchResult struct {
	Matches []struct {
		Signature string `json:"signature"`
		Action    string `json:"action"`
		Verified  bool   `json:"verified"`
	} `json:"matches"`
}

func (g *gateway) recall(ctx context.Context) (bool, error) {
	query := map[string]any{
		"score_by":       []map[string]any{{"type": "embed", "fields": []string{"text"}, "query": signature}},
		"top_k":          3,
		"include_fields": []string{"signature", "action", "verified"},
	}
	data, err := json.Marshal(query)
	if err != nil {
		return false, err
	}
	raw, err := g.request(ctx, http.MethodPost, g.pine, searchPath, "application/json", data)
	if err != nil {
		return false, err
	}
	var result searchResult
	if json.Unmarshal(raw, &result) != nil || result.Matches == nil {
		return false, errors.New("invalid Pinecone search result")
	}
	for _, f := range result.Matches {
		if f.Signature == signature && f.Verified && f.Action == recovery {
			return true, nil
		}
	}
	return false, nil
}

func (g *gateway) remember(ctx context.Context, id string) error {
	data, err := json.Marshal(map[string]any{"documents": []map[string]any{{"_id": id, "text": signature, "signature": signature, "verified": true, "action": recovery}}})
	if err != nil {
		return err
	}
	_, err = g.request(ctx, http.MethodPost, g.pine, "/namespaces/graft/documents/upsert", "application/json", data)
	return err
}

// A configured Box policy must authorize recovery before looking up history.
// Neither provider can supply commands, database targets or checkpoint IDs.
func (g *gateway) decide(ctx context.Context) (string, error) {
	const policy = "pilot/v1 orders.qty 3->4 restore_clean_fork"
	var file struct{ ID, Description string }
	if g.metadata != "" {
		raw, err := g.request(ctx, http.MethodGet, g.metadata, "/files/"+g.file+"?fields=description", "", nil)
		if err != nil {
			return "", err
		}

		if json.Unmarshal(raw, &file) != nil || file.ID != g.file {
			return "", errors.New("unconfirmed Box runbook")
		}

		if file.Description != policy && file.Description != policy+" require-history" {
			return "", errors.New("Box runbook does not authorize this recovery")
		}
	}
	found, err := g.recall(ctx)
	if err != nil {
		return "", err
	}
	if g.metadata == "" {
		if found {
			return "verified Pinecone match", nil
		}
		return "built-in fixture rule", nil
	}
	if found {
		return "Box policy and verified Pinecone match", nil
	}
	if file.Description != policy {
		return "", errors.New("runbook requires a verified Pinecone match")
	}
	return "Box first-run policy", nil
}
