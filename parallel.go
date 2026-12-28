package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/sync/errgroup"
)

type idRange struct {
	number             int
	lower, upper, last []byte
	copied             int64
	done               bool
	rows, size         int64
}

func (p copyPlan) rangePlan(ctx context.Context, conn *pgx.Conn, target string, workers int, expected, copied int64) ([]idRange, error) {
	_, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.graft_ranges (
 target text REFERENCES public.graft_checkpoints(target) ON DELETE CASCADE,
 part integer, lower_id bytea, upper_id bytea, last_id bytea, copied bigint NOT NULL DEFAULT 0,
 done boolean NOT NULL DEFAULT false, PRIMARY KEY(target,part))`)
	if err != nil {
		return nil, err
	}
	rows, err := conn.Query(ctx, "SELECT r.part,r.lower_id,r.upper_id,r.last_id,r.copied,r.done,c.copied FROM public.graft_ranges r JOIN public.graft_checkpoints c USING(target) WHERE target=$1 ORDER BY part", target)
	if err != nil {
		return nil, err
	}
	parts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (idRange, error) {
		var r idRange
		err := row.Scan(&r.number, &r.lower, &r.upper, &r.last, &r.copied, &r.done, &copied)
		return r, err
	})
	if err != nil {
		return nil, err
	}
	if len(parts) > 0 || copied > 0 {
		var total int64
		for _, r := range parts {
			total += r.copied
		}
		if len(parts) > workers || total != copied {
			return nil, fmt.Errorf("inconsistent range checkpoints for %q", target)
		}
		return parts, nil
	}
	stride := max(int64(1), (expected-1)/int64(workers)+1)
	if p.changes != nil {
		parts, err = p.changes.backendRanges(ctx, workers, stride, p.direct)
	} else {
		parts, err = scanRanges(ctx, p.coll, workers, stride)
	}
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		for _, r := range parts {
			if _, err := tx.Exec(ctx, "INSERT INTO public.graft_ranges(target,part,lower_id,upper_id) VALUES($1,$2,$3,$4)", target, r.number, r.lower, r.upper); err != nil {
				return err
			}
		}
		return nil
	})
	return parts, err
}

func scanRanges(ctx context.Context, coll *mongo.Collection, workers int, stride int64) ([]idRange, error) {
	cursor, err := coll.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).SetProjection(bson.M{"_id": 1}))
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	parts := []idRange{{}}
	var kind bson.Type
	for i := int64(0); cursor.Next(ctx); i++ {
		id, err := cursor.Current.LookupErr("_id")
		if err != nil {
			return nil, err
		}
		if kind != 0 && id.Type != kind {
			return nil, fmt.Errorf("parallel copy requires a single _id type")
		}
		kind = id.Type
		if i > 0 && i%stride == 0 && len(parts) < workers {
			key := append([]byte{byte(kind)}, id.Value...)
			parts[len(parts)-1].upper = key
			parts = append(parts, idRange{number: len(parts), lower: key})
		}
	}
	if err := cursor.Err(); err != nil {
		return nil, err
	}
	return parts, nil
}

// Use the same FerretDB storage layout as the change journal. Only split keys cross the wire.
func (c *capture) backendRanges(ctx context.Context, workers int, stride int64, direct bool) ([]idRange, error) {
	rows, err := c.conn.Query(ctx, `SELECT kind, array_agg(value ORDER BY pos)
 FILTER (WHERE pos>0 AND pos%$1=0 AND pos/$1<$2)
 FROM (SELECT _jsonb#>>'{$s,p,_id,t}' AS kind, _jsonb->>'_id' AS value,
 row_number() OVER (ORDER BY _jsonb->'_id')-1 AS pos FROM `+c.source+`) ranked
 GROUP BY kind`, stride, workers)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var kind string
	var values []string
	if rows.Next() {
		if err := rows.Scan(&kind, &values); err != nil {
			return nil, err
		}
		if rows.Next() {
			return nil, fmt.Errorf("parallel copy requires a single _id type")
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if kind == "string" && !direct {
		slices.Sort(values)
	}
	parts := []idRange{{}}
	for _, value := range values {
		id, err := changedID(kind, value)
		if err != nil {
			return nil, err
		}
		typ, raw, err := bson.MarshalValue(id)
		if err != nil {
			return nil, err
		}
		key := append([]byte{byte(typ)}, raw...)
		parts[len(parts)-1].upper = key
		parts = append(parts, idRange{number: len(parts), lower: key})
	}
	return parts, nil
}

type idBound struct {
	op    string
	value bson.RawValue
}

func (r *idRange) bounds() ([]idBound, error) {
	var bounds []idBound
	op, lower := "$gte", r.lower
	if r.copied > 0 {
		if len(r.last) == 0 {
			return nil, fmt.Errorf("missing range checkpoint")
		}
		op, lower = "$gt", r.last
	}
	for _, bound := range []struct {
		op  string
		key []byte
	}{{op, lower}, {"$lt", r.upper}} {
		if len(bound.key) == 0 {
			continue
		}
		v := bson.RawValue{Type: bson.Type(bound.key[0]), Value: bound.key[1:]}
		if err := v.Validate(); err != nil {
			return nil, err
		}
		bounds = append(bounds, idBound{bound.op, v})
	}
	return bounds, nil
}

func (r *idRange) filter() (bson.D, error) {
	bounds, err := r.bounds()
	if err != nil {
		return nil, err
	}
	if len(bounds) == 0 {
		return bson.D{}, nil
	}
	ops := bson.D{}
	for _, b := range bounds {
		ops = append(ops, bson.E{Key: b.op, Value: b.value})
	}
	return bson.D{{Key: "_id", Value: ops}}, nil
}

type copyPlan struct {
	direct  bool
	changes *capture
	coll    *mongo.Collection
	table   pgx.Identifier
	fields  []string
	cols    []column
	batch   int64
}

func (p copyPlan) parallel(ctx context.Context, conn *pgx.Conn, target string, workers int, expected, copied int64) (int64, int64, error) {
	parts, err := p.rangePlan(ctx, conn, target, workers, expected, copied)
	if err != nil {
		return 0, 0, err
	}
	group, ctx := errgroup.WithContext(ctx)
	for i := range parts {
		r := &parts[i]
		if r.done {
			continue
		}
		config := conn.Config()
		group.Go(func() error {
			worker, err := pgx.ConnectConfig(ctx, config)
			if err != nil {
				return err
			}
			defer worker.Close(context.Background())
			return p.copyRange(ctx, worker, target, r)
		})
	}
	if err := group.Wait(); err != nil {
		return 0, 0, err
	}
	var count, size int64
	for _, r := range parts {
		count += r.rows
		size += r.size
	}
	return count, size, nil
}

func (p copyPlan) copyRange(ctx context.Context, worker *pgx.Conn, target string, r *idRange) error {
	cursor, err := p.open(ctx, *r)
	if err != nil {
		return err
	}
	defer cursor.close(context.Background())
	scan := batchScan{cursor: cursor, encoder: newRowEncoder()}
	if len(r.last) > 0 {
		scan.kind = bson.Type(r.last[0])
	}
	for !r.done {
		err = pgx.BeginFunc(ctx, worker, func(tx pgx.Tx) error {
			n, key, err := scan.copy(ctx, tx, p)
			if err != nil {
				return err
			}
			if n > 0 {
				r.last = key
			}
			tag, err := tx.Exec(ctx, `UPDATE public.graft_ranges SET copied=copied+$3,last_id=$4,done=$5
 WHERE target=$1 AND part=$2 AND copied=$6 AND NOT done`, target, r.number, n, r.last, scan.done, r.copied+r.rows)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return fmt.Errorf("stale checkpoint for range %d", r.number)
			}
			if n > 0 {
				if _, err := tx.Exec(ctx, "UPDATE public.graft_checkpoints SET copied=copied+$2,last_id=$3 WHERE target=$1", target, n, key); err != nil {
					return err
				}
			}
			r.rows += n
			r.done = scan.done
			return nil
		})
		if err != nil {
			return fmt.Errorf("range %d: %w", r.number, err)
		}
	}
	r.size = scan.size
	return nil
}
