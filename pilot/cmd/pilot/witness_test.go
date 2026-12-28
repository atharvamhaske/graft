package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestWitness(t *testing.T) {
	const dir = "../../../site/public/evidence/87f475ebd41a"
	reportData, err := os.ReadFile(dir + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var r report
	if err = json.Unmarshal(reportData, &r); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dir + ".zip")
	if err != nil {
		t.Fatal(err)
	}
	if err = verifyAudit(data, r); err != nil {
		t.Fatal(err)
	}
	data[50] ^= 1
	if verifyAudit(data, r) == nil {
		t.Fatal("accepted changed archive")
	}
	data[50] ^= 1
	r.ID = "wrong"
	if verifyAudit(data, r) == nil {
		t.Fatal("accepted other run")
	}
	const rev = "c26c786140f0d05a007a40d7aeaaa2b19d313f72"
	for provider, api := range map[string]string{"github": "/repos/user/repo/contents/site/public/evidence/87f475ebd41a.json", "gitlab": "/api/v4/projects/user%2Frepo/repository/files/site%2Fpublic%2Fevidence%2F87f475ebd41a.json"} {
		g := gateway{record: func(c call) error {
			if strings.Contains(c.Path, "hidden") {
				t.Fatal("leaked connection")
			}
			return nil
		}}
		g.http = &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != gatewayRoot+provider+"/hidden"+api+"?ref="+rev || req.Method != "GET" || req.Header.Get("Authorization") != "" {
				t.Fatal("unexpected provider request")
			}
			b := fmt.Sprintf(`{"encoding":"base64","content":"%s"}`, base64.StdEncoding.EncodeToString(reportData))
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b))}, nil
		})}
		got, err := g.pinnedReport(context.Background(), provider+"/hidden", "user/repo", rev, "87f475ebd41a")
		if err != nil || verifyAudit(data, got) != nil {
			t.Fatal("bad pinned report", err)
		}
		for _, bad := range []string{"main", "../escape", strings.Repeat("z", 40)} {
			if _, err = g.pinnedReport(t.Context(), provider+"/hidden", "user/repo", bad, "87f475ebd41a"); err == nil {
				t.Fatal("accepted mutable revision")
			}
		}
	}
}
