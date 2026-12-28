// Command scalecheck reconciles a completed indexed Job with archived benchmark output.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
)

type job struct {
	Metadata struct{ UID string }
	Spec     struct {
		CompletionMode string
		Completions    int64
		Template       struct {
			Spec struct {
				Containers []struct {
					Name string
					Args []string
				}
			}
		}
	}
	Status struct {
		FailedIndexes string
		Conditions    []struct{ Type, Status string }
	}
}

func check(j job, logs io.Reader) (int64, error) {
	var complete bool
	for _, c := range j.Status.Conditions {
		if c.Type == "Complete" && c.Status == "True" {
			complete = true
		}
	}
	count := j.Spec.Completions
	if !complete || j.Status.FailedIndexes != "" || j.Spec.CompletionMode != "Indexed" || j.Metadata.UID == "" || count < 1 {
		return 0, errors.New("expected a completed indexed Job with no failed indexes")
	}
	var size int64
	for _, c := range j.Spec.Template.Spec.Containers {
		if c.Name != "benchmark" {
			continue
		}
		for _, a := range c.Args {
			if value, ok := strings.CutPrefix(a, "-graft.shard-bytes="); ok {
				n, err := strconv.ParseInt(value, 10, 64)
				if err != nil || n <= 0 || n%1024 != 0 || size != 0 {
					return 0, errors.New("invalid or duplicate shard size")
				}
				size = n
			}
		}
	}
	if size == 0 || count > math.MaxInt64/size {
		return 0, errors.New("missing size or byte total overflows int64")
	}
	seen := map[int64]bool{}
	scan := bufio.NewScanner(logs)
	for scan.Scan() {
		_, line, ok := strings.Cut(scan.Text(), "graft-shard job=")
		if !ok {
			continue
		}
		var uid, elapsed string
		var index, n, rows int64
		if _, err := fmt.Sscanf(line, "%s index=%d verified_bytes=%d rows=%d migration=%s", &uid, &index, &n, &rows, &elapsed); err != nil {
			return 0, fmt.Errorf("invalid shard record: %w", err)
		}
		if uid != j.Metadata.UID || index < 0 || index >= count || n != size || rows != size/1024 {
			return 0, fmt.Errorf("unexpected result for job %q index %d: %d bytes, %d rows", uid, index, n, rows)
		}
		seen[index] = true
	}
	if err := scan.Err(); err != nil {
		return 0, err
	}
	if int64(len(seen)) != count {
		return 0, fmt.Errorf("verified %d of %d indexes", len(seen), count)
	}
	return size * count, nil
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatal("usage: scalecheck job.json < logs")
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	var j job
	if err := json.Unmarshal(raw, &j); err != nil {
		log.Fatal(err)
	}
	total, err := check(j, os.Stdin)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("job=%s indexes=%d verified_bytes=%d rows=%d\n", j.Metadata.UID, j.Spec.Completions, total, total/1024)
}
