package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type storedSchema struct {
	Keys   []string              `json:"$k"`
	Fields map[string]storedType `json:"p"`
}

type storedType struct {
	Kind    string       `json:"t"`
	Object  storedSchema `json:"$s"`
	Items   []storedType `json:"i"`
	Subtype byte         `json:"s"`
	Options string       `json:"o"`
}

func storedBSON(data []byte) (bson.Raw, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	var schema storedSchema
	if err := json.Unmarshal(fields["$s"], &schema); err != nil {
		return nil, fmt.Errorf("FerretDB schema: %w", err)
	}
	delete(fields, "$s")
	doc, err := schema.document(fields)
	if err != nil {
		return nil, err
	}
	return bson.Marshal(doc)
}

func (s storedSchema) document(fields map[string]json.RawMessage) (bson.D, error) {
	if len(fields) != len(s.Keys) || len(s.Fields) != len(s.Keys) {
		return nil, fmt.Errorf("inconsistent FerretDB field metadata")
	}
	doc := make(bson.D, 0, len(fields))
	for _, key := range s.Keys {
		value, err := s.Fields[key].decode(fields[key])
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", key, err)
		}
		doc = append(doc, bson.E{Key: key, Value: value})
		delete(fields, key)
	}
	return doc, nil
}

func decodeJSON[T any](data []byte) (T, error) {
	var v T
	err := json.Unmarshal(data, &v)
	return v, err
}

func (t storedType) decode(data []byte) (any, error) {
	if bytes.Equal(data, []byte("null")) {
		if t.Kind == "null" {
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected null for %q", t.Kind)
	}
	switch t.Kind {
	case "int":
		return decodeJSON[int32](data)
	case "long":
		return decodeJSON[int64](data)
	case "double":
		return decodeJSON[float64](data)
	case "string":
		return decodeJSON[string](data)
	case "bool":
		return decodeJSON[bool](data)
	case "date":
		ms, err := decodeJSON[int64](data)
		return bson.DateTime(ms), err
	case "objectId":
		hex, err := decodeJSON[string](data)
		if err != nil {
			return nil, err
		}
		return bson.ObjectIDFromHex(hex)
	case "binData":
		b, err := decodeJSON[[]byte](data)
		return bson.Binary{Subtype: t.Subtype, Data: b}, err
	case "regex":
		pattern, err := decodeJSON[string](data)
		return bson.Regex{Pattern: pattern, Options: t.Options}, err
	case "timestamp":
		n, err := decodeJSON[uint64](data)
		return bson.Timestamp{T: uint32(n >> 32), I: uint32(n)}, err
	case "object":
		fields, err := decodeJSON[map[string]json.RawMessage](data)
		if err != nil {
			return nil, err
		}
		return t.Object.document(fields)
	case "array":
		items, err := decodeJSON[[]json.RawMessage](data)
		if err != nil {
			return nil, err
		}
		if len(items) != len(t.Items) {
			return nil, fmt.Errorf("inconsistent FerretDB array metadata")
		}
		a := make(bson.A, len(items))
		for i, item := range items {
			a[i], err = t.Items[i].decode(item)
			if err != nil {
				return nil, err
			}
		}
		return a, nil
	default:
		return nil, fmt.Errorf("unsupported FerretDB type %q", t.Kind)
	}
}

type sourceCursor struct {
	next  func(context.Context) (bson.Raw, error)
	close func(context.Context) error
}

func (p copyPlan) open(ctx context.Context, r idRange) (sourceCursor, error) {
	if !p.direct {
		filter, err := r.filter()
		if err != nil {
			return sourceCursor{}, err
		}
		find := options.Find()
		if p.batch > 0 {
			find.SetSort(bson.D{{Key: "_id", Value: 1}})
		}
		cur, err := p.coll.Find(ctx, filter, find)
		if err != nil {
			return sourceCursor{}, err
		}
		return sourceCursor{func(ctx context.Context) (bson.Raw, error) {
			if !cur.Next(ctx) {
				return nil, cur.Err()
			}
			return cur.Current, nil
		}, cur.Close}, nil
	}
	query := "SELECT _jsonb FROM " + p.changes.source + " WHERE true"
	var args []any
	bounds, err := r.bounds()
	if err != nil {
		return sourceCursor{}, err
	}
	for _, bound := range bounds {
		var id any
		if err := bound.value.Unmarshal(&id); err != nil {
			return sourceCursor{}, err
		}
		key, err := json.Marshal(id)
		if err != nil {
			return sourceCursor{}, err
		}
		args = append(args, string(key))
		op := map[string]string{"$gte": ">=", "$gt": ">", "$lt": "<"}[bound.op]
		query += " AND _jsonb->'_id' " + op + " $" + strconv.Itoa(len(args)) + "::jsonb"
	}
	if p.batch > 0 {
		query += " ORDER BY _jsonb->'_id'"
	}
	conn, err := pgx.ConnectConfig(ctx, p.changes.conn.Config())
	if err != nil {
		return sourceCursor{}, err
	}
	rows, err := conn.Query(ctx, query, args...)
	if err != nil {
		conn.Close(context.Background())
		return sourceCursor{}, err
	}
	return sourceCursor{func(context.Context) (bson.Raw, error) {
		if !rows.Next() {
			return nil, rows.Err()
		}
		return storedBSON(rows.RawValues()[0])
	}, conn.Close}, nil
}
