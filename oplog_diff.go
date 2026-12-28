package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type objectDiff struct {
	values, nested map[string]jsontext.Value
	deleted        []string
}

func parseObjectDiff(groups map[string]jsontext.Value) (objectDiff, error) {
	var d objectDiff
	d.values = make(map[string]jsontext.Value)
	d.nested = make(map[string]jsontext.Value)
	seen := map[string]bool{}
	for op, group := range groups {
		var fields map[string]jsontext.Value
		switch op {
		case "i", "u", "d":
			if err := json.Unmarshal(group, &fields); err != nil || len(fields) == 0 {
				return d, fmt.Errorf("invalid %q diff", op)
			}
		default:
			name, ok := strings.CutPrefix(op, "s")
			if !ok {
				return d, fmt.Errorf("unsupported diff %q", op)
			}
			fields = map[string]jsontext.Value{name: group}
		}
		for name, value := range fields {
			if seen[name] || strings.IndexByte(name, 0) >= 0 {
				return d, fmt.Errorf("invalid or repeated field %q", name)
			}
			seen[name] = true
			switch op {
			case "d":
				if string(value) != "false" {
					return d, fmt.Errorf("invalid unset for %q", name)
				}
				d.deleted = append(d.deleted, name)
			case "i", "u":
				d.values[name] = value
			default:
				d.nested[name] = value
			}
		}
	}
	if len(seen) == 0 {
		return d, fmt.Errorf("empty update")
	}
	slices.Sort(d.deleted)
	return d, nil
}

func sqlText(s string) string { return "E'" + sqlEscape.Replace(s) + "'" }

// Read children from the original row. Each sibling can change only once.
// A failed shape guard makes RETURNING yield no row, stopping psql before commit.
func nestedSQL(src string, raw jsontext.Value, guards *[]string, depth int) (string, error) {
	if depth > 100 {
		return "", fmt.Errorf("diff exceeds BSON nesting limit")
	}
	var groups map[string]jsontext.Value
	if err := json.Unmarshal(raw, &groups); err != nil {
		return "", err
	}
	if groups["a"] != nil {
		return arraySQL(src, groups, guards, depth)
	}
	d, err := parseObjectDiff(groups)
	if err != nil {
		return "", err
	}
	*guards = append(*guards, "jsonb_typeof("+src+")='object'")
	expr := src
	if len(d.deleted) > 0 {
		for i, name := range d.deleted {
			d.deleted[i] = sqlText(name)
		}
		expr = "(" + expr + " - ARRAY[" + strings.Join(d.deleted, ",") + "])"
	}
	if len(d.values) > 0 {
		values, err := json.Marshal(d.values, json.Deterministic(true))
		if err != nil {
			return "", err
		}
		expr = "(" + expr + " || " + sqlText(string(values)) + "::jsonb)"
	}
	for _, name := range slices.Sorted(maps.Keys(d.nested)) {
		key := sqlText(name)
		child, err := nestedSQL("("+src+"->"+key+")", d.nested[name], guards, depth+1)
		if err != nil {
			return "", err
		}
		expr = "jsonb_set(" + expr + ",ARRAY[" + key + "]," + child + ",false)"
	}
	return expr, nil
}

func arrayIndex(s string) (int, error) {
	// Even with null elements, 2^21 indexed BSON entries exceed 16 MiB.
	n, err := strconv.ParseUint(s, 10, 21)
	if err != nil || strconv.Itoa(int(n)) != s {
		return 0, fmt.Errorf("invalid array index %q", s)
	}
	return int(n), nil
}

func arraySQL(src string, groups map[string]jsontext.Value, guards *[]string, depth int) (string, error) {
	if string(groups["a"]) != "true" || len(groups) < 2 {
		return "", fmt.Errorf("invalid array diff")
	}
	*guards = append(*guards, "jsonb_typeof("+src+")='array'")
	filter := ""
	size := -1
	if limit, ok := groups["l"]; ok {
		var err error
		size, err = arrayIndex(string(limit))
		if err != nil {
			return "", err
		}
		*guards = append(*guards, "jsonb_array_length("+src+")>="+strconv.Itoa(size))
		filter = " WHERE pos<=" + strconv.Itoa(size)
	}
	changes := map[int]string{}
	values := map[string]jsontext.Value{}
	last := -1
	for op, value := range groups {
		if op == "a" || op == "l" {
			continue
		}
		if len(op) < 2 || (op[0] != 's' && op[0] != 'u') {
			return "", fmt.Errorf("invalid array operation %q", op)
		}
		i, err := arrayIndex(op[1:])
		if err != nil || changes[i] != "" || values[op[1:]] != nil || (size >= 0 && i >= size) {
			return "", fmt.Errorf("invalid or repeated array change %q", op)
		}
		last = max(last, i)
		if op[0] == 'u' {
			values[op[1:]] = value
			continue
		}
		changes[i], err = nestedSQL("("+src+"->"+op[1:]+")", value, guards, depth+1)
		if err != nil {
			return "", err
		}
	}
	// ROWS FROM pads the shorter input with NULLs for sparse writes.
	// Stream the array once to avoid decompressing it for every index.
	item := "element"
	if len(values) > 0 {
		patch, err := json.Marshal(values, json.Deterministic(true))
		if err != nil {
			return "", err
		}
		item = "coalesce(" + sqlText(string(patch)) + "::jsonb->((pos-1)::text)," + item + ")"
	}
	if len(changes) > 0 {
		var cases strings.Builder
		cases.WriteString("CASE pos-1")
		for _, i := range slices.Sorted(maps.Keys(changes)) {
			fmt.Fprintf(&cases, " WHEN %d THEN %s", i, changes[i])
		}
		item = cases.String() + " ELSE " + item + " END"
	}
	return fmt.Sprintf("(SELECT coalesce(jsonb_agg(%s ORDER BY pos),'[]'::jsonb) "+
		"FROM ROWS FROM (jsonb_array_elements(%s),generate_series(0,%d)) "+
		"WITH ORDINALITY AS entries(element,padding,pos)%s)", item, src, last, filter), nil
}
