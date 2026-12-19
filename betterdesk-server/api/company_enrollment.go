package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/db"
	events "github.com/unitronix/betterdesk-server/events"
)

// companyTokenFromRequest reads the per-company download token from the JSON
// body or the X-BD-Company-Token header. The token is never logged or stored
// in pending enrollment metadata; only its hash is persisted server-side.
func companyTokenFromRequest(r *http.Request, req *EnrollmentRequest) string {
	if req != nil {
		if token := strings.TrimSpace(req.CompanyToken); token != "" {
			return token
		}
	}
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get("X-BD-Company-Token"))
}

func (s *Server) writeCompanyTokenRejection(w http.ResponseWriter, clientIP, deviceID, reason string) {
	resp := EnrollmentResponse{
		Status:     "rejected",
		DeviceID:   deviceID,
		Error:      "company_token_rejected",
		Message:    "The company download link is invalid, revoked, or cannot be used for this device",
		ServerTime: timeNowUnixMilli(),
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	json.NewEncoder(w).Encode(resp)
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerRegistrationRejected, clientIP, deviceID, map[string]string{
			"reason": reason,
			"stage":  "register",
			"method": "company_token",
		})
	}
}

// resolveCompanyEnrollmentToken validates the token shape and resolves the
// active company group. A nil group means the token is invalid or revoked; the
// caller must answer with the same generic rejection for every failure.
func (s *Server) resolveCompanyEnrollmentToken(token string) (*db.CompanyGroup, db.CompanyGroupStore, error) {
	store, ok := s.db.(db.CompanyGroupStore)
	if !ok {
		return nil, nil, errors.New("company groups are not supported by this database")
	}
	group, err := store.GetCompanyGroupByTokenHash(db.HashCompanyGroupToken(token))
	if err != nil {
		return nil, store, err
	}
	if group == nil || !group.TokenActive || strings.TrimSpace(group.TokenHash) == "" {
		return nil, store, nil
	}
	return group, store, nil
}

// checkCompanyOwnership rejects a device that already belongs to a different
// company group. A device can never be moved between companies by presenting
// another company's download link; an operator must reassign it explicitly.
func (s *Server) checkCompanyOwnership(store db.CompanyGroupStore, group *db.CompanyGroup, deviceID string) (owned bool, ok bool, err error) {
	current, err := store.GetCompanyGroupForDevice(deviceID)
	if err != nil {
		return false, false, err
	}
	if current == nil {
		return false, true, nil
	}
	if current.GUID != group.GUID {
		return false, false, nil
	}
	return true, true, nil
}

func (s *Server) pendingCompanyConflictResponse(w http.ResponseWriter, deviceID string) {
	resp := EnrollmentResponse{
		Status:            "rejected",
		DeviceID:          deviceID,
		Error:             "identity_conflict",
		Message:           "Device ID is already pending for a different machine or company",
		SuggestedDeviceID: suggestAlternateDeviceID(deviceID),
		ServerTime:        timeNowUnixMilli(),
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	json.NewEncoder(w).Encode(resp)
}

func (s *Server) publishEnrollmentPendingEvent(deviceID, hostname, platform, clientIP string) {
	if s.eventBus == nil {
		return
	}
	s.eventBus.Publish(events.Event{
		Type: events.EventEnrollmentPending,
		Data: map[string]string{
			"device_id": deviceID,
			"hostname":  hostname,
			"platform":  platform,
			"ip":        clientIP,
		},
	})
}

// admitNewDeviceByCompanyToken registers a new device through a company
// download link. The group comes exclusively from the server-side token
// lookup; request body fields attempting to choose a group are ignored.
func (s *Server) admitNewDeviceByCompanyToken(w http.ResponseWriter, r *http.Request, req *EnrollmentRequest, clientIP string) {
	store, ok := s.db.(db.CompanyGroupStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "company groups unavailable"})
		return
	}
	group, err := store.GetCompanyGroup(req.CompanyGroupGUID)
	if err != nil {
		writeInternalError(w, err, "GetCompanyGroup")
		return
	}
	if group == nil {
		s.writeCompanyTokenRejection(w, clientIP, req.DeviceID, "company_group_missing")
		return
	}
	alreadyMember, permitted, err := s.checkCompanyOwnership(store, group, req.DeviceID)
	if err != nil {
		writeInternalError(w, err, "GetCompanyGroupForDevice")
		return
	}
	if !permitted {
		s.writeCompanyTokenRejection(w, clientIP, req.DeviceID, "device_in_other_company")
		return
	}
	added := false
	if !alreadyMember {
		var overLimit bool
		added, overLimit, err = store.ReserveCompanyGroupDevice(group.GUID, req.DeviceID)
		if err != nil {
			if errors.Is(err, db.ErrCompanyGroupNotFound) {
				s.writeCompanyTokenRejection(w, clientIP, req.DeviceID, "company_group_missing")
				return
			}
			writeInternalError(w, err, "ReserveCompanyGroupDevice")
			return
		}
		if overLimit {
			if err := s.storePendingDevice(req, clientIP); err != nil {
				s.pendingCompanyConflictResponse(w, req.DeviceID)
				return
			}
			resp := EnrollmentResponse{
				Status:       "pending",
				DeviceID:     req.DeviceID,
				ServerTime:   timeNowUnixMilli(),
				HeartbeatSec: 5,
				Message:      "Waiting for operator approval — company seat limit reached",
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			json.NewEncoder(w).Encode(resp)
			if s.auditLog != nil {
				s.auditLog.Log("device_pending", clientIP, req.DeviceID, map[string]string{
					"hostname":           req.Hostname,
					"platform":           req.Platform,
					"mode":               "company",
					"method":             "company_token",
					"reason":             "seat_limit",
					"company_group_guid": group.GUID,
					"company_group_slug": group.Slug,
					"seat_limit":         strconv.Itoa(group.SeatLimit),
				})
			}
			s.publishEnrollmentPendingEvent(req.DeviceID, req.Hostname, req.Platform, clientIP)
			return
		}
	}
	if err := s.createPeerFromEnrollment(req, clientIP, true); err != nil {
		if added {
			_ = store.RemoveCompanyGroupDevice(group.GUID, req.DeviceID)
		}
		if writeSQLiteDeviceLimitError(w, err) {
			return
		}
		http.Error(w, "Failed to enroll device", http.StatusInternalServerError)
		return
	}
	if group.OrganizationID != "" {
		s.ensureOrgDevice(group.OrganizationID, req.DeviceID)
	}
	deviceToken, err := s.issueEnrollmentDeviceToken(req.DeviceID)
	if err != nil {
		log.Printf("[API] Failed to issue company enrollment device token for %s: %v", req.DeviceID, err)
	}
	resp := s.buildEnrollmentResponse("approved", req.DeviceID, "standard", "")
	resp.DeviceToken = deviceToken
	s.signInstanceEnrollmentResponse(r, *req, &resp)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
	if s.auditLog != nil {
		s.auditLog.Log("device_enrolled", clientIP, req.DeviceID, map[string]string{
			"mode":               "company",
			"method":             "company_token",
			"hostname":           req.Hostname,
			"platform":           req.Platform,
			"company_group_guid": group.GUID,
			"company_group_slug": group.Slug,
			"seat_limit":         strconv.Itoa(group.SeatLimit),
		})
	}
}
