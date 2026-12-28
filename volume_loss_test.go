package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// Only the generated namespace is disposable. The snapshot must outlive it.
func TestKindVolumeLoss(t *testing.T) {
	cluster := os.Getenv("GRAFT_TEST_KIND_CONTEXT")
	if cluster == "" {
		t.Skip("set GRAFT_TEST_KIND_CONTEXT for a disposable kind lab")
	}
	prefix := os.Getenv("GRAFT_TEST_S3_URI")
	if !strings.HasPrefix(cluster, "kind-") || prefix == "" {
		t.Fatal("use a kind context and a disposable GRAFT_TEST_S3_URI")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	var forwards sync.WaitGroup
	defer forwards.Wait()
	defer cancel()
	ns := "graft-loss-" + bson.NewObjectID().Hex()
	snap, err := openSnapshot(ctx, prefix+"/"+ns)
	if err != nil {
		t.Fatal(err)
	}
	command := func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "kubectl", append([]string{"--context", cluster, "--namespace", ns}, args...)...)
	}
	run := func(input string, args ...string) string {
		t.Helper()
		cmd := command(ctx, args...)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("kubectl %s: %v: %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("", "create", "namespace", ns)
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Minute)
		defer stop()
		if out, err := command(cleanup, "delete", "namespace", ns).CombinedOutput(); err != nil {
			t.Errorf("remove %s: %v: %s", ns, err, out)
		}
	})
	t.Logf("namespace %s, snapshot %s/%s", ns, prefix, ns)
	password := rand.Text()
	run("POSTGRES_PASSWORD="+password+"\n", "create", "secret", "generic", "graft-connections", "--from-env-file=/dev/stdin")
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	postgres := read("deploy/tilt-postgres.yaml")
	source, _, ok := strings.Cut(read("deploy/tilt-source.yaml"), "---\napiVersion: batch/v1")
	if !ok || !strings.Contains(postgres, "emptyDir: {}") {
		t.Fatal("expected disposable Tilt manifests")
	}
	target := strings.ReplaceAll(postgres, "DB_NAME", "graft-target")
	run(strings.ReplaceAll(postgres, "DB_NAME", "graft-backend"), "create", "-f", "-")
	run(target, "apply", "-f", "-")
	run(source, "create", "-f", "-")
	forward := func(deployment, port string) string {
		t.Helper()
		run("", "rollout", "status", "deployment/"+deployment, "--timeout=2m")
		cmd := command(ctx, "port-forward", "--address=127.0.0.1", "deployment/"+deployment, ":"+port)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		reader := bufio.NewReader(stdout)
		line, err := reader.ReadString('\n')
		forwards.Go(func() {
			// A pod restart or cancellation ends the tunnel.
			_, _ = io.Copy(io.Discard, reader)
			_ = cmd.Wait()
		})
		addr, _, ok := strings.Cut(strings.TrimPrefix(line, "Forwarding from "), " -> ")
		host, _, parseErr := net.SplitHostPort(addr)
		if err != nil || !ok || parseErr != nil || host != "127.0.0.1" {
			t.Fatalf("port-forward %s: %q %v", deployment, line, err)
		}
		return addr
	}
	connect := func() *pgx.Conn {
		url := "postgres://postgres:" + password + "@" + forward("graft-target", "5432") + "/postgres?sslmode=disable"
		t.Setenv("DATABASE_URL", url)
		db, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	systemID := func(db *pgx.Conn) string {
		var id string
		var empty bool
		if err := db.QueryRow(ctx, "SELECT system_identifier::text,to_regclass('public.orders') IS NULL AND to_regclass('public.graft_checkpoints') IS NULL FROM pg_control_system()").Scan(&id, &empty); err != nil || !empty {
			t.Fatalf("expected a fresh database: %v", err)
		}
		return id
	}
	const rows = 200_000
	fingerprint := func(db *pgx.Conn) string {
		sum := sha256.New()
		tag, err := db.PgConn().CopyTo(ctx, sum, "COPY (SELECT id,raw_bson,document::text,qty FROM public.orders ORDER BY id) TO STDOUT (FORMAT binary)")
		if err != nil || tag.RowsAffected() != rows {
			t.Fatalf("expected %d rows: %v %v", rows, tag, err)
		}
		return fmt.Sprintf("%x", sum.Sum(nil))
	}
	for _, key := range []string{"GRAFT_WORKERS", "GRAFT_PARTITIONS"} {
		t.Setenv(key, "1")
	}
	for _, key := range []string{"GRAFT_SOURCE_PG", "GRAFT_ROLE", "GRAFT_READER", "GRAFT_RUN_ID"} {
		t.Setenv(key, "")
	}
	t.Setenv("GRAFT_BATCH_ROWS", "2000")
	run("", "rollout", "status", "deployment/graft-backend", "--timeout=2m")
	t.Setenv("FERRETDB_URI", "mongodb://postgres:"+password+"@"+forward("ferretdb", "27017")+"/?authMechanism=PLAIN")
	before := connect()
	defer func() {
		if err := before.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	first := systemID(before)
	// Deployment readiness can precede Service routing inside the cluster.
	ready, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	for {
		probe := command(ready, "exec", "deployment/graft-target", "--", "pg_isready", "-h", "graft-backend", "-U", "postgres")
		if err := probe.Run(); err == nil {
			break
		}
		select {
		case <-ready.Done():
			t.Fatal("graft-backend Service did not become reachable")
		case <-time.After(time.Second):
		}
	}
	seed := exec.CommandContext(ctx, "go", "run", "./deploy/seed", "-bulk-orders", fmt.Sprint(rows))
	if out, err := seed.CombinedOutput(); err != nil {
		t.Fatalf("seed: %v: %s", err, out)
	}
	if _, _, err := migrate(ctx, "shop", "partorders", "orders", "qty:bigint"); err != nil {
		t.Fatal(err)
	}
	want := fingerprint(before)
	if err := snap.stage(ctx, "shop", "partorders"); err != nil {
		t.Fatal(err)
	}
	t.Logf("original %s, digest %s", first, want)
	if err := before.Close(ctx); err != nil {
		t.Fatal(err)
	}
	run("", "delete", "deployment", "ferretdb", "graft-backend", "graft-target", "--cascade=foreground", "--timeout=2m")
	if pods := run("", "get", "pods", "-o", "name"); pods != "" {
		t.Fatalf("database pods remain: %s", pods)
	}
	t.Setenv("FERRETDB_URI", "")
	run(target, "apply", "-f", "-")
	after := connect()
	defer func() {
		if err := after.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	second := systemID(after)
	if first == second {
		t.Fatal("original database survived")
	}
	t.Setenv("GRAFT_PARTITIONS", "8")
	t.Setenv("GRAFT_S3_DOWNLOADS", "4")
	if err := snap.restore(ctx, "orders", []string{"qty:bigint"}); err != nil {
		t.Fatal(err)
	}
	if got := fingerprint(after); got != want {
		t.Fatalf("restored digest %s, want %s", got, want)
	}
	t.Logf("replacement %s matched %d rows with FerretDB offline", second, rows)
}
