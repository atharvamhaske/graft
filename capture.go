package main

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

type captureMode int

const (
	captureStart captureMode = iota
	captureResume
	captureCleanup
)

type capture struct {
	conn                     *pgx.Conn
	source, journal, trigger string
	lock                     pgx.Tx
	function                 string
	keep                     bool
}

func openCapture(ctx context.Context, url, db, collection, role string) (*capture, error) {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, err
	}
	metadata := pgx.Identifier{db, "_ferretdb_database_metadata"}.Sanitize()
	var physical, owner string
	if err := conn.QueryRow(ctx, "SELECT _jsonb->>'table', current_user::text FROM "+metadata+" WHERE _jsonb->>'_id'=$1", collection).Scan(&physical, &owner); err != nil {
		conn.Close(context.Background())
		return nil, fmt.Errorf("resolve FerretDB collection: %w", err)
	}
	if owner != role {
		conn.Close(context.Background())
		return nil, fmt.Errorf("source PostgreSQL and FerretDB roles must match")
	}
	source := pgx.Identifier{db, physical}.Sanitize()
	if err := requireWAL(ctx, conn, source); err != nil {
		conn.Close(context.Background())
		return nil, fmt.Errorf("source: %w", err)
	}
	return &capture{conn: conn, source: source, keep: true}, nil
}

func (c *capture) count(ctx context.Context) (int64, error) {
	var count int64
	err := c.conn.QueryRow(ctx, "SELECT count(*) FROM "+c.source).Scan(&count)
	return count, err
}

func (c *capture) state(ctx context.Context, tx pgx.Tx) (present, active bool, err error) {
	// PostgreSQL tgtype bits for AFTER INSERT OR UPDATE OR DELETE FOR EACH ROW.
	const rowChanges = 1 | 4 | 8 | 16
	err = tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL, EXISTS (
 SELECT FROM pg_catalog.pg_trigger WHERE tgrelid=to_regclass($2) AND tgname=$3
 AND tgfoid=to_regprocedure($4) AND tgenabled IN ('O','A')
 AND tgtype=$5 AND tgqual IS NULL AND tgattr::text='')`, c.journal, c.source, c.trigger, c.function+"()", rowChanges).Scan(&present, &active)
	return
}

func (c *capture) start(ctx context.Context, durableID string, mode captureMode) error {
	name := "graft_changes_" + bson.NewObjectID().Hex()
	if durableID != "" {
		name = "graft_changes_" + durableID
	}
	c.trigger = name
	c.journal = pgx.Identifier{"public", name}.Sanitize()
	c.function = "pg_temp.graft_changed"
	if durableID != "" {
		if err := requireWAL(ctx, c.conn, c.journal); err != nil {
			return err
		}
		c.function = c.journal
	}
	keep := durableID != "" && mode != captureCleanup
	err := pgx.BeginFunc(ctx, c.conn, func(tx pgx.Tx) error {
		if durableID != "" {
			present, active, err := c.state(ctx, tx)
			if err != nil {
				return err
			}
			if mode == captureCleanup && !present && !active {
				keep = true
				return nil
			}
			if present && active {
				return nil
			}
			if present || active || mode != captureStart {
				return fmt.Errorf("missing or inconsistent capture %s", c.journal)
			}
		}
		_, err := tx.Exec(ctx, `CREATE TABLE `+c.journal+` (kind text, value text);
 CREATE FUNCTION `+c.function+`() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS $$
 DECLARE doc jsonb;
 BEGIN
 IF TG_OP='DELETE' THEN doc:=OLD._jsonb; ELSE doc:=NEW._jsonb; END IF;
 INSERT INTO `+c.journal+` VALUES (doc#>>'{$s,p,_id,t}',doc->>'_id');
 RETURN NULL;
 END $$;
 CREATE TRIGGER `+pgx.Identifier{c.trigger}.Sanitize()+` AFTER INSERT OR UPDATE OR DELETE ON `+c.source+`
 FOR EACH ROW EXECUTE FUNCTION `+c.function+`()`)
		return err
	})
	if err == nil {
		c.keep = keep
	}
	return err
}

func (c *capture) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	defer c.conn.Close(context.Background())
	if c.lock != nil {
		if err := c.lock.Rollback(ctx); err != nil {
			return err
		}
	}
	if c.keep {
		return nil
	}
	_, err := c.conn.Exec(ctx, "DROP TRIGGER IF EXISTS "+pgx.Identifier{c.trigger}.Sanitize()+" ON "+c.source+"; DROP FUNCTION "+c.function+"(); DROP TABLE "+c.journal)
	return err
}

func changedID(kind, value string) (any, error) {
	switch kind {
	case "string":
		return value, nil
	case "int":
		n, err := strconv.ParseInt(value, 10, 32)
		return int32(n), err
	case "long":
		return strconv.ParseInt(value, 10, 64)
	case "objectId":
		return bson.ObjectIDFromHex(value)
	default:
		return nil, fmt.Errorf("unsupported changed _id type %q", kind)
	}
}

func (p copyPlan) reconcile(ctx context.Context, tx pgx.Tx) error {
	c := p.changes
	lock, err := c.conn.Begin(ctx)
	if err != nil {
		return err
	}
	c.lock = lock
	if _, err := lock.Exec(ctx, "LOCK TABLE "+c.source+", "+c.journal+" IN SHARE MODE"); err != nil {
		return err
	}
	// The initial copy can run for hours. Recheck after locking both tables.
	if err := requireWAL(ctx, lock.Conn(), c.source, c.journal); err != nil {
		return fmt.Errorf("source cutover: %w", err)
	}
	present, active, err := c.state(ctx, lock)
	if err != nil {
		return err
	}
	if !present || !active {
		return fmt.Errorf("missing or inconsistent capture %s", c.journal)
	}
	rows, err := lock.Query(ctx, "SELECT DISTINCT kind,value FROM "+c.journal)
	if err != nil {
		return err
	}
	defer rows.Close()
	encoder := newRowEncoder()
	changed := false
	for {
		ids := make(bson.A, 0, 512)
		keys := make([][]byte, 0, cap(ids))
		for len(ids) < cap(ids) && rows.Next() {
			var kind, value string
			if err := rows.Scan(&kind, &value); err != nil {
				return err
			}
			id, err := changedID(kind, value)
			if err != nil {
				return err
			}
			typ, raw, err := bson.MarshalValue(id)
			if err != nil {
				return err
			}
			keys = append(keys, append([]byte{byte(typ)}, raw...))
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) == 0 {
			if p.direct && changed {
				return p.replayDirect(ctx, tx, encoder)
			}
			return nil
		}
		if _, err := tx.Exec(ctx, "DELETE FROM "+p.table.Sanitize()+" WHERE id=ANY($1::bytea[])", keys); err != nil {
			return err
		}
		if p.direct {
			changed = true
			continue
		}
		cursor, err := p.coll.Find(ctx, bson.M{"_id": bson.M{"$in": ids}})
		if err != nil {
			return err
		}
		_, err = tx.CopyFrom(ctx, p.table, p.fields, pgx.CopyFromFunc(func() ([]any, error) {
			if !cursor.Next(ctx) {
				return nil, cursor.Err()
			}
			return encoder.documentRow(cursor.Current, p.cols...)
		}))
		cursor.Close(ctx)
		if err != nil {
			return err
		}
	}
}

// Delete all old typed keys before loading one current version per storage key.
// An ID can be deleted and reinserted with a different BSON integer width.
func (p copyPlan) replayDirect(ctx context.Context, tx pgx.Tx, encoder *rowEncoder) error {
	c := p.changes
	rows, err := c.lock.Query(ctx, `SELECT s._jsonb FROM `+c.source+` s JOIN (
 SELECT DISTINCT CASE WHEN kind IN ('int','long') THEN to_jsonb(value::bigint)
 ELSE to_jsonb(value) END AS id FROM `+c.journal+`
 ) changed ON s._jsonb->'_id'=changed.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	_, err = tx.CopyFrom(ctx, p.table, p.fields, pgx.CopyFromFunc(func() ([]any, error) {
		if !rows.Next() {
			return nil, rows.Err()
		}
		raw, err := storedBSON(rows.RawValues()[0])
		if err != nil {
			return nil, err
		}
		return encoder.documentRow(raw, p.cols...)
	}))
	return err
}
