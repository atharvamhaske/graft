package main

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

type oplogEntry struct {
	Op        string                    `json:"op"`
	Namespace string                    `json:"ns"`
	Object    map[string]jsontext.Value `json:"o"`
	Selector  map[string]jsontext.Value `json:"o2"`
}

type oplogTable struct {
	name  string
	types map[string]string
}

func oplogSQL(ctx context.Context, input io.Reader, output io.Writer) error {
	dec := jsontext.NewDecoder(input)
	token, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if token.Kind() != '[' {
		return fmt.Errorf("expected a JSON array of oplog events")
	}
	out := bufio.NewWriterSize(output, 64<<10)
	if _, err := io.WriteString(out, sqlPreamble); err != nil {
		return err
	}
	tables := map[string]*oplogTable{}
	for n := 1; dec.PeekKind() != ']'; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var e oplogEntry
		if err := json.UnmarshalDecode(dec, &e); err != nil {
			return fmt.Errorf("event %d: %w", n, err)
		}
		if err := e.write(out, tables); err != nil {
			return fmt.Errorf("event %d (%s): %w", n, e.Namespace, err)
		}
	}
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return fmt.Errorf("unexpected data after oplog array")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := io.WriteString(out, "COMMIT;\n"); err != nil {
		return err
	}
	return out.Flush()
}

func oplogName(name string) bool {
	return validIdentifier(name) && !strings.ContainsAny(name, "\r\n")
}

var sqlEscape = strings.NewReplacer("\\", "\\\\", "'", "''", "\r", "\\r", "\n", "\\n")

func oplogValue(raw jsontext.Value) (kind, literal string, err error) {
	switch raw.Kind() {
	case 'n':
		return "", "NULL", nil
	case '0':
		return "numeric", string(raw), nil
	case 't', 'f':
		return "boolean", string(raw), nil
	case '"':
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", "", err
		}
		if strings.IndexByte(text, 0) >= 0 {
			return "", "", fmt.Errorf("PostgreSQL text cannot contain a zero byte")
		}
		return "text", "E'" + sqlEscape.Replace(text) + "'", nil
	case '[', '{':
		return "jsonb", "E'" + sqlEscape.Replace(string(raw)) + "'::jsonb", nil
	default:
		return "", "", fmt.Errorf("missing value")
	}
}

func (e oplogEntry) changes() (map[string]jsontext.Value, error) {
	if len(e.Object) != 2 || string(e.Object["$v"]) != "2" {
		return nil, fmt.Errorf("expected a version 2 update diff")
	}
	var diff map[string]map[string]jsontext.Value
	if err := json.Unmarshal(e.Object["diff"], &diff); err != nil {
		return nil, err
	}
	fields := make(map[string]jsontext.Value)
	for op, values := range diff {
		if op != "i" && op != "u" && op != "d" {
			return nil, fmt.Errorf("unsupported diff %q", op)
		}
		for name, raw := range values {
			if name == "_id" || fields[name] != nil {
				return nil, fmt.Errorf("invalid or repeated update field %q", name)
			}
			if op == "d" {
				if string(raw) != "false" {
					return nil, fmt.Errorf("invalid unset for %q", name)
				}
				raw = jsontext.Value("null")
			}
			fields[name] = raw
		}
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("empty update")
	}
	return fields, nil
}

func (e oplogEntry) write(out io.Writer, tables map[string]*oplogTable) error {
	var fields map[string]jsontext.Value
	var id jsontext.Value
	switch e.Op {
	case "i":
		id = e.Object["_id"]
		fields = e.Object
		delete(fields, "_id")
	case "u":
		if len(e.Selector) != 1 {
			return fmt.Errorf("expected an _id selector")
		}
		id = e.Selector["_id"]
		var err error
		fields, err = e.changes()
		if err != nil {
			return err
		}
	case "d":
		if len(e.Object) != 1 {
			return fmt.Errorf("expected a delete by _id")
		}
		id = e.Object["_id"]
	default:
		return fmt.Errorf("unsupported operation %q", e.Op)
	}
	kind, key, err := oplogValue(id)
	if err != nil || kind == "" || id.Kind() == '[' {
		return fmt.Errorf("invalid _id")
	}
	table := tables[e.Namespace]
	var stmt strings.Builder
	if table == nil {
		schema, name, ok := strings.Cut(e.Namespace, ".")
		if !ok || !oplogName(schema) || !oplogName(name) || strings.HasPrefix(schema, "pg_") {
			return fmt.Errorf("invalid namespace")
		}
		if e.Op != "i" {
			return fmt.Errorf("first event for a table must be an insert")
		}
		table = &oplogTable{pgx.Identifier{schema, name}.Sanitize(), map[string]string{"_id": kind}}
		tables[e.Namespace] = table
		fmt.Fprintf(&stmt, "CREATE SCHEMA IF NOT EXISTS %s;\nCREATE TABLE %s (_id %s PRIMARY KEY);\n", pgx.Identifier{schema}.Sanitize(), table.name, kind)
	}
	if table.types["_id"] != kind {
		return fmt.Errorf("_id type changed")
	}
	var names, values, sets []string
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		if !oplogName(field) {
			return fmt.Errorf("invalid column name")
		}
		column := pgx.Identifier{field}.Sanitize()
		t, value, err := oplogValue(fields[field])
		if err != nil {
			return err
		}
		if old, exists := table.types[field]; !exists {
			if t == "" {
				t = "jsonb"
			}
			table.types[field] = t
			fmt.Fprintf(&stmt, "ALTER TABLE %s ADD COLUMN %s %s;\n", table.name, column, t)
		} else if old == "jsonb" && t != "" {
			value = "E'" + sqlEscape.Replace(string(fields[field])) + "'::jsonb"
		} else if t != "" && old != t {
			return fmt.Errorf("column %q changed type from %s to %s", field, old, t)
		}
		if e.Op == "i" {
			names = append(names, column)
			values = append(values, value)
		} else {
			sets = append(sets, column+"="+value)
		}
	}
	switch e.Op {
	case "i":
		names = append(names, "_id")
		values = append(values, key)
		fmt.Fprintf(&stmt, "INSERT INTO %s (%s) VALUES (%s);\n", table.name, strings.Join(names, ", "), strings.Join(values, ", "))
	case "u":
		fmt.Fprintf(&stmt, "UPDATE %s SET %s WHERE _id=%s RETURNING 1 AS graft_applied \\gset\n", table.name, strings.Join(sets, ", "), key)
	case "d":
		fmt.Fprintf(&stmt, "DELETE FROM %s WHERE _id=%s RETURNING 1 AS graft_applied \\gset\n", table.name, key)
	}
	_, err = io.WriteString(out, stmt.String())
	return err
}
