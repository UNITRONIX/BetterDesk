package api

import (
	"encoding/csv"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/internal/report"
	"github.com/unitronix/betterdesk-server/routereg"
)

// registerPanelReportRoutes mounts the generated-report endpoints. Reads need
// metrics.view; exports reuse the same generators as the JSON preview.
func (s *Server) registerPanelReportRoutes(rs *routereg.Set) {
	read := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermMetricsView, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/reports/types", "perm:metrics.view", read(s.handlePanelReportTypes))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/reports/generate", "perm:metrics.view", read(s.handlePanelReportGenerate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/reports/generate.csv", "perm:metrics.view", read(s.handlePanelReportCSV))
	// Activity CSV predates the generic report screen in the Node console, so
	// keep its route shape and permission (audit.view).
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/activity/export.csv", "perm:audit.view", s.requirePermission(auth.PermAuditView, s.handlePanelActivityCSV))
}

func (s *Server) handlePanelReportTypes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"types": report.Types(s.db)})
}

type panelReportGenerateRequest struct {
	Type    string         `json:"type"`
	Filters report.Filters `json:"filters"`
}

func (s *Server) handlePanelReportGenerate(w http.ResponseWriter, r *http.Request) {
	var body panelReportGenerateRequest
	if err := decodePanelTicketJSON(w, r, &body, panelOpsMaxBody); err != nil {
		return
	}
	result, ok := s.generatePanelReport(w, body.Type, body.Filters)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handlePanelReportCSV(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filters := report.Filters{
		From:     query.Get("from"),
		To:       query.Get("to"),
		DeviceID: query.Get("device_id"),
	}
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be a positive integer"})
			return
		}
		filters.Limit = value
	}
	s.writePanelReportCSV(w, query.Get("type"), filters)
}

func (s *Server) handlePanelActivityCSV(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	s.writePanelReportCSV(w, "activity", report.Filters{
		From:     query.Get("from"),
		To:       query.Get("to"),
		DeviceID: query.Get("device_id"),
	})
}

func (s *Server) generatePanelReport(w http.ResponseWriter, reportType string, filters report.Filters) (*report.Result, bool) {
	reportType = strings.TrimSpace(reportType)
	if reportType == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "type is required"})
		return nil, false
	}
	result, err := report.Generate(s.db, reportType, filters)
	if err != nil {
		s.writePanelReportError(w, err)
		return nil, false
	}
	return result, true
}

func (s *Server) writePanelReportCSV(w http.ResponseWriter, reportType string, filters report.Filters) {
	result, ok := s.generatePanelReport(w, reportType, filters)
	if !ok {
		return
	}

	filename := "report-" + result.Type + "-" + time.Now().UTC().Format("20060102-150405") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("X-Report-Rows", strconv.Itoa(result.RowCount))
	w.WriteHeader(http.StatusOK)

	writer := csv.NewWriter(w)
	_ = writer.Write(result.Header)
	for _, row := range result.Rows {
		_ = writer.Write(row)
	}
	writer.Flush()
}

func (s *Server) writePanelReportError(w http.ResponseWriter, err error) {
	var unknown *report.UnknownTypeError
	if errors.As(err, &unknown) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": unknown.Error()})
		return
	}
	var unsupported *report.UnsupportedError
	if errors.As(err, &unsupported) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": unsupported.Error()})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
}
