package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ts := httptest.NewServer((&Server{store: store}).Handler())
	t.Cleanup(ts.Close)
	return ts
}

func do(t *testing.T, method, url string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, _ := http.NewRequest(method, url, &buf)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func sampleData() map[string]any {
	return map[string]any{
		"trainings": []any{map[string]any{"id": 1, "date": "2026-12-16"}},
		"exercises": []any{map[string]any{"id": 1, "name": "Жим лёжа"}},
		"sets": []any{
			map[string]any{"id": 1, "training_id": 1, "exercise_id": 1, "weight_kg": 60.5, "reps": 10,
				"started_at": "2026-12-16T10:00:00.000Z", "finished_at": "2026-12-16T10:01:00.000Z"},
			map[string]any{"id": 2, "training_id": 1, "exercise_id": 1, "weight_kg": nil, "reps": 12.5,
				"started_at": "2026-12-16T10:03:00.000Z", "finished_at": "2026-12-16T10:04:00.000Z"},
		},
		"nextId": map[string]any{"training": 2, "exercise": 2, "set": 3},
	}
}

func withRevision(d map[string]any, rev int) map[string]any {
	out := map[string]any{"baseRevision": rev}
	for k, v := range d {
		out[k] = v
	}
	return out
}

func TestEmptyData(t *testing.T) {
	ts := newTestServer(t)
	resp, body := do(t, "GET", ts.URL+"/api/data", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if body["revision"].(float64) != 0 {
		t.Errorf("revision = %v", body["revision"])
	}
	for _, k := range []string{"trainings", "exercises", "sets"} {
		if arr, ok := body[k].([]any); !ok || len(arr) != 0 {
			t.Errorf("%s = %v, want []", k, body[k])
		}
	}
	next := body["nextId"].(map[string]any)
	if next["training"].(float64) != 1 || next["set"].(float64) != 1 {
		t.Errorf("nextId = %v", next)
	}
}

func TestPutAndGetRoundTrip(t *testing.T) {
	ts := newTestServer(t)
	resp, body := do(t, "PUT", ts.URL+"/api/data", withRevision(sampleData(), 0))
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %v", resp.StatusCode, body)
	}
	if body["revision"].(float64) != 1 {
		t.Fatalf("revision = %v", body["revision"])
	}

	_, got := do(t, "GET", ts.URL+"/api/data", nil)
	want := sampleData()
	for _, k := range []string{"trainings", "exercises", "sets", "nextId"} {
		g, _ := json.Marshal(got[k])
		w, _ := json.Marshal(want[k])
		if !bytes.Equal(g, w) {
			t.Errorf("%s:\n got %s\nwant %s", k, g, w)
		}
	}
}

func TestConflict(t *testing.T) {
	ts := newTestServer(t)
	do(t, "PUT", ts.URL+"/api/data", withRevision(sampleData(), 0))

	stale := sampleData()
	stale["sets"] = []any{}
	resp, body := do(t, "PUT", ts.URL+"/api/data", withRevision(stale, 0))
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if body["revision"].(float64) != 1 || len(body["sets"].([]any)) != 2 {
		t.Errorf("conflict body should contain current server data, got %v", body)
	}
}

func TestValidation(t *testing.T) {
	ts := newTestServer(t)
	bad := sampleData()
	bad["exercises"] = []any{}
	resp, _ := do(t, "PUT", ts.URL+"/api/data", withRevision(bad, 0))
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown exercise: status %d", resp.StatusCode)
	}

	resp, _ = do(t, "PUT", ts.URL+"/api/data", sampleData())
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing baseRevision: status %d", resp.StatusCode)
	}

	_, body := do(t, "GET", ts.URL+"/api/data", nil)
	if body["revision"].(float64) != 0 {
		t.Errorf("invalid requests must not change data, revision = %v", body["revision"])
	}
}

func TestNextIDNeverBehindData(t *testing.T) {
	ts := newTestServer(t)
	d := sampleData()
	d["nextId"] = map[string]any{"training": 0, "exercise": 0, "set": 0}
	do(t, "PUT", ts.URL+"/api/data", withRevision(d, 0))
	_, body := do(t, "GET", ts.URL+"/api/data", nil)
	next := body["nextId"].(map[string]any)
	if next["training"].(float64) != 2 || next["exercise"].(float64) != 2 || next["set"].(float64) != 3 {
		t.Errorf("nextId = %v", next)
	}
}
