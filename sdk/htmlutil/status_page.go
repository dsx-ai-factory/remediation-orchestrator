// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package htmlutil

import (
	"embed"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

//go:embed templates/status_page.html
var statusPageTemplateFS embed.FS

type statusPageDefinition struct {
	title       string
	description string
}

type statusPageData struct {
	Title             string
	ContentLayoutType string
	Code              int
	Description       string
	Message           string
	Digits            [][15]bool
	HomeLink          tenant.NavItem
}

func (p statusPageData) PageTitle() string {
	return p.Title
}

var statusPageDefinitions = map[int]statusPageDefinition{
	http.StatusForbidden: {
		title:       "Access denied.",
		description: "You don’t have permission to view this NRO page. You can head home or retrace your steps.",
	},
	http.StatusNotFound: {
		title:       "Page not found.",
		description: "This address doesn’t match an NRO page. You can head home or retrace your steps.",
	},
	http.StatusInternalServerError: {
		title:       "Something went wrong.",
		description: "NRO ran into an unexpected problem while loading this page. Try again or head home.",
	},
	http.StatusServiceUnavailable: {
		title:       "Service unavailable.",
		description: "NRO cannot serve this page right now. Try again later or head home.",
	},
}

var statusPageDigitTiles = map[byte][15]bool{
	'0': {
		true, true, true,
		true, false, true,
		true, false, true,
		true, false, true,
		true, true, true,
	},
	'3': {
		true, true, true,
		false, false, true,
		true, true, true,
		false, false, true,
		true, true, true,
	},
	'4': {
		true, false, true,
		true, false, true,
		true, true, true,
		false, false, true,
		false, false, true,
	},
	'5': {
		true, true, true,
		true, false, false,
		true, true, true,
		false, false, true,
		true, true, true,
	},
}

// WriteInternalServerError lets page handlers use the shared error page without
// turning background requests into full-page responses or hiding caller-provided
// diagnostics. The message is displayed as escaped text in HTML and unchanged in
// plain text; an empty message keeps the generic error. Callers must log
// underlying errors separately.
// Call before writing a response and return immediately afterward.
func WriteInternalServerError(w http.ResponseWriter, r *http.Request, message string) {
	writeStatusError(w, r, http.StatusInternalServerError, message)
}

// WriteNotFound renders a 404 page for browser navigation, displaying an
// optional message as escaped text. API and background requests receive the
// plain-text message. Without a message, it uses http.StatusText(http.StatusNotFound).
// Callers must log underlying errors separately and return immediately after
// this call.
func WriteNotFound(w http.ResponseWriter, r *http.Request, messages ...string) {
	message := http.StatusText(http.StatusNotFound)
	if len(messages) > 0 && messages[0] != "" {
		message = messages[0]
	}
	writeStatusError(w, r, http.StatusNotFound, message)
}

// WriteServiceUnavailable renders a 503 page for browser navigation while
// preserving the plain-text diagnostic for API and background requests.
func WriteServiceUnavailable(w http.ResponseWriter, r *http.Request, message string) {
	writeStatusError(w, r, http.StatusServiceUnavailable, message)
}

func writeStatusError(w http.ResponseWriter, r *http.Request, status int, message string) {
	rendered, err := writeStatusPage(w, r, status, message)
	if err != nil {
		slog.ErrorContext(r.Context(), "failed to render status page", "status", status, "error", err)
	}
	if !rendered {
		// This is the final HTTP error boundary, so a template failure still
		// needs a usable response rather than another rendering attempt.
		if message == "" {
			message = http.StatusText(status)
		}
		http.Error(w, message, status)
	}
}

// WriteStatusPage keeps browser error pages consistent while allowing callers
// to retain their own responses for API and background requests.
// It returns false without an error when the request should keep its existing machine-readable response.
func WriteStatusPage(w http.ResponseWriter, r *http.Request, status int) (bool, error) {
	return writeStatusPage(w, r, status, "")
}

func writeStatusPage(w http.ResponseWriter, r *http.Request, status int, message string) (bool, error) {
	definition, ok := statusPageDefinitions[status]
	if !ok || !shouldRenderStatusPage(r) {
		return false, nil
	}

	digits, err := statusPageDigits(status)
	if err != nil {
		return false, err
	}

	data := statusPageData{
		Title:             definition.title,
		ContentLayoutType: "None",
		Code:              status,
		Description:       definition.description,
		Message:           message,
		Digits:            digits,
		HomeLink:          tenant.NavItem{Path: "/"},
	}
	page, err := RenderTemplateBytes(r.Context(), statusPageTemplateFS, "templates/status_page.html", data)
	if err != nil {
		return false, fmt.Errorf("render status %d page: %w", status, err)
	}

	// A failed handler may have sized a different body before panicking.
	w.Header().Del("Content-Length")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The layout includes user and tenant details, even on cacheable status codes.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(page)
	return true, nil
}

func shouldRenderStatusPage(r *http.Request) bool {
	if r.Method != http.MethodGet || r.Header.Get("HX-Request") == "true" {
		return false
	}
	if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	if destination := r.Header.Get("Sec-Fetch-Dest"); destination != "" && destination != "document" {
		return false
	}
	return acceptsHTML(r.Header.Get("Accept"))
}

func acceptsHTML(accept string) bool {
	for value := range strings.SplitSeq(accept, ",") {
		mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(value))
		if err != nil || mediaType != "text/html" {
			continue
		}
		quality := 1.0
		if rawQuality, ok := params["q"]; ok {
			quality, err = strconv.ParseFloat(rawQuality, 64)
			if err != nil {
				continue
			}
		}
		if quality > 0 {
			return true
		}
	}
	return false
}

func statusPageDigits(status int) ([][15]bool, error) {
	code := strconv.Itoa(status)
	digits := make([][15]bool, 0, len(code))
	for i := range len(code) {
		tiles, ok := statusPageDigitTiles[code[i]]
		if !ok {
			return nil, fmt.Errorf("status page digit %q is not defined", code[i])
		}
		digits = append(digits, tiles)
	}
	return digits, nil
}
