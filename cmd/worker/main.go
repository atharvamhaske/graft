package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/atharvamhaske/graft-agent/internal/trial"
	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

//go:embed fault.sql
var faultSQL string

const total = 1000

func main() {
	if len(os.Args) != 2 {
		fail(errors.New("usage: worker seed|fault|verify"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	start := time.Now()
	report, err := run(ctx, os.Args[1])
	if err != nil {
		fail(err)
	}
	report.Millis = time.Since(start).Milliseconds()
	if err = json.NewEncoder(os.Stdout).Encode(report); err != nil {
		fail(err)
	}
}

func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }

func local(raw, scheme string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != scheme || !net.ParseIP(u.Hostname()).IsLoopback() || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Port() == "" {
		return false
	}
	if scheme == "postgres" {
		return u.Path == "/pilot" && (u.User == nil || u.User.String() == "postgres")
	}
	return scheme == "mongodb" && u.User == nil && u.Path == ""
}

func run(ctx context.Context, phase string) (trial.Evidence, error) {
	r := trial.Evidence{Phase: phase}
	pg, uri := os.Getenv("DATABASE_URL"), os.Getenv("FERRETDB_URI")
	if !local(pg, "postgres") || !local(uri, "mongodb") {
		return r, errors.New("only local, credential-free pilot fixtures are allowed")
	}
	db, err := pgx.Connect(ctx, pg+"?sslmode=disable")
	if err != nil {
		return r, err
	}
	defer db.Close(ctx)
	var clean bool
	err = db.QueryRow(ctx, `SELECT current_database()='pilot' AND NOT EXISTS (SELECT FROM pg_class WHERE relnamespace='public'::regnamespace AND relkind IN ('r','p'))`).Scan(&clean)
	if err != nil {
		return r, err
	}
	if !clean {
		return r, errors.New("expected empty pilot destination")
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return r, err
	}
	defer client.Disconnect(ctx)
	orders := client.Database("pilot_fixture").Collection("orders")
	if phase == "seed" {
		docs := make([]any, total)
		for i := range docs {
			docs[i] = bson.D{{Key: "_id", Value: int32(i)}, {Key: "customer", Value: fmt.Sprintf("order-%04d", i)}, {Key: "qty", Value: int32(3)}}
		}
		if _, err = orders.InsertMany(ctx, docs); err != nil {
			return r, err
		}
	}
	n, err := orders.CountDocuments(ctx, bson.D{})
	if err != nil {
		return r, err
	}
	if n != total {
		return r, fmt.Errorf("unexpected fixture size %d", n)
	}
	r.Rows = int(n)
	switch phase {
	case "seed":
		_, err = db.Exec(ctx, "CREATE SCHEMA pilot_fixture")
		return r, err
	case "fault", "verify":
	default:
		return r, errors.New("unknown worker phase")
	}
	var marker bool
	if err = db.QueryRow(ctx, "SELECT to_regnamespace('pilot_fixture') IS NOT NULL AND NOT EXISTS (SELECT FROM pg_event_trigger)").Scan(&marker); err != nil {
		return r, err
	}
	if !marker {
		return r, errors.New("missing clean rehearsal marker")
	}
	path, err := os.Executable()
	if err != nil {
		return r, err
	}
	if phase == "fault" {
		if _, err = db.Exec(ctx, faultSQL); err != nil {
			return r, err
		}
	}
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(path), "graft"), "pilot_fixture", "orders", "pilot_orders", "customer:text", "qty:bigint")
	cmd.Env = []string{"FERRETDB_URI=" + uri, "DATABASE_URL=" + pg + "?sslmode=disable", "GRAFT_BATCH_ROWS=100", "GRAFT_WORKERS=4"}
	log, runErr := cmd.CombinedOutput()
	if err = db.QueryRow(ctx, "SELECT to_regclass('public.pilot_orders') IS NOT NULL").Scan(&r.Published); err != nil {
		return r, err
	}
	if phase == "fault" {
		const diagnostic = trial.Mismatch
		if runErr == nil || !strings.Contains(string(log), diagnostic) || r.Published {
			return r, fmt.Errorf("unexpected fault result %v published=%v: %s", runErr, r.Published, log)
		}
		var stage string
		if err = db.QueryRow(ctx, "SELECT stage FROM public.graft_checkpoints WHERE target='pilot_orders'").Scan(&stage); err != nil {
			return r, err
		}
		var qty int
		if err = db.QueryRow(ctx, "SELECT qty FROM "+pgx.Identifier{"public", stage}.Sanitize()+" WHERE customer='order-0042'").Scan(&qty); err != nil {
			return r, err
		}
		if qty != 4 {
			return r, errors.New("staged corruption was not observed")
		}
		var source struct {
			Qty int `bson:"qty"`
		}
		if err = orders.FindOne(ctx, bson.D{{Key: "_id", Value: int32(42)}}).Decode(&source); err != nil {
			return r, err
		}
		if source.Qty != 3 {
			return r, errors.New("unexpected source quantity")
		}
		r.Diff = &trial.Difference{Order: 42, Source: source.Qty, Staged: qty}
		r.Diagnosis = diagnostic
		return r, nil
	}
	if runErr != nil || !r.Published {
		return r, fmt.Errorf("copy failed %v: %s", runErr, log)
	}
	rows, err := db.Query(ctx, "SELECT raw_bson,customer,qty FROM public.pilot_orders ORDER BY customer")
	if err != nil {
		return r, err
	}
	defer rows.Close()
	cursor, err := orders.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return r, err
	}
	defer cursor.Close(ctx)
	h := sha256.New()
	r.Rows = 0
	for rows.Next() {
		var raw []byte
		var name string
		var qty int64
		if err = rows.Scan(&raw, &name, &qty); err != nil {
			return r, err
		}
		if !cursor.Next(ctx) || sha256.Sum256(cursor.Current) != sha256.Sum256(raw) || name != fmt.Sprintf("order-%04d", r.Rows) || qty != 3 {
			return r, fmt.Errorf("independent parity check failed at %d", r.Rows)
		}
		sum := sha256.Sum256(raw)
		h.Write(sum[:])
		r.Hashes = append(r.Hashes, sum[:]...)
		r.Rows++
	}
	if err = rows.Err(); err != nil {
		return r, err
	}
	if cursor.Next(ctx) || cursor.Err() != nil || r.Rows != total {
		return r, errors.New("fixture count mismatch")
	}
	r.Digest = fmt.Sprintf("%x", h.Sum(nil))
	return r, nil
}
