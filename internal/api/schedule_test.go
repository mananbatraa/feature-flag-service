package api_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

func TestScheduleOverHTTP(t *testing.T) {
	e := newEnv(t, "")
	e.admin("POST", "/api/v1/flags", map[string]any{"key": "f"}, 201)
	const create = "/api/v1/flags/f/environments/prod/schedule"
	if resp, _ := e.do("POST", create, "", map[string]any{}); resp.StatusCode != 401 {
		t.Fatalf("without a token: %d", resp.StatusCode)
	}

	runAt := time.Now().Add(time.Hour).In(time.FixedZone("IST", 19800)).Format(time.RFC3339)
	var c store.ScheduledChange
	b := e.admin("POST", create, map[string]any{"runAt": runAt, "enabled": true, "fallthrough": map[string]any{"variation": 0}, "comment": "launch"}, 201)
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	if c.Status != store.SchedulePending || c.CreatedBy != "tester" || c.RunAt.Location() != time.UTC || !strings.Contains(string(b), `"flag":"f"`) {
		t.Fatalf("created: %s", b)
	}

	e.admin("POST", create, map[string]any{"runAt": "tomorrow", "enabled": true}, 400)
	e.admin("POST", create, map[string]any{"runAt": runAt, "enable": true}, 400) // typo
	e.admin("POST", create, map[string]any{"runAt": "2020-01-01T00:00:00Z", "enabled": true}, 422)
	e.admin("POST", "/api/v1/flags/nope/environments/prod/schedule", map[string]any{"runAt": runAt, "enabled": true}, 404)

	var env struct{ Items []store.ScheduledChange }
	if err := json.Unmarshal(e.admin("GET", "/api/v1/environments/prod/schedule", nil, 200), &env); err != nil || len(env.Items) != 1 || env.Items[0].ID != c.ID {
		t.Fatalf("environment schedule: %+v %v", env, err)
	}
	if got := string(e.admin("GET", "/api/v1/environments/dev/schedule", nil, 200)); strings.TrimSpace(got) != `{"items":[]}` {
		t.Fatalf("empty schedule: %s", got)
	}
	e.admin("GET", "/api/v1/environments/nope/schedule", nil, 404)

	e.admin("DELETE", "/api/v1/flags/f/schedule/"+c.ID, nil, 204)
	e.admin("DELETE", "/api/v1/flags/f/schedule/"+c.ID, nil, 422)
	e.admin("DELETE", "/api/v1/flags/f/schedule/sch_nope", nil, 404)
	var fs service.FlagSchedule
	if err := json.Unmarshal(e.admin("GET", "/api/v1/flags/f/schedule", nil, 200), &fs); err != nil {
		t.Fatal(err)
	}
	if fs.Pending == nil || len(fs.Pending) != 0 || len(fs.Finished) != 1 || fs.Finished[0].Status != store.ScheduleCancelled {
		t.Fatalf("after cancelling: %+v", fs)
	}
}
