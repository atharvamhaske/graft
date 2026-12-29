package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func workOS(ctx context.Context, archive, reportPath string, out io.Writer) error {
	route, org := os.Getenv("PILOT_WORKOS_ROUTE"), os.Getenv("PILOT_WORKOS_ORG")
	connection, ok := strings.CutPrefix(route, "custom_api/")
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	if !ok || connection == "" || strings.Trim(connection, alphabet+"-_") != "" {
		return errors.New("expected custom_api/<connection>")
	}
	id, ok := strings.CutPrefix(org, "org_")
	if !ok || id == "" || strings.Trim(id, alphabet) != "" {
		return errors.New("expected PILOT_WORKOS_ORG=org_<id>")
	}
	if matches(os.Environ()) != 0 {
		return errors.New("refusing WorkOS export with credential-like variables")
	}
	var r report
	if err := readWitnessReport(reportPath, &r); err != nil {
		return err
	}
	if err := checkArchive(archive, r); err != nil {
		return err
	}

	// The archive digest identifies the verified artifact without exposing row data.
	body, err := json.Marshal(map[string]any{
		"organization_id": org,
		"event": map[string]any{
			"action": "audit.verified", "version": 1, "occurred_at": time.Now().UTC(),
			"actor":   map[string]string{"type": "service", "id": "graft-pilot"},
			"targets": []map[string]string{{"type": "audit", "id": r.BundleSHA}},
			"context": map[string]string{"location": "sprite.internal", "user_agent": "Graft Pilot"},
		},
	})
	if err != nil {
		return err
	}
	g := gateway{http: privateClient, idempotencyKey: org + "-" + r.BundleSHA, record: func(c call) error { return json.NewEncoder(out).Encode(c) }}
	result, err := g.request(ctx, http.MethodPost, route, "/audit_logs/events", "application/json", body)
	if err != nil {
		return err
	}
	var ack struct {
		Success bool `json:"success"`
	}
	if json.Unmarshal(result, &ack) != nil || !ack.Success {
		return errors.New("WorkOS did not confirm the audit event")
	}
	return json.NewEncoder(out).Encode(map[string]any{"workos_confirmed": true, "bundle_sha256": r.BundleSHA})
}
