package api

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
	"github.com/mananbatraa/feature-flag-service/internal/usage"
)

const usageRoute = "POST /sdk/v1/usage"

// reportUsage accepts evaluation counts from an SDK. 202: the counts are
// buffered and written to the store within the flush interval.
func (s *Server) reportUsage(w http.ResponseWriter, r *http.Request, k store.APIKey) {
	var in struct {
		Counts []usage.Count `json:"counts"`
	}
	if !decode(w, r, &in) {
		return
	}
	var problems []eval.Problem
	if len(in.Counts) > usage.MaxCounts {
		problems = append(problems, eval.Problem{Field: "counts", Message: fmt.Sprintf("at most %d entries per report", usage.MaxCounts)})
	} else {
		for i, c := range in.Counts {
			if c.Count < 1 || c.Count > usage.MaxCountPerEntry {
				problems = append(problems, eval.Problem{Field: fmt.Sprintf("counts[%d].count", i), Message: fmt.Sprintf("must be between 1 and %d", usage.MaxCountPerEntry)})
			}
		}
	}
	if len(problems) > 0 {
		s.fail(w, r, &eval.ValidationError{Problems: problems})
		return
	}
	rs, err := s.hub.Snapshot(r.Context(), k.Env)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.usage.Record(rs, in.Counts)
	w.WriteHeader(http.StatusAccepted)
}

// usageDays reads ?days= (default 7).
func usageDays(w http.ResponseWriter, r *http.Request) (int, bool) {
	v := r.URL.Query().Get("days")
	if v == "" {
		return 7, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > service.MaxUsageDays {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("days must be between 1 and %d", service.MaxUsageDays))
		return 0, false
	}
	return n, true
}

func (s *Server) envUsage(w http.ResponseWriter, r *http.Request, _ string) {
	days, ok := usageDays(w, r)
	if !ok {
		return
	}
	u, err := s.svc.EnvUsage(r.Context(), r.PathValue("env"), days)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) flagUsage(w http.ResponseWriter, r *http.Request, _ string) {
	days, ok := usageDays(w, r)
	if !ok {
		return
	}
	u, err := s.svc.FlagUsage(r.Context(), r.PathValue("key"), days)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}
