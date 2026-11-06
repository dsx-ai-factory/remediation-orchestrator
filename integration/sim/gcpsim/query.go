// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcpsim

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/protobuf/proto"
)

type filterPredicate func(map[string][]string) bool

// Filters intentionally cover name, machineType, reservationAffinity.values,
// and reservation/subblock maintenance type and status. Unsupported fields
// fail closed so fixture runs cannot silently exercise the wrong resources.

func (s *GCPSimulator) hasScopeLocked(project, zone string) bool {
	if !s.seeded {
		return true
	}
	prefix := project + "/" + zone + "/"
	for key := range s.instances {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	for key := range s.reservations {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func filterFields(resource proto.Message) map[string][]string {
	fields := map[string][]string{}
	var upcoming *computepb.UpcomingMaintenance
	var prefix string
	switch resource := resource.(type) {
	case *computepb.Instance:
		fields["name"] = []string{resource.GetName()}
		fields["machineType"] = []string{resource.GetMachineType()}
		fields["reservationAffinity.values"] = resource.GetReservationAffinity().GetValues()
	case *computepb.Reservation:
		fields["name"] = []string{resource.GetName()}
		upcoming = resource.GetResourceStatus().GetReservationMaintenance().GetUpcomingGroupMaintenance()
		prefix = "resourceStatus.reservationMaintenance.upcomingGroupMaintenance."
	case *computepb.ReservationSubBlock:
		fields["name"] = []string{resource.GetName()}
		upcoming = resource.GetReservationSubBlockMaintenance().GetUpcomingGroupMaintenance()
		prefix = "reservationSubBlockMaintenance.upcomingGroupMaintenance."
	case *computepb.ReservationBlock:
		fields["name"] = []string{resource.GetName()}
	}
	if prefix != "" {
		fields[prefix+"type"] = []string{upcoming.GetType()}
		fields[prefix+"maintenanceStatus"] = []string{upcoming.GetMaintenanceStatus()}
	}
	return fields
}

var comparison = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9.]*)(?:\s+(eq|ne)\s+|\s*([=:])\s*)(.+)$`)

func compileFilter(text string, resource proto.Message) (filterPredicate, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return func(map[string][]string) bool { return true }, nil
	}
	// Boolean operators inside quoted regular expressions are literals.
	depth := 0
	quote := byte(0)
	escaped := false
	var orAt, andAt []int
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '(' {
			depth++
		}
		if c == ')' {
			depth--
			if depth < 0 {
				return nil, fmt.Errorf("unbalanced filter")
			}
		}
		if depth == 0 {
			if strings.HasPrefix(text[i:], " OR ") {
				orAt = append(orAt, i)
			}
			if strings.HasPrefix(text[i:], " AND ") {
				andAt = append(andAt, i)
			}
		}
	}
	if depth != 0 || quote != 0 {
		return nil, fmt.Errorf("unbalanced filter")
	}
	for _, split := range []struct {
		at        []int
		separator string
		all       bool
	}{{orAt, " OR ", false}, {andAt, " AND ", true}} {
		if len(split.at) == 0 {
			continue
		}
		at := split.at[0]
		left, err := compileFilter(text[:at], resource)
		if err != nil {
			return nil, err
		}
		right, err := compileFilter(text[at+len(split.separator):], resource)
		if err != nil {
			return nil, err
		}
		if split.all {
			return func(f map[string][]string) bool { return left(f) && right(f) }, nil
		}
		return func(f map[string][]string) bool { return left(f) || right(f) }, nil
	}
	if strings.HasPrefix(text, "(") && strings.HasSuffix(text, ")") {
		if strings.TrimSpace(text[1:len(text)-1]) == "" {
			return nil, fmt.Errorf("empty filter expression")
		}
		return compileFilter(text[1:len(text)-1], resource)
	}
	parts := comparison.FindStringSubmatch(text)
	if parts == nil {
		return nil, fmt.Errorf("unsupported filter %q", text)
	}
	field, operator, value := parts[1], parts[2]+parts[3], strings.TrimSpace(parts[4])
	if _, ok := filterFields(resource)[field]; !ok {
		return nil, fmt.Errorf("unsupported filter field %q", field)
	}
	if strings.HasPrefix(value, `"`) || strings.HasPrefix(value, "'") {
		quote := value[0]
		if len(value) < 2 || value[len(value)-1] != quote {
			return nil, fmt.Errorf("unterminated filter value")
		}
		var literal strings.Builder
		for i := 1; i < len(value)-1; i++ {
			if value[i] == quote {
				return nil, fmt.Errorf("unexpected quote in filter value")
			}
			// Only quote delimiters and backslashes belong to the filter
			// grammar; RE2 must receive its other escapes unchanged.
			if value[i] == '\\' && i+1 < len(value)-1 && (value[i+1] == quote || value[i+1] == '\\') {
				i++
			}
			literal.WriteByte(value[i])
		}
		value = literal.String()
	} else if strings.ContainsAny(value, " \t()=\"") {
		return nil, fmt.Errorf("invalid filter value")
	}
	if operator == ":" && field != "reservationAffinity.values" {
		return nil, fmt.Errorf("unsupported filter operator")
	}
	var expression *regexp.Regexp
	if operator == "eq" || operator == "ne" {
		var err error
		expression, err = regexp.Compile("^(?:" + value + ")$")
		if err != nil {
			return nil, err
		}
	}
	return func(fields map[string][]string) bool {
		matched := false
		for _, actual := range fields[field] {
			if expression != nil {
				matched = matched || expression.MatchString(actual)
				continue
			}
			// Preserve the short machine-type equality accepted by legacy tests.
			if field == "machineType" && operator == "=" && !strings.Contains(value, "/") {
				parts := strings.Split(actual, "/")
				actual = parts[len(parts)-1]
			}
			if operator == "=" && strings.HasSuffix(value, "*") {
				matched = matched || strings.HasPrefix(actual, strings.TrimSuffix(value, "*"))
			} else {
				matched = matched || actual == value
			}
		}
		if operator == "ne" {
			return !matched
		}
		return matched
	}, nil
}

func pageItems[T any](items []T, r *http.Request, generation uint64) ([]T, string, error) {
	limit := 500
	if value := r.URL.Query().Get("maxResults"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 500 {
			return nil, "", fmt.Errorf("invalid maxResults")
		}
		if n > 0 {
			limit = n
		}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%s", generation, r.URL.Path, r.URL.Query().Get("filter")))))
	offset := 0
	if token := r.URL.Query().Get("pageToken"); token != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil {
			return nil, "", fmt.Errorf("invalid pageToken")
		}
		checksum, index, ok := strings.Cut(string(decoded), ":")
		if !ok || checksum != digest {
			return nil, "", fmt.Errorf("pageToken belongs to another query or generation")
		}
		offset, err = strconv.Atoi(index)
		if err != nil || offset < 0 || offset >= len(items) {
			return nil, "", fmt.Errorf("invalid pageToken offset")
		}
	}
	end := min(offset+limit, len(items))
	next := ""
	if end < len(items) {
		next = base64.RawURLEncoding.EncodeToString([]byte(digest + ":" + strconv.Itoa(end)))
	}
	return items[offset:end], next, nil
}
