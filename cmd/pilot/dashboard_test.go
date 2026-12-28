package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadOnlyDashboard(t *testing.T) {
	t.Setenv("BOX_ACCESS_TOKEN", "must-stay-private")
	h := handler(t.TempDir())
	for _, path := range []string{"/", "/api/env-check", "/api/report"} {
		for _, method := range []string{"GET", "POST"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if method == "POST" && w.Code != 405 || method == "GET" && w.Code != 200 || strings.Contains(w.Body.String(), "must-stay-private") {
				t.Fatalf("unsafe response %s %s", method, path)
			}
		}
	}
}
