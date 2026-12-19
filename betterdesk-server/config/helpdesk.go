package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// HelpdeskClientListener describes one customer-panel listener: a company slug
// and the dedicated port that serves that company's public helpdesk panel.
type HelpdeskClientListener struct {
	Company string
	Port    int
}

var helpdeskCompanyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// NormalizeHelpdeskCompany validates and lowercases a company slug.
func NormalizeHelpdeskCompany(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		value = "default"
	}
	if !helpdeskCompanyPattern.MatchString(value) {
		return "", fmt.Errorf("invalid helpdesk company slug %q (use lowercase letters, digits, dot, dash or underscore)", raw)
	}
	return value, nil
}

// ParseHelpdeskClientListeners resolves the configured listeners.
//
// HELPDESK_CLIENT_TENANTS, when set, is the complete listener list in
// "company:port,company2:port2" form and gives every company its own port.
// Otherwise the single primary port serves the configured primary company.
func ParseHelpdeskClientListeners(primaryCompany string, primaryPort int, raw string) ([]HelpdeskClientListener, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		company, err := NormalizeHelpdeskCompany(primaryCompany)
		if err != nil {
			return nil, err
		}
		if primaryPort < 1 || primaryPort > 65535 {
			return nil, fmt.Errorf("invalid HELPDESK_CLIENT_PORT %d", primaryPort)
		}
		return []HelpdeskClientListener{{Company: company, Port: primaryPort}}, nil
	}

	var listeners []HelpdeskClientListener
	seenCompanies := map[string]bool{}
	seenPorts := map[int]bool{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		separator := ":"
		if !strings.Contains(entry, ":") && strings.Contains(entry, "=") {
			separator = "="
		}
		parts := strings.SplitN(entry, separator, 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid helpdesk tenant entry %q (expected company:port)", entry)
		}
		company, err := NormalizeHelpdeskCompany(parts[0])
		if err != nil {
			return nil, err
		}
		port, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid helpdesk port in %q", entry)
		}
		if seenCompanies[company] {
			return nil, fmt.Errorf("duplicate helpdesk company %q", company)
		}
		if seenPorts[port] {
			return nil, fmt.Errorf("duplicate helpdesk port %d", port)
		}
		seenCompanies[company] = true
		seenPorts[port] = true
		listeners = append(listeners, HelpdeskClientListener{Company: company, Port: port})
	}
	if len(listeners) == 0 {
		return nil, fmt.Errorf("HELPDESK_CLIENT_TENANTS contains no listeners")
	}
	return listeners, nil
}
