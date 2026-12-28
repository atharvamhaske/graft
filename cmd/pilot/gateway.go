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
	box, folder, pine string
	http              *http.Client
	record            func(call) error
}
type call struct {
	Provider      string `json:"provider"`
	Path          string `json:"path"`
	Status        int    `json:"status"`
	Authorization bool   `json:"authorization_header"`
	Millis        int64  `json:"elapsed_ms"`
}

func connectors(record func(call) error) (*gateway, error) {
	g := &gateway{box: os.Getenv("PILOT_BOX_ROUTE"), folder: os.Getenv("PILOT_BOX_FOLDER"), pine: os.Getenv("PILOT_PINECONE_ROUTE"), http: privateClient, record: record}
	if g.folder == "" || strings.Trim(g.folder, "0123456789") != "" {
		return nil, errors.New("PILOT_BOX_FOLDER must be numeric")
	}
	for provider, route := range map[string]string{"box": g.box, "pinecone": g.pine} {
		if provider == "pinecone" && route == "" {
			continue
		}
		parts := strings.Split(route, "/")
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

func (g *gateway) post(ctx context.Context, route, path, kind string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	provider, _, _ := strings.Cut(route, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gatewayRoot+route+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", kind)
	if provider == "pinecone" {
		req.Header.Set("X-Pinecone-Api-Version", "2025-10")
	}
	event := call{Provider: provider, Path: path, Authorization: req.Header.Get("Authorization") != ""}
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
	name := "graft-" + id + ".json"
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
	raw, err := g.post(ctx, g.box, "/files/content", w.FormDataContentType(), body.Bytes())
	if err != nil {
		return "", err
	}
	var receipt struct{ Entries []struct{ ID, Name string } }
	if json.Unmarshal(raw, &receipt) != nil || len(receipt.Entries) != 1 || receipt.Entries[0].Name != name || receipt.Entries[0].ID == "" || strings.Trim(receipt.Entries[0].ID, "0123456789") != "" {
		return "", errors.New("unconfirmed Box upload")
	}
	return receipt.Entries[0].ID, nil
}

func (g *gateway) recall(ctx context.Context) (bool, error) {
	query := map[string]any{"query": map[string]any{"inputs": map[string]string{"text": signature}, "top_k": 3}, "fields": []string{"signature", "action", "verified"}}
	data, err := json.Marshal(query)
	if err != nil {
		return false, err
	}
	raw, err := g.post(ctx, g.pine, "/records/namespaces/graft/search", "application/json", data)
	if err != nil {
		return false, err
	}
	var result struct {
		Result struct {
			Hits []struct {
				Fields struct {
					Signature, Action string
					Verified          bool
				}
			}
		}
	}
	if json.Unmarshal(raw, &result) != nil || result.Result.Hits == nil {
		return false, errors.New("invalid Pinecone search result")
	}
	for _, hit := range result.Result.Hits {
		f := hit.Fields
		if f.Signature == signature && f.Verified && f.Action == recovery {
			return true, nil
		}
	}
	return false, nil
}

func (g *gateway) remember(ctx context.Context, id string) error {
	data, err := json.Marshal(map[string]any{"_id": id, "text": signature, "signature": signature, "verified": true, "action": recovery})
	if err != nil {
		return err
	}
	_, err = g.post(ctx, g.pine, "/records/namespaces/graft/upsert", "application/x-ndjson", append(data, '\n'))
	return err
}
