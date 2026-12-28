package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

func (d dashboard) restore(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.ParseForm() != nil || len(r.PostForm) != 4 {
		http.Error(w, "Expected a stage, UID, snapshot and new table.", 400)
		return
	}
	for _, key := range []string{"stage", "uid", "snapshot", "table"} {
		if len(r.PostForm[key]) != 1 || r.PostForm.Get(key) == "" {
			http.Error(w, "Expected a stage, UID, snapshot and new table.", 400)
			return
		}
	}
	table := r.PostForm.Get("table")
	const letters = "abcdefghijklmnopqrstuvwxyz"
	const digits = "0123456789"
	if len(table) > 63 || strings.HasPrefix(table, "graft_") || strings.ContainsAny(table[:1], digits) || strings.Trim(table, letters+digits+"_") != "" {
		http.Error(w, "Use a new table name with up to 63 lowercase letters, digits or underscores. Do not start with a digit or graft_.", 400)
		return
	}
	snapshot := r.PostForm.Get("snapshot")
	const alnum = letters + "ABCDEFGHIJKLMNOPQRSTUVWXYZ" + digits
	if len(snapshot) > 128 || strings.ContainsAny(snapshot[:1], "-_") || strings.Trim(snapshot, alnum+"-_") != "" {
		http.Error(w, "Invalid snapshot name.", 400)
		return
	}
	var list migrationList
	if err := d.list(r.Context(), "graftmigrations", &list); err != nil {
		http.Error(w, "Could not check the selected stage. Check kubectl access.", http.StatusBadGateway)
		return
	}
	ready := false
	for _, item := range list.Items {
		if item.Spec.Table == table {
			http.Error(w, "A migration already uses this table. Choose another name.", http.StatusConflict)
			return
		}
		if item.Metadata.Name == r.PostForm.Get("stage") && item.Metadata.UID == r.PostForm.Get("uid") &&
			item.Metadata.DeletionTimestamp == "" && item.Status.Phase == "Succeeded" && item.Spec.Snapshot != nil &&
			item.Spec.Snapshot.Action == "stage" && item.Spec.Snapshot.Name == snapshot {
			ready = true
		}
	}
	if !ready {
		http.Error(w, "The selected stage is no longer available. Refresh and select a completed stage.", http.StatusConflict)
		return
	}
	// A stable name makes concurrent requests for the same table collide at creation.
	name := "restore-" + strings.ReplaceAll(table, "_", "-") + "-job"
	manifest, err := json.Marshal(map[string]any{
		"apiVersion": "graft.atharvamhaske.dev/v1alpha1", "kind": "GraftMigration",
		"metadata": map[string]string{"name": name},
		"spec":     map[string]any{"table": table, "snapshot": map[string]string{"action": "restore", "name": snapshot}},
	})
	if err != nil {
		http.Error(w, "Could not prepare the restore.", 500)
		return
	}
	if _, err := d.kubectl(r.Context(), manifest, "create", "-f", "-"); err != nil {
		http.Error(w, "Could not confirm restore creation. Refresh the list before retrying and check kubectl access.", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/?restored=1", http.StatusSeeOther)
}
