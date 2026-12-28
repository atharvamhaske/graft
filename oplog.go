package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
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

// Consecutive inserts with the same table and columns can share one round trip.
type oplogWriter struct {
	*bufio.Writer
	head       string
	rows, size int
}

// bufio retains the first write error until the next checked write or Flush.
func (w *oplogWriter) endInsert() {
	if w.head != "" {
		_, _ = w.WriteString(";\n")
		w.head, w.rows, w.size = "", 0, 0
	}
}

func (w *oplogWriter) insert(head, values string) error {
	if w.head != head || w.rows == 1000 || w.size+len(values) > 1<<20 {
		w.endInsert()
	}
	if w.head == "" {
		w.head = head
		_, _ = w.WriteString(head)
	} else {
		_, _ = w.WriteString(",\n")
	}
	w.rows++
	w.size += len(values)
	_, err := w.WriteString(values)
	return err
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
	out := &oplogWriter{Writer: bufio.NewWriterSize(output, 64<<10)}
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
	out.endInsert()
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
		return "text", sqlText(text), nil
	case '[', '{':
		return "jsonb", sqlText(string(raw)) + "::jsonb", nil
	default:
		return "", "", fmt.Errorf("missing value")
	}
}

// jsonb discards object field order, which is part of a MongoDB document ID.
func oplogID(id jsontext.Value) (kind, literal string, err error) {
	if id.Kind() != '{' {
		return oplogValue(id)
	}
	if err := id.Format(); err != nil {
		return "", "", err
	}
	dec := jsontext.NewDecoder(bytes.NewReader(id))
	var key strings.Builder
	var start int64
	for {
		token, err := dec.ReadToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", "", err
		}
		if token.Kind() != '0' {
			continue
		}
		n := token.String()
		end := dec.InputOffset()
		key.Write(id[start : end-int64(len(n))])
		number, err := idNumber(n)
		if err != nil {
			return "", "", err
		}
		key.WriteString(number)
		start = end
	}
	key.Write(id[start:])
	return `text COLLATE "C"`, sqlText(key.String()), nil
}

// Keep equivalent numbers equal without rounding integer IDs through float64.
func idNumber(n string) (string, error) {
	unsigned, negative := strings.CutPrefix(n, "-")
	mantissa, power, hasPower := strings.Cut(strings.Replace(unsigned, "E", "e", 1), "e")
	var exponent int64
	if hasPower {
		var err error
		exponent, err = strconv.ParseInt(power, 10, 32)
		if err != nil {
			return "", err
		}
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0", nil
	}
	significant := strings.TrimRight(digits, "0")
	exponent += int64(len(digits) - len(significant) - len(fraction))
	if negative {
		significant = "-" + significant
	}
	if exponent == 0 {
		return significant, nil
	}
	return significant + "e" + strconv.FormatInt(exponent, 10), nil
}

func (e oplogEntry) write(out *oplogWriter, tables map[string]*oplogTable) error {
	var fields, nested map[string]jsontext.Value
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
		if len(e.Object) != 2 || string(e.Object["$v"]) != "2" {
			return fmt.Errorf("expected a version 2 update diff")
		}
		var groups map[string]jsontext.Value
		if err := json.Unmarshal(e.Object["diff"], &groups); err != nil {
			return err
		}
		diff, err := parseObjectDiff(groups)
		if err != nil {
			return err
		}
		fields, nested = diff.values, diff.nested
		for _, field := range diff.deleted {
			fields[field] = jsontext.Value("null")
		}
		if fields["_id"] != nil || nested["_id"] != nil {
			return fmt.Errorf("cannot update _id")
		}
	case "d":
		if len(e.Object) != 1 {
			return fmt.Errorf("expected a delete by _id")
		}
		id = e.Object["_id"]
	default:
		return fmt.Errorf("unsupported operation %q", e.Op)
	}
	kind, key, err := oplogID(id)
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
			value = sqlText(string(fields[field])) + "::jsonb"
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
	if stmt.Len() > 0 || e.Op != "i" {
		out.endInsert()
	}
	if stmt.Len() > 0 {
		if _, err := out.WriteString(stmt.String()); err != nil {
			return err
		}
	}
	switch e.Op {
	case "i":
		names = append(names, "_id")
		values = append(values, key)
		return out.insert("INSERT INTO "+table.name+" ("+strings.Join(names, ", ")+") VALUES ", "("+strings.Join(values, ", ")+")")
	case "u":
		var guards []string
		for _, field := range slices.Sorted(maps.Keys(nested)) {
			if table.types[field] != "jsonb" {
				return fmt.Errorf("nested change requires an existing jsonb column %q", field)
			}
			column := pgx.Identifier{field}.Sanitize()
			expr, err := nestedSQL("graft_row."+column, nested[field], &guards, 1)
			if err != nil {
				return fmt.Errorf("column %q: %w", field, err)
			}
			sets = append(sets, column+"="+expr)
		}
		if len(guards) > 0 {
			key += " AND " + strings.Join(guards, " AND ")
		}
		_, err = fmt.Fprintf(out, "UPDATE %s AS graft_row SET %s WHERE _id=%s RETURNING 1 AS graft_applied \\gset\n", table.name, strings.Join(sets, ", "), key)
	case "d":
		_, err = fmt.Fprintf(out, "DELETE FROM %s WHERE _id=%s RETURNING 1 AS graft_applied \\gset\n", table.name, key)
	}
	return err
}
