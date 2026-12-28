package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

const sqlPreamble = `\set ON_ERROR_STOP on
BEGIN;
SET LOCAL client_encoding = 'UTF8';
SET LOCAL search_path = pg_catalog;
DO $graft$
DECLARE problem text := CASE
` + unsafeWALCases + ` ELSE '' END;
BEGIN
 IF problem <> '' THEN RAISE EXCEPTION 'unsafe PostgreSQL WAL configuration: %', problem; END IF;
END $graft$;
`

func exportSQL(ctx context.Context, out io.Writer, db, collection, name string, specs []string) error {
	cols, err := parseColumns(specs)
	if err != nil {
		return err
	}
	if !validIdentifier(name) || strings.ContainsAny(name, "\r\n") {
		return fmt.Errorf("invalid SQL export table name")
	}
	for _, col := range cols {
		if strings.ContainsAny(col.name, "\r\n") {
			return fmt.Errorf("invalid SQL export column name")
		}
	}
	return readSnapshot(ctx, db, collection, false, func(ctx context.Context, cur sourceCursor, count int64) error {
		return writeSQL(ctx, out, cur, count, name, cols)
	})
}

// COPY text decodes backslashes before PostgreSQL parses bytea and JSON.
func appendCopyText(dst, text []byte) ([]byte, error) {
	for _, c := range text {
		switch c {
		case 0:
			return nil, fmt.Errorf("PostgreSQL text cannot contain a zero byte")
		case '\\':
			dst = append(dst, '\\', '\\')
		case '\t':
			dst = append(dst, '\\', 't')
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\r':
			dst = append(dst, '\\', 'r')
		default:
			dst = append(dst, c)
		}
	}
	return dst, nil
}

func copyLine(dst []byte, row []any) ([]byte, error) {
	var err error
	for i, value := range row {
		if i > 0 {
			dst = append(dst, '\t')
		}
		switch v := value.(type) {
		case nil:
			dst = append(dst, '\\', 'N')
		case []byte:
			if i == 1 {
				dst, err = appendCopyText(dst, v)
			} else {
				dst = append(dst, '\\', '\\', 'x')
				dst = hex.AppendEncode(dst, v)
			}
		case string:
			dst, err = appendCopyText(dst, []byte(v))
		case bool:
			dst = strconv.AppendBool(dst, v)
		case int64:
			dst = strconv.AppendInt(dst, v, 10)
		case float64:
			dst = strconv.AppendFloat(dst, v, 'g', -1, 64)
		default:
			return nil, fmt.Errorf("unsupported SQL export value %T", v)
		}
		if err != nil {
			return nil, err
		}
	}
	return append(dst, '\n'), nil
}

func writeSQL(ctx context.Context, out io.Writer, cur sourceCursor, count int64, name string, cols []column) error {
	buf := bufio.NewWriterSize(out, 64<<10)
	table := pgx.Identifier{"public", name}.Sanitize()
	_, schema := copySchema(cols, 1)
	if _, err := buf.WriteString(sqlPreamble); err != nil {
		return err
	}
	_, err := fmt.Fprintf(buf, `CREATE TABLE %s%s;
COPY %s FROM stdin;
`, table, schema.columns, table)
	if err != nil {
		return err
	}
	encoder := newRowEncoder()
	var line []byte
	var rows int64
	for {
		raw, err := cur.next(ctx)
		if err != nil {
			return err
		}
		if raw == nil {
			break
		}
		row, err := encoder.documentRow(raw, cols...)
		if err != nil {
			return fmt.Errorf("row %d: %w", rows+1, err)
		}
		line, err = copyLine(line[:0], row)
		if err != nil {
			return fmt.Errorf("row %d: %w", rows+1, err)
		}
		if _, err := buf.Write(line); err != nil {
			return err
		}
		rows++
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if rows != count {
		return fmt.Errorf("read %d rows, expected %d", rows, count)
	}
	_, err = fmt.Fprintf(buf, `\.
CREATE TEMP TABLE graft_row_count (actual bigint CHECK (actual = %d)) ON COMMIT DROP;
INSERT INTO pg_temp.graft_row_count SELECT count(*) FROM %s;
COMMIT;
`, count, table)
	if err != nil {
		return err
	}
	return buf.Flush()
}
