package api

import (
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

// Valid chat text is bounded UTF-8 without NUL or control characters other
// than tab/newline/carriage return. This is content validation, not escaping:
// every client renders the body with textContent.
func validTicketChatText(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if r == 0 {
			return false
		}
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func (s *Server) allowTicketChatWrite(r *http.Request) bool {
	if s.ticketChatLimiter == nil {
		return true
	}
	key := strings.TrimSpace(getUsernameFromCtx(r))
	if key == "" {
		return true
	}
	return s.ticketChatLimiter.Allow("user:" + strings.ToLower(key))
}

// panelTicketHistoryView hides internal-note audit rows from read-only viewers,
// mirroring panelTicketCommentView. Other roles keep the full immutable trail.
func panelTicketHistoryView(history []*db.TicketHistory, role string) []*db.TicketHistory {
	if role != auth.RoleViewer {
		return history
	}
	filtered := make([]*db.TicketHistory, 0, len(history))
	for _, entry := range history {
		if entry != nil && entry.Field == "internal_note" {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

const ticketChatWindow = time.Minute
