package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
)

// Send a fixed verdict. No row values, IDs, provider responses or hashes enter speech.
func brief(ctx context.Context, zipPath, reportPath, dest string) error {
	route := os.Getenv("PILOT_DEEPGRAM_ROUTE")
	id, ok := strings.CutPrefix(route, "deepgram/")
	if !ok || id == "" || strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") != "" {
		return errors.New("expected deepgram/<connection>")
	}
	if matches(os.Environ()) != 0 {
		return errors.New("refusing speech with credential-like variables")
	}
	if err := witness(ctx, []string{zipPath, reportPath}); err != nil {
		return err
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	saved := false
	defer func() {
		if !saved {
			_ = os.Remove(dest)
		}
	}()
	g := gateway{http: privateClient, record: func(c call) error { return json.NewEncoder(os.Stdout).Encode(c) }}
	body := []byte(`{"text":"Graft Pilot verified the signed audit. All one thousand row hashes match the recorded digest."}`)
	audio, err := g.request(ctx, http.MethodPost, route, "/v1/speak?model=aura-2-thalia-en&encoding=mp3", "application/json", body)
	if err == nil && (len(audio) < 3 || len(audio) >= 1<<20 || !(string(audio[:3]) == "ID3" || audio[0] == 0xff && audio[1]&0xe0 == 0xe0)) {
		err = errors.New("expected a complete MP3 response")
	}
	if err == nil {
		_, err = f.Write(audio)
	}
	err = errors.Join(err, f.Close())
	saved = err == nil
	return err
}
