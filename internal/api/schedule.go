package api

import (
	"net/http"

	"github.com/mananbatraa/feature-flag-service/internal/service"
)

func (s *Server) scheduleChange(w http.ResponseWriter, r *http.Request, actor string) {
	var in service.ScheduleInput
	if !decode(w, r, &in) {
		return
	}
	c, err := s.svc.ScheduleChange(r.Context(), actor, r.PathValue("key"), r.PathValue("env"), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) cancelScheduled(w http.ResponseWriter, r *http.Request, actor string) {
	if err := s.svc.CancelScheduledChange(r.Context(), actor, r.PathValue("key"), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) flagSchedule(w http.ResponseWriter, r *http.Request, _ string) {
	sched, err := s.svc.FlagSchedule(r.Context(), r.PathValue("key"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sched)
}

func (s *Server) envSchedule(w http.ResponseWriter, r *http.Request, _ string) {
	items, err := s.svc.EnvSchedule(r.Context(), r.PathValue("env"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
