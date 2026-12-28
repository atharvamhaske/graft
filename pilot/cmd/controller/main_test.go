package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestForkOnlyRestore(t *testing.T) {
	var calls []string
	c := controller{name: "pilot-run-test", org: "test", command: func(_ context.Context, args ...string) ([]byte, error) {
		call := strings.Join(args, " ")
		calls = append(calls, call)
		switch {
		case strings.Contains(call, "create -s pilot-template"):
			return []byte(`{"sprite":"pilot-template","checkpoint":"v12"}`), nil
		case strings.Contains(call, "create -s pilot-run-test"):
			return []byte(`{"sprite":"pilot-run-test","checkpoint":"v1"}`), nil
		case strings.Contains(call, "fixture fault"):
			return []byte(`{"phase":"fault"}`), nil
		}
		return nil, nil
	}}
	for _, step := range []string{"restore", "checkpoint", "fork", "fault", "restore"} {
		r := httptest.NewRequest("POST", "/"+step, nil)
		r.Header.Set("X-Pilot-Run", "fixture")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		if len(calls) == 0 && w.Code != 409 {
			t.Fatal("accepted restore without fork")
		}
	}
	if len(calls) != 5 || !strings.HasSuffix(calls[4], "restore -s pilot-run-test --yes v1") || !strings.Contains(calls[1], "fork pilot-template --checkpoint v12") {
		t.Fatal(calls)
	}
}
