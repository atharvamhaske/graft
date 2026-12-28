package main

import (
	"flag"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

var compareOrders = flag.Int64("graft.compare-orders", 0, "compare graft and sling on this many seeded shop.partorders rows")

// Both CLIs read the same paused collection. Check their common columns outside the timer.
func TestCompareOrders(t *testing.T) {
	n := *compareOrders
	if n == 0 {
		t.Skip("set -graft.compare-orders to run the CLI comparison")
	}
	src, dst := os.Getenv("GRAFT_TEST_FERRETDB_URI"), os.Getenv("GRAFT_TEST_DATABASE_URL")
	if n < 0 || src == "" || dst == "" {
		t.Fatal("set both test database URLs and a positive order count")
	}
	for _, tool := range []string{"graft", "sling"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	home := t.TempDir()
	run := func(tool string) {
		t.Helper()
		name := "compare_" + bson.NewObjectID().Hex()
		table := pgx.Identifier{"public", name}.Sanitize()
		defer func() {
			if _, err := conn.Exec(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
				t.Error(err)
			}
		}()
		args := []string{"shop", "partorders", name, "_id:bigint", "customer:text", "qty:bigint", "paid:boolean"}
		env := []string{"FERRETDB_URI=" + src, "DATABASE_URL=" + dst}
		if tool == "sling" {
			args = []string{
				"run", "--src-conn", "SRC", "--src-stream", "shop.partorders",
				"--src-options", `{"flatten":true}`, "--tgt-conn", "TGT",
				"--tgt-object", "public." + name, "--mode", "full-refresh",
			}
			env = []string{"SRC=" + src, "TGT=" + dst, "SLING_SEND_TELEMETRY=false", "SLING_SHOW_PROGRESS=false", "SLING_HOME_DIR=" + home}
		}
		cmd := exec.CommandContext(ctx, tool, args...)
		cmd.Dir = home
		cmd.Env = append(env, "PATH="+os.Getenv("PATH"), "HOME="+home)
		start := time.Now()
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s failed for %s: %v", tool, table, err)
		}
		elapsed := time.Since(start)
		var ok bool
		err := conn.QueryRow(ctx, `SELECT count(*)=$1 AND count(DISTINCT _id)=$1 AND
 bool_and((_id>=0 AND _id<$1 AND customer='Ada' AND qty=_id::bigint+1 AND paid=(_id%2=0)) IS TRUE)
 FROM `+table, n).Scan(&ok)
		if err != nil {
			t.Fatalf("check %s output: %v", tool, err)
		}
		if !ok {
			t.Fatalf("%s mapped rows differ from the %d-order fixture", tool, n)
		}
		t.Logf("%s copied %d rows in %s (%.0f rows/s)", tool, n, elapsed, float64(n)/elapsed.Seconds())
	}
	for range 2 {
		run("graft")
		run("sling")
		run("sling")
		run("graft")
	}
}
