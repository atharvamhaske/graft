package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// Only the fixed Pinecone search can be taped. Never persist headers, IDs,
// document text or responses from unrelated queries.
type searchTape struct {
	Method   string          `json:"method"`
	Path     string          `json:"path"`
	Version  string          `json:"api_version"`
	BodySHA  string          `json:"request_sha256"`
	Status   int             `json:"status"`
	Response json.RawMessage `json:"response"`
}

type searchTransport struct {
	source http.RoundTripper
	tape   *searchTape
}

func (t searchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body == nil {
		return nil, errors.New("missing search request body")
	}
	if req.Method != http.MethodPost || req.URL.Host != "sprite.internal" || !strings.HasSuffix(req.URL.Path, searchPath) || req.URL.RawQuery != "" || req.Header.Get("Authorization") != "" || req.Header.Get("Api-Key") != "" || req.GetBody == nil {
		req.Body.Close()
		return nil, errors.New("unexpected search request")
	}
	body, err := req.GetBody()
	if err != nil {
		req.Body.Close()
		return nil, err
	}
	sum := sha256.New()
	_, err = io.Copy(sum, body)
	body.Close()
	if err != nil {
		req.Body.Close()
		return nil, err
	}
	hash := fmt.Sprintf("%x", sum.Sum(nil))
	version := req.Header.Get("X-Pinecone-Api-Version")
	tape := t.tape
	if t.source == nil {
		req.Body.Close()
		if tape.Method != req.Method || tape.BodySHA != hash || version != tape.Version || tape.Path != searchPath || tape.Status != http.StatusOK {
			return nil, errors.New("cassette does not match this search")
		}
		return &http.Response{StatusCode: tape.Status, Body: io.NopCloser(bytes.NewReader(tape.Response))}, nil
	}
	resp, err := t.source.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		return resp, err
	}
	defer resp.Body.Close()
	var result searchResult
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Matches == nil || len(result.Matches) > 3 {
		return nil, errors.New("invalid search response")
	}
	for i, m := range result.Matches {
		if m.Signature != signature {
			result.Matches[i].Signature = ""
		}
		if m.Action != recovery {
			result.Matches[i].Action = ""
		}
	}
	safe, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	*tape = searchTape{Method: req.Method, Path: searchPath, Version: version, BodySHA: hash, Status: resp.StatusCode, Response: safe}
	resp.Body = io.NopCloser(bytes.NewReader(safe))
	resp.ContentLength = int64(len(safe))
	return resp, nil
}

func recordSearch(ctx context.Context, path string, env []string, out io.Writer) error {
	if matches(env) != 0 {
		return errors.New("credential-like variables detected, refusing recording")
	}
	var tape searchTape
	g, err := connectors(func(call) error { return nil })
	if err != nil {
		return err
	}
	client := *g.http
	client.Transport = searchTransport{source: client.Transport, tape: &tape}
	g.http = &client
	found, err := g.recall(ctx)
	if err != nil {
		return err
	}
	if tape.Status != http.StatusOK {
		return errors.New("no successful search to record")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(tape)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"mode": "record", "verified_match": found})
}

func replaySearch(ctx context.Context, path string, out io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var tape searchTape
	if err = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&tape); err != nil {
		return err
	}
	g := gateway{pine: "pinecone/replay/indexes/offline", http: &http.Client{Transport: searchTransport{tape: &tape}}, record: func(call) error { return nil }}
	found, err := g.recall(ctx)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"mode": "offline", "verified_match": found})
}
