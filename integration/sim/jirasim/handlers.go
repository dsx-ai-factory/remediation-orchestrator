// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jirasim

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim/jql"
)

var relDateRE = regexp.MustCompile(`\b([+-]?\d+)([dwm])\b`)

// resolveRelativeDates replaces JIRA JQL relative date literals (e.g. -90d, +2w)
// with absolute RFC3339 timestamps computed from the provided reference time.
// This keeps time.Now() usage confined to the jirasim layer, away from any
// Temporal workflow determinism constraints.
func resolveRelativeDates(jqlStr string, now time.Time) string {
	return relDateRE.ReplaceAllStringFunc(jqlStr, func(m string) string {
		parts := relDateRE.FindStringSubmatch(m)
		if len(parts) < 3 {
			return m
		}
		n, _ := strconv.Atoi(parts[1])
		var t time.Time
		switch parts[2] {
		case "d":
			t = now.AddDate(0, 0, n)
		case "w":
			t = now.AddDate(0, 0, n*7)
		case "m":
			t = now.AddDate(0, n, 0)
		default:
			return m
		}
		return t.UTC().Format(time.RFC3339)
	})
}

// parseCommentProperties normalizes the inbound `properties` array on a
// comment write into a typed slice. Returns nil when nothing usable is
// present, which keeps the omitempty JSON tag from emitting an empty
// `properties: []` on read.
func parseCommentProperties(raw []interface{}) []*CommentProperty {
	if len(raw) == 0 {
		return nil
	}
	out := make([]*CommentProperty, 0, len(raw))
	for _, p := range raw {
		m, ok := p.(map[string]interface{})
		if !ok {
			continue
		}
		key, _ := m["key"].(string)
		if key == "" {
			continue
		}
		out = append(out, &CommentProperty{Key: key, Value: m["value"]})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// generateMediaID generates a random UUID v4 to serve as an Atlassian media service ID.
func generateMediaID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant RFC 4122
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// handleGetFields returns all field definitions
func (s *JiraSimulator) handleGetFields(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	s.mu.RLock()
	fields := s.fields
	s.mu.RUnlock()

	s.respondJSON(w, http.StatusOK, fields)
}

// handleIssueRoot handles POST /rest/api/{version}/issue for creating issues
func (s *JiraSimulator) handleIssueRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		apiVersion := s.getAPIVersion(r)
		s.handleCreateIssue(w, r, apiVersion)
		return
	}
	s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
}

// handleIssue handles all issue-specific operations
func (s *JiraSimulator) handleIssue(w http.ResponseWriter, r *http.Request) {
	apiVersion := s.getAPIVersion(r)
	pathPrefix := fmt.Sprintf("/rest/api/%d/issue/", apiVersion)
	path := strings.TrimPrefix(r.URL.Path, pathPrefix)
	parts := strings.Split(path, "/")

	if len(parts) == 0 || parts[0] == "" {
		s.respondError(w, http.StatusBadRequest, "Issue key or ID required")
		return
	}

	issueKeyOrID := parts[0]

	// Determine the sub-resource
	if len(parts) == 1 {
		// /rest/api/{version}/issue/{issueKeyOrID}
		switch r.Method {
		case http.MethodGet:
			s.handleGetIssue(w, r, issueKeyOrID, apiVersion)
		case http.MethodPut:
			s.handleUpdateIssue(w, r, issueKeyOrID, apiVersion)
		case http.MethodDelete:
			s.handleDeleteIssue(w, r, issueKeyOrID, apiVersion)
		default:
			s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		}
		return
	}

	subResource := parts[1]

	switch subResource {
	case "comment":
		s.handleComments(w, r, issueKeyOrID, parts[2:], apiVersion)
	case "attachments":
		s.handleAttachments(w, r, issueKeyOrID, apiVersion)
	case "transitions":
		s.handleTransitions(w, r, issueKeyOrID, apiVersion)
	case "properties":
		s.handleProperties(w, r, issueKeyOrID, parts[2:], apiVersion)
	case "remotelink":
		s.handleRemoteLinks(w, r, issueKeyOrID, parts[2:], apiVersion)
	case "changelog":
		s.handleChangelog(w, r, issueKeyOrID, apiVersion)
	default:
		s.respondError(w, http.StatusNotFound, "Unknown sub-resource: "+subResource)
	}
}

// handleCreateIssue creates a new issue
func (s *JiraSimulator) handleCreateIssue(w http.ResponseWriter, r *http.Request, apiVersion int) {
	var req struct {
		Fields map[string]interface{} `json:"fields"`
	}

	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Validate required fields
	projectKey, ok := req.Fields["project"].(map[string]interface{})
	if !ok {
		s.respondError(w, http.StatusBadRequest, "project field is required")
		return
	}

	projKeyStr, ok := projectKey["key"].(string)
	if !ok {
		s.respondError(w, http.StatusBadRequest, "project.key is required")
		return
	}

	project := s.getProjectByKeyOrID(projKeyStr)
	if project == nil {
		s.respondError(w, http.StatusBadRequest, "Project not found: "+projKeyStr)
		return
	}

	issueTypeData, ok := req.Fields["issuetype"].(map[string]interface{})
	if !ok {
		s.respondError(w, http.StatusBadRequest, "issuetype field is required")
		return
	}

	issueTypeID, ok := issueTypeData["id"].(string)
	if !ok {
		s.respondError(w, http.StatusBadRequest, "issuetype.id is required")
		return
	}

	issueType := s.issueTypes[issueTypeID]
	if issueType == nil {
		s.respondError(w, http.StatusBadRequest, "Issue type not found: "+issueTypeID)
		return
	}

	summary, ok := req.Fields["summary"].(string)
	if !ok || summary == "" {
		s.respondError(w, http.StatusBadRequest, "summary field is required")
		return
	}

	// Create the issue
	s.mu.Lock()
	issueID := s.nextIssueID()
	issueKey := fmt.Sprintf("%s-%s", projKeyStr, issueID)

	now := time.Now()

	// Set default status based on workflow
	var status *Status
	if transitions, ok := s.transitions[issueTypeID]; ok {
		// Find the initial status (transition with no "from")
		for _, trans := range transitions.Transitions {
			if trans.From == nil && len(trans.Targets) > 0 {
				status = trans.Targets[0].To
				break
			}
		}
	}

	if status == nil {
		// Default status if no workflow found
		status = &Status{
			ID:          "1",
			Name:        "Open",
			Description: "The issue is open and ready for the assignee to start work on it.",
			IconURL:     s.baseURL() + "/images/icons/statuses/open.png",
			StatusCategory: &StatusCategory{
				ID:        2,
				Key:       "new",
				Name:      "To Do",
				ColorName: "blue-gray",
				Self:      s.baseURLForVersion(apiVersion) + "/statuscategory/2",
			},
			Self: s.baseURLForVersion(apiVersion) + "/status/1",
		}
	}

	// Build fields map
	fields := make(map[string]interface{})
	var commentsToAdd interface{}
	for k, v := range req.Fields {
		// Skip comment field for now - will handle after issue is created
		if k == "comment" {
			commentsToAdd = v
			continue
		}

		// Normalize components field to always be an array
		if k == "components" && v != nil {
			v = s.normalizeComponentsField(v)
		}
		fields[k] = v
	}

	// Override with calculated fields
	fields["status"] = status
	fields["created"] = s.formatTimestamp(now)
	fields["updated"] = s.formatTimestamp(now)
	fields["creator"] = s.getDefaultUser()
	fields["reporter"] = s.getDefaultUser()

	issue := &Issue{
		ID:          issueID,
		Key:         issueKey,
		Self:        s.baseURLForVersion(apiVersion) + "/issue/" + issueKey,
		Fields:      fields,
		CreatedDate: now,
		UpdatedDate: now,
	}

	s.issues[issueKey] = issue
	s.issues[issueID] = issue

	// Handle comments if provided in fields
	if commentsToAdd != nil {
		s.handleCommentInFields(issue, commentsToAdd, apiVersion)
	}

	s.mu.Unlock()

	// Add creation changelog entry
	s.addChangelogEntry(issueKey, "status", "jira", "", "", status.ID, status.Name)

	s.respondJSON(w, http.StatusCreated, map[string]interface{}{
		"id":   issueID,
		"key":  issueKey,
		"self": issue.Self,
	})
}

// handleGetIssue retrieves an issue
func (s *JiraSimulator) handleGetIssue(w http.ResponseWriter, r *http.Request, issueKeyOrID string, apiVersion int) {
	issue := s.getIssueByKeyOrID(issueKeyOrID)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "Issue not found: "+issueKeyOrID)
		return
	}

	// Parse fields parameter
	fieldsParam := r.URL.Query().Get("fields")
	expandParam := r.URL.Query().Get("expand")

	// Build the fields map with proper comment formatting
	fields := s.buildIssueFields(issue, fieldsParam)

	response := map[string]interface{}{
		"id":     issue.ID,
		"key":    issue.Key,
		"self":   issue.Self,
		"fields": fields,
	}

	// Parse expand parameter (comma-separated list)
	expansions := make(map[string]bool)
	if expandParam != "" {
		for _, exp := range strings.Split(expandParam, ",") {
			expansions[strings.TrimSpace(exp)] = true
		}
	}

	// Handle each expansion
	if expansions["changelog"] {
		s.mu.RLock()
		changelog := s.changelog[issue.Key]
		s.mu.RUnlock()

		response["changelog"] = map[string]interface{}{
			"startAt":    0,
			"maxResults": len(changelog),
			"total":      len(changelog),
			"histories":  changelog,
		}
	}

	if expansions["renderedFields"] {
		response["renderedFields"] = s.buildRenderedFields(issue)
	}

	if expansions["names"] {
		response["names"] = s.buildFieldNames()
	}

	if expansions["schema"] {
		response["schema"] = s.buildFieldSchemas()
	}

	if expansions["editmeta"] {
		response["editmeta"] = s.buildEditMeta(issue, apiVersion)
	}

	if expansions["transitions"] {
		response["transitions"] = s.buildTransitionsExpansion(issue)
	}

	s.respondJSONWithRequest(w, r, http.StatusOK, response)
}

// handleUpdateIssue updates an issue
func (s *JiraSimulator) handleUpdateIssue(w http.ResponseWriter, r *http.Request, issueKeyOrID string, apiVersion int) {
	issue := s.getIssueByKeyOrID(issueKeyOrID)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "Issue not found: "+issueKeyOrID)
		return
	}

	var req struct {
		Fields     map[string]interface{} `json:"fields"`
		Update     map[string]interface{} `json:"update"`
		Transition struct {
			ID string `json:"id"`
		} `json:"transition"`
	}

	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Check if we should return the issue in the response
	returnIssue := r.URL.Query().Get("returnIssue") == "true"

	s.mu.Lock()
	// Apply fields first (direct field values)
	for key, value := range req.Fields {
		// Special handling for comment field - add to comments map
		if key == "comment" {
			s.handleCommentInFields(issue, value, apiVersion)
			continue
		}

		oldValue := issue.Fields[key]

		// Normalize components field to always be an array
		if key == "components" && value != nil {
			value = s.normalizeComponentsField(value)
		}

		issue.Fields[key] = value

		// Track changes in changelog
		oldStr := fmt.Sprintf("%v", oldValue)
		newStr := fmt.Sprintf("%v", value)
		if oldStr != newStr {
			s.addChangelogEntryLocked(issue.Key, key, "custom", "", oldStr, "", newStr)
		}
	}

	// Apply update operations
	for fieldName, operations := range req.Update {
		// Operations is an array of operation objects
		opsList, ok := operations.([]interface{})
		if !ok {
			continue
		}

		for _, op := range opsList {
			opMap, ok := op.(map[string]interface{})
			if !ok {
				continue
			}

			// Handle each operation type
			if setVal, hasSet := opMap["set"]; hasSet {
				s.applySetOperation(issue, fieldName, setVal, apiVersion)
			}
			if addVal, hasAdd := opMap["add"]; hasAdd {
				s.applyAddOperation(issue, fieldName, addVal, apiVersion)
			}
			if removeVal, hasRemove := opMap["remove"]; hasRemove {
				s.applyRemoveOperation(issue, fieldName, removeVal, apiVersion)
			}
			if editVal, hasEdit := opMap["edit"]; hasEdit {
				s.applyEditOperation(issue, fieldName, editVal, apiVersion)
			}
		}
	}

	// Handle transition if specified
	if req.Transition.ID != "" {
		// Get issue type
		issueTypeData, ok := issue.Fields["issuetype"].(map[string]interface{})
		if !ok {
			s.mu.Unlock()
			s.respondError(w, http.StatusInternalServerError, "Invalid issue type data")
			return
		}

		issueTypeID, ok := issueTypeData["id"].(string)
		if !ok {
			s.mu.Unlock()
			s.respondError(w, http.StatusInternalServerError, "Invalid issue type ID")
			return
		}

		// Get current status
		currentStatus, ok := issue.Fields["status"].(*Status)
		if !ok {
			s.mu.Unlock()
			s.respondError(w, http.StatusInternalServerError, "Invalid status data")
			return
		}

		workflowTransitions := s.transitions[issueTypeID]
		if workflowTransitions == nil {
			s.mu.Unlock()
			s.respondError(w, http.StatusBadRequest, "No transitions configured for issue type")
			return
		}

		// Find the transition
		var newStatus *Status
		for _, trans := range workflowTransitions.Transitions {
			if trans.From != nil && strings.EqualFold(trans.From.Name, currentStatus.Name) {
				for _, target := range trans.Targets {
					if target.ID == req.Transition.ID {
						newStatus = target.To
						break
					}
				}
			}
			if newStatus != nil {
				break
			}
		}

		if newStatus == nil {
			s.mu.Unlock()
			s.respondError(w, http.StatusBadRequest, "Invalid transition: "+req.Transition.ID)
			return
		}

		// Update status
		oldStatusName := currentStatus.Name
		issue.Fields["status"] = newStatus

		// Add changelog entry for transition
		s.addChangelogEntryLocked(issue.Key, "status", "jira", currentStatus.ID, oldStatusName, newStatus.ID, newStatus.Name)
	}

	issue.Fields["updated"] = s.formatTimestamp(time.Now())
	issue.UpdatedDate = time.Now()
	s.mu.Unlock()

	// Return the issue if requested, otherwise return 204 No Content
	if returnIssue {
		// Build response with properly formatted fields (including CommentPage)
		response := map[string]interface{}{
			"id":     issue.ID,
			"key":    issue.Key,
			"self":   issue.Self,
			"fields": s.buildIssueFields(issue, ""),
		}
		s.respondJSONWithRequest(w, r, http.StatusOK, response)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

// applySetOperation sets a field value (works for both arrays and scalars)
// Caller must hold s.mu lock
func (s *JiraSimulator) applySetOperation(issue *Issue, fieldName string, value interface{}, apiVersion int) {
	oldValue := issue.Fields[fieldName]

	// Normalize components field to always be an array
	if fieldName == "components" && value != nil {
		value = s.normalizeComponentsField(value)
	}

	issue.Fields[fieldName] = value

	// Track change in changelog
	oldStr := fmt.Sprintf("%v", oldValue)
	newStr := fmt.Sprintf("%v", value)
	if oldStr != newStr {
		s.addChangelogEntryLocked(issue.Key, fieldName, "custom", "", oldStr, "", newStr)
	}
}

// applyAddOperation adds a value to an array field
// Caller must hold s.mu lock
func (s *JiraSimulator) applyAddOperation(issue *Issue, fieldName string, value interface{}, apiVersion int) {
	// Special handling for comments - they go in the comments map, not issue.Fields
	if fieldName == "comment" {
		var commentBody interface{}
		var jsdPublic *bool
		var properties []interface{}
		var visibility *CommentVisibility

		// Support both string and object formats
		if str, ok := value.(string); ok {
			commentBody = str
		} else if commentMap, ok := value.(map[string]interface{}); ok {
			// go-atlassian's CommentScheme uses bool+omitempty, so explicit
			// false is dropped on the wire. Mirror real JSM by treating a
			// missing claim as private on service_desk projects (below).
			if jsdPublicVal, hasJsdPublic := commentMap["jsdPublic"]; hasJsdPublic {
				if boolVal, ok := jsdPublicVal.(bool); ok {
					jsdPublic = &boolVal
				}
			}

			if visibilityVal, hasVisibility := commentMap["visibility"]; hasVisibility {
				if visibilityMap, ok := visibilityVal.(map[string]interface{}); ok {
					typeVal, _ := visibilityMap["type"].(string)
					valueVal, _ := visibilityMap["value"].(string)
					if typeVal != "" && valueVal != "" {
						visibility = &CommentVisibility{
							Type:  typeVal,
							Value: valueVal,
						}
					}
				}
			}

			// Extract properties field if present
			if propsVal, hasProps := commentMap["properties"]; hasProps {
				if propsArray, ok := propsVal.([]interface{}); ok {
					properties = propsArray
				}
			}

			// The value might have a "body" key that contains the actual content.
			// Always use the body value directly (string for v2 Wiki Markup, map for v3 ADF).
			if body, hasBody := commentMap["body"]; hasBody {
				commentBody = body
			} else {
				commentBody = commentMap
			}
		} else {
			// Unsupported format
			return
		}

		// Create a proper Comment object
		commentID := s.nextCommentID()

		// Create rendered body from the comment
		renderedBody := ""
		if str, ok := commentBody.(string); ok {
			renderedBody = str
		} else {
			renderedBody = extractADFText(commentBody)
		}

		comment := &Comment{
			ID:           commentID,
			Self:         s.baseURLForVersion(apiVersion) + "/issue/" + issue.Key + "/comment/" + commentID,
			Body:         commentBody,
			RenderedBody: renderedBody,
			Author:       s.getDefaultUser(),
			UpdateAuthor: s.getDefaultUser(),
			Created:      s.formatTimestamp(time.Now()),
			Updated:      s.formatTimestamp(time.Now()),
			JSDPublic:    s.defaultJSDPublicLocked(issue, jsdPublic),
			Visibility:   visibility,
			Properties:   parseCommentProperties(properties),
		}

		// Add to comments map
		if s.comments[issue.Key] == nil {
			s.comments[issue.Key] = []*Comment{}
		}
		s.comments[issue.Key] = append(s.comments[issue.Key], comment)

		return
	}

	currentValue := issue.Fields[fieldName]

	// Convert current value to array if it exists
	var currentArray []interface{}
	if currentValue != nil {
		if arr, ok := currentValue.([]interface{}); ok {
			currentArray = arr
		} else {
			// If not an array, treat current value as empty array
			currentArray = []interface{}{}
		}
	}

	// Add the new value
	oldStr := fmt.Sprintf("%v", currentArray)
	currentArray = append(currentArray, value)
	issue.Fields[fieldName] = currentArray
	newStr := fmt.Sprintf("%v", currentArray)

	// Track change
	if oldStr != newStr {
		s.addChangelogEntryLocked(issue.Key, fieldName, "custom", "", oldStr, "", newStr)
	}
}

// applyRemoveOperation removes a value from an array field (silent fail if not found)
// Caller must hold s.mu lock
func (s *JiraSimulator) applyRemoveOperation(issue *Issue, fieldName string, value interface{}, apiVersion int) {
	currentValue := issue.Fields[fieldName]

	// Convert current value to array
	currentArray, ok := currentValue.([]interface{})
	if !ok {
		// Not an array, silently fail
		return
	}

	// Find and remove the value
	oldStr := fmt.Sprintf("%v", currentArray)
	newArray := []interface{}{}
	valueStr := fmt.Sprintf("%v", value)

	for _, item := range currentArray {
		itemStr := fmt.Sprintf("%v", item)
		if itemStr != valueStr {
			// For objects, also try comparing JSON representation
			itemJSON, _ := json.Marshal(item)
			valueJSON, _ := json.Marshal(value)
			if string(itemJSON) != string(valueJSON) {
				newArray = append(newArray, item)
			}
		}
	}

	// Update field
	issue.Fields[fieldName] = newArray
	newStr := fmt.Sprintf("%v", newArray)

	// Track change if something was removed
	if oldStr != newStr {
		s.addChangelogEntryLocked(issue.Key, fieldName, "custom", "", oldStr, "", newStr)
	}
}

// applyEditOperation edits an item (currently only supports comments)
// Caller must hold s.mu lock
func (s *JiraSimulator) applyEditOperation(issue *Issue, fieldName string, value interface{}, apiVersion int) {
	if fieldName != "comment" {
		// Edit operation only supported for comments
		return
	}

	// value should contain comment details including id
	commentData, ok := value.(map[string]interface{})
	if !ok {
		return
	}

	commentIDStr, ok := commentData["id"].(string)
	if !ok {
		return
	}

	// Find and update the comment
	comments := s.comments[issue.Key]
	for _, comment := range comments {
		if comment.ID == commentIDStr {
			// Update comment body if provided
			if body, hasBody := commentData["body"]; hasBody {
				comment.Body = body
				comment.Updated = s.formatTimestamp(time.Now())
			}
			break
		}
	}
}

// handleDeleteIssue deletes an issue
func (s *JiraSimulator) handleDeleteIssue(w http.ResponseWriter, r *http.Request, issueKeyOrID string, apiVersion int) {
	issue := s.getIssueByKeyOrID(issueKeyOrID)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "Issue not found: "+issueKeyOrID)
		return
	}

	s.mu.Lock()
	delete(s.issues, issue.Key)
	delete(s.issues, issue.ID)
	delete(s.comments, issue.Key)
	delete(s.issueProperties, issue.Key)
	delete(s.remoteLinks, issue.Key)
	delete(s.changelog, issue.Key)
	s.mu.Unlock()

	w.WriteHeader(http.StatusNoContent)
}

// handleComments handles comment operations
func (s *JiraSimulator) handleComments(w http.ResponseWriter, r *http.Request, issueKeyOrID string, parts []string, apiVersion int) {
	issue := s.getIssueByKeyOrID(issueKeyOrID)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "Issue not found: "+issueKeyOrID)
		return
	}

	if len(parts) == 0 {
		// /rest/api/3/issue/{issueKeyOrID}/comment
		switch r.Method {
		case http.MethodGet:
			s.handleGetComments(w, r, issue, apiVersion)
		case http.MethodPost:
			s.handleAddComment(w, r, issue, apiVersion)
		default:
			s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		}
		return
	}

	// /rest/api/3/issue/{issueKeyOrID}/comment/{commentID}
	commentID := parts[0]

	switch r.Method {
	case http.MethodGet:
		s.handleGetComment(w, r, issue, commentID, apiVersion)
	case http.MethodPut:
		s.handleUpdateComment(w, r, issue, commentID, apiVersion)
	case http.MethodDelete:
		s.handleDeleteComment(w, r, issue, commentID, apiVersion)
	default:
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleCommentList serves POST /rest/api/3/comment/list — bulk comment fetch
// by ID. Mirrors Jira Cloud's endpoint shape (IDs in body, "values" in
// response). The simulator always inlines properties so callers exercising
// expand=properties see them; production Jira returns them only when expand
// is set, but the simulator doesn't need that distinction yet.
func (s *JiraSimulator) handleCommentList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	want := make(map[string]struct{}, len(req.IDs))
	for _, id := range req.IDs {
		want[id] = struct{}{}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	var found []*Comment
	for _, comments := range s.comments {
		for _, c := range comments {
			if _, ok := want[c.ID]; ok {
				found = append(found, c)
			}
		}
	}

	s.respondJSONWithRequest(w, r, http.StatusOK, struct {
		Values []*Comment `json:"values"`
	}{Values: found})
}

// handleGetComments returns all comments for an issue with pagination support
func (s *JiraSimulator) handleGetComments(w http.ResponseWriter, r *http.Request, issue *Issue, apiVersion int) {
	// Parse query parameters
	query := r.URL.Query()
	startAt := 0
	if startAtStr := query.Get("startAt"); startAtStr != "" {
		if val, err := strconv.Atoi(startAtStr); err == nil && val >= 0 {
			startAt = val
		}
	}

	maxResults := 50 // Default maxResults
	if maxResultsStr := query.Get("maxResults"); maxResultsStr != "" {
		if val, err := strconv.Atoi(maxResultsStr); err == nil && val > 0 {
			maxResults = val
		}
	}

	// Get all comments for the issue
	s.mu.RLock()
	allComments := s.comments[issue.Key]
	s.mu.RUnlock()

	if allComments == nil {
		allComments = []*Comment{}
	}

	total := len(allComments)

	// Apply pagination
	var paginatedComments []*Comment
	if startAt < total {
		end := startAt + maxResults
		if end > total {
			end = total
		}
		paginatedComments = allComments[startAt:end]
	} else {
		paginatedComments = []*Comment{}
	}

	s.respondJSONWithRequest(w, r, http.StatusOK, &CommentPage{
		Comments:   paginatedComments,
		MaxResults: len(paginatedComments),
		Total:      total,
		StartAt:    startAt,
	})
}

// handleAddComment adds a comment to an issue
func (s *JiraSimulator) handleAddComment(w http.ResponseWriter, r *http.Request, issue *Issue, apiVersion int) {
	var req struct {
		Body       interface{}        `json:"body"`
		JSDPublic  *bool              `json:"jsdPublic,omitempty"`
		Visibility *CommentVisibility `json:"visibility,omitempty"`
		Properties []interface{}      `json:"properties,omitempty"`
	}

	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	now := time.Now()
	commentID := s.nextCommentID()

	renderedBody := ""
	if str, ok := req.Body.(string); ok {
		renderedBody = str
	} else {
		renderedBody = extractADFText(req.Body)
	}

	comment := &Comment{
		ID:           commentID,
		Self:         s.baseURLForVersion(apiVersion) + "/issue/" + issue.Key + "/comment/" + commentID,
		Body:         req.Body,
		RenderedBody: renderedBody,
		Author:       s.getDefaultUser(),
		UpdateAuthor: s.getDefaultUser(),
		Created:      s.formatTimestamp(now),
		Updated:      s.formatTimestamp(now),
		JSDPublic:    s.defaultJSDPublic(issue, req.JSDPublic),
		Visibility:   req.Visibility,
		Properties:   parseCommentProperties(req.Properties),
	}

	s.mu.Lock()
	s.comments[issue.Key] = append(s.comments[issue.Key], comment)
	s.mu.Unlock()

	s.respondJSONWithRequest(w, r, http.StatusCreated, comment)
}

// defaultJSDPublic mirrors real Jira: a missing claim on a service_desk
// project means private; on other project types the claim is non-applicable.
func (s *JiraSimulator) defaultJSDPublic(issue *Issue, jsdPublic *bool) *bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.defaultJSDPublicLocked(issue, jsdPublic)
}

// defaultJSDPublicLocked is the s.mu-already-held variant, needed by the
// bulk update path which holds s.mu.Lock() across the call (the RWMutex is
// non-reentrant).
func (s *JiraSimulator) defaultJSDPublicLocked(issue *Issue, jsdPublic *bool) *bool {
	if jsdPublic != nil {
		return jsdPublic
	}
	idx := strings.IndexByte(issue.Key, '-')
	if idx <= 0 {
		return nil
	}
	proj := s.projects[issue.Key[:idx]]
	if proj == nil || proj.ProjectTypeKey != "service_desk" {
		return nil
	}
	private := false
	return &private
}

// handleGetComment retrieves a specific comment
func (s *JiraSimulator) handleGetComment(w http.ResponseWriter, r *http.Request, issue *Issue, commentID string, apiVersion int) {
	s.mu.RLock()
	comments := s.comments[issue.Key]
	s.mu.RUnlock()

	for _, comment := range comments {
		if comment.ID == commentID {
			s.respondJSONWithRequest(w, r, http.StatusOK, comment)
			return
		}
	}

	s.respondError(w, http.StatusNotFound, "Comment not found: "+commentID)
}

// handleUpdateComment updates a comment
func (s *JiraSimulator) handleUpdateComment(w http.ResponseWriter, r *http.Request, issue *Issue, commentID string, apiVersion int) {
	var req struct {
		Body      interface{} `json:"body"`
		JSDPublic *bool       `json:"jsdPublic,omitempty"`
	}

	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	comments := s.comments[issue.Key]
	for i, comment := range comments {
		if comment.ID == commentID {
			comment.Body = req.Body
			if str, ok := req.Body.(string); ok {
				comment.RenderedBody = str
			} else {
				comment.RenderedBody = extractADFText(req.Body)
			}
			comment.Updated = s.formatTimestamp(time.Now())
			if req.JSDPublic != nil {
				comment.JSDPublic = req.JSDPublic
			}
			s.comments[issue.Key][i] = comment
			s.respondJSONWithRequest(w, r, http.StatusOK, comment)
			return
		}
	}

	s.respondError(w, http.StatusNotFound, "Comment not found: "+commentID)
}

// handleDeleteComment deletes a comment
func (s *JiraSimulator) handleDeleteComment(w http.ResponseWriter, r *http.Request, issue *Issue, commentID string, apiVersion int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	comments := s.comments[issue.Key]
	for i, comment := range comments {
		if comment.ID == commentID {
			s.comments[issue.Key] = append(comments[:i], comments[i+1:]...)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	s.respondError(w, http.StatusNotFound, "Comment not found: "+commentID)
}

// handleAttachments handles attachment uploads
func (s *JiraSimulator) handleAttachments(w http.ResponseWriter, r *http.Request, issueKeyOrID string, apiVersion int) {
	if r.Method != http.MethodPost {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	issue := s.getIssueByKeyOrID(issueKeyOrID)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "Issue not found: "+issueKeyOrID)
		return
	}

	// Parse multipart form
	if err := r.ParseMultipartForm(32 << 20); err != nil { // 32 MB max
		s.respondError(w, http.StatusBadRequest, "Failed to parse multipart form: "+err.Error())
		return
	}

	var attachments []*Attachment

	for _, fileHeaders := range r.MultipartForm.File {
		for _, fileHeader := range fileHeaders {
			file, err := fileHeader.Open()
			if err != nil {
				s.respondError(w, http.StatusBadRequest, "Failed to open uploaded file: "+err.Error())
				return
			}

			data, err := io.ReadAll(file)
			file.Close()
			if err != nil {
				s.respondError(w, http.StatusBadRequest, "Failed to read uploaded file: "+err.Error())
				return
			}

			attachmentID := s.nextAttachmentID()
			now := time.Now()
			mediaID := generateMediaID()

			attachment := &Attachment{
				ID:       attachmentID,
				Self:     s.baseURLForVersion(apiVersion) + "/attachment/" + attachmentID,
				Filename: fileHeader.Filename,
				Author:   s.getDefaultUser(),
				Created:  s.formatTimestamp(now),
				Size:     len(data),
				MimeType: fileHeader.Header.Get("Content-Type"),
				Content:  s.baseURL() + "/secure/attachment/" + attachmentID + "/" + fileHeader.Filename,
				MediaID:  mediaID,
			}

			if err := s.storeAttachment(issue, attachment, data); err != nil {
				s.respondError(w, http.StatusBadRequest, err.Error())
				return
			}

			attachments = append(attachments, attachment)
		}
	}

	s.respondJSON(w, http.StatusOK, attachments)
}

// storeAttachment records an uploaded attachment and appends it to the issue's
// attachment field.
func (s *JiraSimulator) storeAttachment(issue *Issue, attachment *Attachment, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var attachmentList []interface{}
	if existing := issue.Fields["attachment"]; existing != nil {
		list, ok := existing.([]interface{})
		if !ok {
			return fmt.Errorf("attachment field of issue %s is %T, not a list", issue.Key, existing)
		}
		attachmentList = list
	}

	s.attachments[attachment.ID] = attachment
	s.attachmentData[attachment.ID] = data
	s.attachmentByMediaID[attachment.MediaID] = attachment
	issue.Fields["attachment"] = append(attachmentList, attachment)
	return nil
}

// handleGetAttachment retrieves attachment metadata
func (s *JiraSimulator) handleGetAttachment(w http.ResponseWriter, r *http.Request, attachmentID string) {
	s.mu.RLock()
	attachment := s.attachments[attachmentID]
	s.mu.RUnlock()

	if attachment == nil {
		s.respondError(w, http.StatusNotFound, "Attachment not found: "+attachmentID)
		return
	}

	s.respondJSON(w, http.StatusOK, attachment)
}

// handleDeleteAttachment deletes an attachment
func (s *JiraSimulator) handleDeleteAttachment(w http.ResponseWriter, r *http.Request, attachmentID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.attachments[attachmentID]; !ok {
		s.respondError(w, http.StatusNotFound, "Attachment not found: "+attachmentID)
		return
	}

	delete(s.attachments, attachmentID)
	delete(s.attachmentData, attachmentID)

	// Remove from issues (would need to iterate all issues in real impl)
	// For simplicity, we'll skip this step

	w.WriteHeader(http.StatusNoContent)
}

// handleTransitions handles workflow transitions
func (s *JiraSimulator) handleTransitions(w http.ResponseWriter, r *http.Request, issueKeyOrID string, apiVersion int) {
	issue := s.getIssueByKeyOrID(issueKeyOrID)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "Issue not found: "+issueKeyOrID)
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.handleGetTransitions(w, r, issue, apiVersion)
	case http.MethodPost:
		s.handleDoTransition(w, r, issue, apiVersion)
	default:
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleGetTransitions returns available transitions for an issue
func (s *JiraSimulator) handleGetTransitions(w http.ResponseWriter, r *http.Request, issue *Issue, apiVersion int) {
	// Get issue type from issue fields
	issueTypeData, ok := issue.Fields["issuetype"].(map[string]interface{})
	if !ok {
		s.respondError(w, http.StatusInternalServerError, "Invalid issue type data")
		return
	}

	issueTypeID, ok := issueTypeData["id"].(string)
	if !ok {
		s.respondError(w, http.StatusInternalServerError, "Invalid issue type ID")
		return
	}

	// Get current status
	statusData, ok := issue.Fields["status"].(*Status)
	if !ok {
		s.respondError(w, http.StatusInternalServerError, "Invalid status data")
		return
	}

	s.mu.RLock()
	workflowTransitions := s.transitions[issueTypeID]
	s.mu.RUnlock()

	var availableTransitions []interface{}

	if workflowTransitions != nil {
		for _, trans := range workflowTransitions.Transitions {
			if trans.From != nil && strings.EqualFold(trans.From.Name, statusData.Name) {
				for _, target := range trans.Targets {
					availableTransitions = append(availableTransitions, map[string]interface{}{
						"id":          target.ID,
						"name":        target.Name,
						"to":          target.To,
						"hasScreen":   target.HasScreen,
						"isGlobal":    target.IsGlobal,
						"isAvailable": target.IsAvailable,
					})
				}
			}
		}
	}

	s.respondJSON(w, http.StatusOK, map[string]interface{}{
		"expand":      "transitions",
		"transitions": availableTransitions,
	})
}

// handleDoTransition performs a workflow transition
func (s *JiraSimulator) handleDoTransition(w http.ResponseWriter, r *http.Request, issue *Issue, apiVersion int) {
	var req struct {
		Transition struct {
			ID string `json:"id"`
		} `json:"transition"`
		Fields map[string]interface{} `json:"fields,omitempty"`
		Update map[string]interface{} `json:"update,omitempty"`
	}

	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Get issue type
	issueTypeData, ok := issue.Fields["issuetype"].(map[string]interface{})
	if !ok {
		s.respondError(w, http.StatusInternalServerError, "Invalid issue type data")
		return
	}

	issueTypeID, ok := issueTypeData["id"].(string)
	if !ok {
		s.respondError(w, http.StatusInternalServerError, "Invalid issue type ID")
		return
	}

	// Get current status
	currentStatus, ok := issue.Fields["status"].(*Status)
	if !ok {
		s.respondError(w, http.StatusInternalServerError, "Invalid status data")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	workflowTransitions := s.transitions[issueTypeID]
	if workflowTransitions == nil {
		s.respondError(w, http.StatusBadRequest, "No transitions configured for issue type")
		return
	}

	// Find the transition
	var newStatus *Status
	for _, trans := range workflowTransitions.Transitions {
		if trans.From != nil && strings.EqualFold(trans.From.Name, currentStatus.Name) {
			for _, target := range trans.Targets {
				if target.ID == req.Transition.ID {
					newStatus = target.To
					break
				}
			}
		}
		if newStatus != nil {
			break
		}
	}

	if newStatus == nil {
		s.respondError(w, http.StatusBadRequest, "Invalid transition: "+req.Transition.ID)
		return
	}

	// Update status
	oldStatusName := currentStatus.Name
	issue.Fields["status"] = newStatus
	issue.Fields["updated"] = s.formatTimestamp(time.Now())
	issue.UpdatedDate = time.Now()

	// Update other fields if provided
	for k, v := range req.Fields {
		issue.Fields[k] = v
	}

	// Add changelog entry
	s.addChangelogEntryLocked(issue.Key, "status", "jira", currentStatus.ID, oldStatusName, newStatus.ID, newStatus.Name)

	// Handle update operations (like adding comments)
	if commentOps, ok := req.Update["comment"].([]interface{}); ok {
		for _, op := range commentOps {
			opMap, ok := op.(map[string]interface{})
			if !ok {
				continue
			}
			if addComment, ok := opMap["add"].(map[string]interface{}); ok {
				if body, ok := addComment["body"]; ok {
					now := time.Now()
					commentID := s.nextCommentID()

					// Create rendered body from the comment
					renderedBody := ""
					if str, ok := body.(string); ok {
						renderedBody = str
					} else {
						// For structured body, convert to string representation
						renderedBody = fmt.Sprintf("%v", body)
					}

					comment := &Comment{
						ID:           commentID,
						Self:         s.baseURLForVersion(apiVersion) + "/issue/" + issue.Key + "/comment/" + commentID,
						Body:         body,
						RenderedBody: renderedBody,
						Author:       s.getDefaultUser(),
						UpdateAuthor: s.getDefaultUser(),
						Created:      s.formatTimestamp(now),
						Updated:      s.formatTimestamp(now),
					}
					s.comments[issue.Key] = append(s.comments[issue.Key], comment)
				}
			}
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

// handleProperties handles issue properties
func (s *JiraSimulator) handleProperties(w http.ResponseWriter, r *http.Request, issueKeyOrID string, parts []string, apiVersion int) {
	issue := s.getIssueByKeyOrID(issueKeyOrID)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "Issue not found: "+issueKeyOrID)
		return
	}

	if len(parts) == 0 {
		// GET /rest/api/3/issue/{issueKeyOrID}/properties
		if r.Method == http.MethodGet {
			s.handleGetProperties(w, r, issue, apiVersion)
		} else {
			s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		}
		return
	}

	propertyKey := parts[0]

	switch r.Method {
	case http.MethodGet:
		s.handleGetProperty(w, r, issue, propertyKey, apiVersion)
	case http.MethodPut:
		s.handleSetProperty(w, r, issue, propertyKey, apiVersion)
	case http.MethodDelete:
		s.handleDeleteProperty(w, r, issue, propertyKey, apiVersion)
	default:
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleGetProperties returns all properties for an issue
func (s *JiraSimulator) handleGetProperties(w http.ResponseWriter, r *http.Request, issue *Issue, apiVersion int) {
	s.mu.RLock()
	props := s.issueProperties[issue.Key]
	s.mu.RUnlock()

	var keys []map[string]interface{}
	for key := range props {
		keys = append(keys, map[string]interface{}{
			"self": s.baseURLForVersion(apiVersion) + "/issue/" + issue.Key + "/properties/" + key,
			"key":  key,
		})
	}

	if keys == nil {
		keys = []map[string]interface{}{}
	}

	s.respondJSON(w, http.StatusOK, map[string]interface{}{
		"keys": keys,
	})
}

// handleGetProperty returns a specific property
func (s *JiraSimulator) handleGetProperty(w http.ResponseWriter, r *http.Request, issue *Issue, propertyKey string, apiVersion int) {
	s.mu.RLock()
	props := s.issueProperties[issue.Key]
	metadata, ok := props[propertyKey]
	s.mu.RUnlock()

	if !ok {
		s.respondError(w, http.StatusNotFound, "Property not found: "+propertyKey)
		return
	}

	s.respondJSON(w, http.StatusOK, map[string]interface{}{
		"key":   propertyKey,
		"value": metadata.Value,
	})
}

// handleSetProperty sets a property value
func (s *JiraSimulator) handleSetProperty(w http.ResponseWriter, r *http.Request, issue *Issue, propertyKey string, apiVersion int) {
	var value interface{}
	if err := s.parseRequestBody(r, &value); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.mu.Lock()
	if s.issueProperties[issue.Key] == nil {
		s.issueProperties[issue.Key] = make(map[string]*PropertyMetadata)
	}
	s.issueProperties[issue.Key][propertyKey] = &PropertyMetadata{
		Value:   value,
		Updated: time.Now(),
	}
	s.mu.Unlock()

	w.WriteHeader(http.StatusCreated)
}

// handleDeleteProperty deletes a property
func (s *JiraSimulator) handleDeleteProperty(w http.ResponseWriter, r *http.Request, issue *Issue, propertyKey string, apiVersion int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	props := s.issueProperties[issue.Key]
	if _, ok := props[propertyKey]; !ok {
		s.respondError(w, http.StatusNotFound, "Property not found: "+propertyKey)
		return
	}

	delete(props, propertyKey)
	w.WriteHeader(http.StatusNoContent)
}

// handleRemoteLinks handles remote link operations
func (s *JiraSimulator) handleRemoteLinks(w http.ResponseWriter, r *http.Request, issueKeyOrID string, parts []string, apiVersion int) {
	issue := s.getIssueByKeyOrID(issueKeyOrID)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "Issue not found: "+issueKeyOrID)
		return
	}

	if len(parts) == 0 {
		// /rest/api/3/issue/{issueKeyOrID}/remotelink
		switch r.Method {
		case http.MethodGet:
			s.handleGetRemoteLinks(w, r, issue, apiVersion)
		case http.MethodPost:
			s.handleCreateRemoteLink(w, r, issue, apiVersion)
		default:
			s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		}
		return
	}

	linkID := parts[0]

	switch r.Method {
	case http.MethodGet:
		s.handleGetRemoteLink(w, r, issue, linkID, apiVersion)
	case http.MethodPut:
		s.handleUpdateRemoteLink(w, r, issue, linkID, apiVersion)
	case http.MethodDelete:
		s.handleDeleteRemoteLink(w, r, issue, linkID, apiVersion)
	default:
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleGetRemoteLinks returns all remote links for an issue
func (s *JiraSimulator) handleGetRemoteLinks(w http.ResponseWriter, r *http.Request, issue *Issue, apiVersion int) {
	s.mu.RLock()
	links := s.remoteLinks[issue.Key]
	s.mu.RUnlock()

	var linkList []*RemoteLink
	for _, link := range links {
		linkList = append(linkList, link)
	}

	if linkList == nil {
		linkList = []*RemoteLink{}
	}

	s.respondJSON(w, http.StatusOK, linkList)
}

// handleCreateRemoteLink creates a remote link
func (s *JiraSimulator) handleCreateRemoteLink(w http.ResponseWriter, r *http.Request, issue *Issue, apiVersion int) {
	var req RemoteLink
	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	linkID := s.nextLinkID()
	linkIDInt, _ := strconv.Atoi(linkID)
	req.ID = linkIDInt
	req.Self = s.baseURLForVersion(apiVersion) + "/issue/" + issue.Key + "/remotelink/" + linkID

	s.mu.Lock()
	if s.remoteLinks[issue.Key] == nil {
		s.remoteLinks[issue.Key] = make(map[string]*RemoteLink)
	}
	s.remoteLinks[issue.Key][linkID] = &req
	s.mu.Unlock()

	s.respondJSON(w, http.StatusCreated, map[string]interface{}{
		"id":   linkIDInt,
		"self": req.Self,
	})
}

// handleGetRemoteLink retrieves a specific remote link
func (s *JiraSimulator) handleGetRemoteLink(w http.ResponseWriter, r *http.Request, issue *Issue, linkID string, apiVersion int) {
	s.mu.RLock()
	link := s.remoteLinks[issue.Key][linkID]
	s.mu.RUnlock()

	if link == nil {
		s.respondError(w, http.StatusNotFound, "Remote link not found: "+linkID)
		return
	}

	s.respondJSON(w, http.StatusOK, link)
}

// handleUpdateRemoteLink updates a remote link
func (s *JiraSimulator) handleUpdateRemoteLink(w http.ResponseWriter, r *http.Request, issue *Issue, linkID string, apiVersion int) {
	var req RemoteLink
	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.remoteLinks[issue.Key] == nil || s.remoteLinks[issue.Key][linkID] == nil {
		s.respondError(w, http.StatusNotFound, "Remote link not found: "+linkID)
		return
	}

	linkIDInt, _ := strconv.Atoi(linkID)
	req.ID = linkIDInt
	req.Self = s.baseURLForVersion(apiVersion) + "/issue/" + issue.Key + "/remotelink/" + linkID
	s.remoteLinks[issue.Key][linkID] = &req

	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteRemoteLink deletes a remote link
func (s *JiraSimulator) handleDeleteRemoteLink(w http.ResponseWriter, r *http.Request, issue *Issue, linkID string, apiVersion int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.remoteLinks[issue.Key] == nil || s.remoteLinks[issue.Key][linkID] == nil {
		s.respondError(w, http.StatusNotFound, "Remote link not found: "+linkID)
		return
	}

	delete(s.remoteLinks[issue.Key], linkID)
	w.WriteHeader(http.StatusNoContent)
}

// handleChangelog returns the changelog for an issue
func (s *JiraSimulator) handleChangelog(w http.ResponseWriter, r *http.Request, issueKeyOrID string, apiVersion int) {
	if r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	issue := s.getIssueByKeyOrID(issueKeyOrID)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "Issue not found: "+issueKeyOrID)
		return
	}

	s.mu.RLock()
	changelog := s.changelog[issue.Key]
	s.mu.RUnlock()

	if changelog == nil {
		changelog = []*ChangelogEntry{}
	}

	startAt := 0
	maxResults := 100

	// Parse pagination parameters
	if startAtStr := r.URL.Query().Get("startAt"); startAtStr != "" {
		if val, err := strconv.Atoi(startAtStr); err == nil {
			startAt = val
		}
	}

	if maxResultsStr := r.URL.Query().Get("maxResults"); maxResultsStr != "" {
		if val, err := strconv.Atoi(maxResultsStr); err == nil {
			maxResults = val
		}
	}

	end := startAt + maxResults
	if end > len(changelog) {
		end = len(changelog)
	}

	var page []*ChangelogEntry
	if startAt < len(changelog) {
		page = changelog[startAt:end]
	} else {
		page = []*ChangelogEntry{}
	}

	s.respondJSON(w, http.StatusOK, map[string]interface{}{
		"startAt":    startAt,
		"maxResults": maxResults,
		"total":      len(changelog),
		"isLast":     end >= len(changelog),
		"values":     page,
	})
}

// handleProject handles project operations including createmeta
func (s *JiraSimulator) handleProject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	apiVersion := s.getAPIVersion(r)
	path := strings.TrimPrefix(r.URL.Path, fmt.Sprintf("/rest/api/%d/project/", apiVersion))
	parts := strings.Split(path, "/")

	if len(parts) == 0 || parts[0] == "" {
		s.respondError(w, http.StatusBadRequest, "Project key or ID required")
		return
	}

	projectKeyOrID := parts[0]

	// Check for createmeta endpoint: /rest/api/3/issue/createmeta/{projectKeyOrID}/issuetypes/{issueTypeID}
	if len(parts) >= 3 && parts[1] == "issuetypes" {
		apiVersion := s.getAPIVersion(r)
		s.handleCreateMeta(w, r, projectKeyOrID, parts[2], apiVersion)
		return
	}

	project := s.getProjectByKeyOrID(projectKeyOrID)
	if project == nil {
		s.respondError(w, http.StatusNotFound, "Project not found: "+projectKeyOrID)
		return
	}

	s.respondJSONWithRequest(w, r, http.StatusOK, project)
}

// The simulator buffers the entire search body before parsing JQL.
// A 1 MiB (1,048,576-byte) limit bounds that read while leaving room
// for the query, field list, and pagination parameters.
const maxSearchBodyBytes = 1 << 20

func (s *JiraSimulator) readSearchBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxSearchBodyBytes)
	if err := s.parseRequestBody(r, dst); err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			s.respondError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Search request body exceeds %d bytes", sizeErr.Limit))
		} else {
			s.respondError(w, http.StatusBadRequest, err.Error())
		}
		return false
	}
	return true
}

// handleSearch handles the deprecated /rest/api/3/search endpoint
func (s *JiraSimulator) handleSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var jql string
	var startAt, maxResults int

	if r.Method == http.MethodPost {
		var req struct {
			JQL        string   `json:"jql"`
			StartAt    int      `json:"startAt"`
			MaxResults int      `json:"maxResults"`
			Fields     []string `json:"fields"`
		}

		if !s.readSearchBody(w, r, &req) {
			return
		}

		jql = req.JQL
		startAt = req.StartAt
		maxResults = req.MaxResults
		// TODO: implement field filtering if needed
		// fields = req.Fields
	} else {
		jql = r.URL.Query().Get("jql")
		startAt, _ = strconv.Atoi(r.URL.Query().Get("startAt"))
		maxResults, _ = strconv.Atoi(r.URL.Query().Get("maxResults"))
		// TODO: implement field filtering if needed
		// if fieldsParam := r.URL.Query().Get("fields"); fieldsParam != "" {
		// 	fields = strings.Split(fieldsParam, ",")
		// }
	}

	if maxResults == 0 {
		maxResults = 50
	}

	// Get all unique issues
	s.mu.RLock()
	var issues []*Issue
	seen := make(map[string]bool)
	for _, issue := range s.issues {
		if !seen[issue.Key] {
			seen[issue.Key] = true
			issues = append(issues, issue)
		}
	}
	s.mu.RUnlock()

	// Filter issues using JQL parser
	filteredIssues, err := s.filterIssuesByJQL(issues, jql)
	if err != nil {
		s.respondError(w, http.StatusBadRequest, "Invalid JQL: "+err.Error())
		return
	}

	// Apply pagination
	total := len(filteredIssues)
	end := startAt + maxResults
	if end > total {
		end = total
	}

	var pageIssues []*Issue
	if startAt < total {
		pageIssues = filteredIssues[startAt:end]
	}

	// Build response
	var issueResults []map[string]interface{}
	for _, issue := range pageIssues {
		result := map[string]interface{}{
			"id":     issue.ID,
			"key":    issue.Key,
			"self":   issue.Self,
			"fields": issue.Fields,
		}
		issueResults = append(issueResults, result)
	}

	if issueResults == nil {
		issueResults = []map[string]interface{}{}
	}

	s.respondJSON(w, http.StatusOK, map[string]interface{}{
		"expand":     "schema,names",
		"startAt":    startAt,
		"maxResults": maxResults,
		"total":      total,
		"issues":     issueResults,
	})
}

// handleSearchJQL handles the new /rest/api/3/search/jql endpoint
func (s *JiraSimulator) handleSearchJQL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var jql string
	var startAt, maxResults int
	var nextPageToken string

	if r.Method == http.MethodPost {
		var req struct {
			JQL           string   `json:"jql"`
			NextPageToken string   `json:"nextPageToken"`
			MaxResults    int      `json:"maxResults"`
			Fields        []string `json:"fields"`
		}

		if !s.readSearchBody(w, r, &req) {
			return
		}

		jql = req.JQL
		nextPageToken = req.NextPageToken
		maxResults = req.MaxResults
		// TODO: implement field filtering if needed
		// fields = req.Fields
	} else {
		jql = r.URL.Query().Get("jql")
		nextPageToken = r.URL.Query().Get("nextPageToken")
		maxResults, _ = strconv.Atoi(r.URL.Query().Get("maxResults"))
		// TODO: implement field filtering if needed
		// if fieldsParam := r.URL.Query().Get("fields"); fieldsParam != "" {
		// 	fields = strings.Split(fieldsParam, ",")
		// }
	}

	if maxResults == 0 {
		maxResults = 50
	}

	// Decode nextPageToken to get startAt
	// For simplicity, we encode startAt as the token
	if nextPageToken != "" {
		startAt, _ = strconv.Atoi(nextPageToken)
	}

	// Get all unique issues
	s.mu.RLock()
	var issues []*Issue
	seen := make(map[string]bool)
	for _, issue := range s.issues {
		if !seen[issue.Key] {
			seen[issue.Key] = true
			issues = append(issues, issue)
		}
	}
	s.mu.RUnlock()

	// Filter issues using JQL parser
	filteredIssues, err := s.filterIssuesByJQL(issues, jql)
	if err != nil {
		s.respondError(w, http.StatusBadRequest, "Invalid JQL: "+err.Error())
		return
	}

	// Apply pagination
	total := len(filteredIssues)
	end := startAt + maxResults
	if end > total {
		end = total
	}

	var pageIssues []*Issue
	if startAt < total {
		pageIssues = filteredIssues[startAt:end]
	}

	// Build response
	var issueResults []map[string]interface{}
	for _, issue := range pageIssues {
		result := map[string]interface{}{
			"id":     issue.ID,
			"key":    issue.Key,
			"self":   issue.Self,
			"fields": issue.Fields,
		}
		issueResults = append(issueResults, result)
	}

	if issueResults == nil {
		issueResults = []map[string]interface{}{}
	}

	// Build response with new format
	response := map[string]interface{}{
		"isLast": end >= total,
		"issues": issueResults,
	}

	// Add nextPageToken if there are more results
	if end < total {
		response["nextPageToken"] = strconv.Itoa(end)
	}

	s.respondJSONWithRequest(w, r, http.StatusOK, response)
}

// filterIssuesByJQL resolves relative date literals, parses the JQL query, and
// returns the subset of issues that match it.
func (s *JiraSimulator) filterIssuesByJQL(issues []*Issue, jqlStr string) ([]*Issue, error) {
	if jqlStr == "" {
		return issues, nil
	}

	// Resolve JIRA relative date literals (e.g. -90d) before parsing so the
	// JQL engine receives standard absolute timestamps.
	jqlStr = resolveRelativeDates(jqlStr, time.Now())

	// Parse JQL query (empty username — jirasim has no authentication yet).
	query, err := jql.ParseForJirasimWithUser(jqlStr, "")
	if err != nil {
		return nil, fmt.Errorf("failed to parse JQL: %w", err)
	}

	var filtered []*Issue
	for _, issue := range issues {
		fieldSource := s.newIssueFieldSource(issue)
		// Pass raw Fields so the adapter can extract the project key correctly.
		adapter := jql.NewIssueFieldSourceAdapterWithRawFields(fieldSource, issue.Fields)

		matches, err := query.Match(adapter)
		if err != nil {
			return nil, fmt.Errorf("failed to match issue: %w", err)
		}

		if matches {
			filtered = append(filtered, issue)
		}
	}

	return filtered, nil
}

// handleAttachmentOps handles attachment get/delete operations
func (s *JiraSimulator) handleAttachmentOps(w http.ResponseWriter, r *http.Request) {
	apiVersion := s.getAPIVersion(r)
	path := strings.TrimPrefix(r.URL.Path, fmt.Sprintf("/rest/api/%d/attachment/", apiVersion))
	attachmentID := strings.Split(path, "/")[0]

	switch r.Method {
	case http.MethodGet:
		s.handleGetAttachment(w, r, attachmentID)
	case http.MethodDelete:
		s.handleDeleteAttachment(w, r, attachmentID)
	default:
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleCreateMetaRoute handles the createmeta route
func (s *JiraSimulator) handleCreateMetaRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	// Parse path: /rest/api/{version}/issue/createmeta/{projectKeyOrID}/issuetypes/{issueTypeID}
	apiVersion := s.getAPIVersion(r)
	path := strings.TrimPrefix(r.URL.Path, fmt.Sprintf("/rest/api/%d/issue/createmeta/", apiVersion))
	parts := strings.Split(path, "/")

	if len(parts) < 3 || parts[1] != "issuetypes" {
		s.respondError(w, http.StatusBadRequest, "Invalid createmeta path")
		return
	}

	projectKeyOrID := parts[0]
	issueTypeID := parts[2]

	s.handleCreateMeta(w, r, projectKeyOrID, issueTypeID, apiVersion)
}

// handleCreateMeta handles the createmeta endpoint
func (s *JiraSimulator) handleCreateMeta(w http.ResponseWriter, r *http.Request, projectKeyOrID, issueTypeID string, apiVersion int) {
	project := s.getProjectByKeyOrID(projectKeyOrID)
	if project == nil {
		s.respondError(w, http.StatusNotFound, "Project not found: "+projectKeyOrID)
		return
	}

	s.mu.RLock()
	issueType := s.issueTypes[issueTypeID]
	fields := s.fields
	s.mu.RUnlock()

	if issueType == nil {
		s.respondError(w, http.StatusNotFound, "Issue type not found: "+issueTypeID)
		return
	}

	// Build field metadata from all available fields as an array
	var fieldArray []map[string]interface{}

	// Required fields for all issue types
	requiredFields := map[string]bool{
		"summary":   true,
		"project":   true,
		"issuetype": true,
	}

	// Add parent field requirement for subtasks
	if issueType.Subtask {
		requiredFields["parent"] = true
	}

	// Skip certain system fields that shouldn't be settable on creation
	skipFields := map[string]bool{
		"created":        true,
		"updated":        true,
		"resolutiondate": true,
		"creator":        true,
		"status":         true,
		"statusCategory": true,
		"issuelinks":     true,
		"attachment":     true,
		"comment":        true,
		"timetracking":   true,
	}

	for _, field := range fields {
		if skipFields[field.ID] {
			continue
		}

		// v2 servers omit the "key" field; fall back to "id" so field lookup works.
		fieldKey := field.Key
		if fieldKey == "" {
			fieldKey = field.ID
		}

		// Build field metadata
		fieldMeta := map[string]interface{}{
			"required":        requiredFields[field.ID],
			"name":            field.Name,
			"key":             fieldKey,
			"fieldId":         fieldKey,
			"hasDefaultValue": false,
			"operations":      []string{"set"},
		}

		// Add schema if present
		if field.Schema != nil {
			fieldMeta["schema"] = field.Schema
		}

		// Add allowedValues for certain field types if applicable
		if field.Schema != nil {
			switch field.Schema.Type {
			case "priority":
				fieldMeta["allowedValues"] = []map[string]interface{}{
					{
						"id":      "1",
						"name":    "Highest",
						"iconUrl": s.baseURL() + "/images/icons/priorities/highest.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/1",
					},
					{
						"id":      "2",
						"name":    "High",
						"iconUrl": s.baseURL() + "/images/icons/priorities/high.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/2",
					},
					{
						"id":      "3",
						"name":    "Medium",
						"iconUrl": s.baseURL() + "/images/icons/priorities/medium.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/3",
					},
					{
						"id":      "4",
						"name":    "Low",
						"iconUrl": s.baseURL() + "/images/icons/priorities/low.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/4",
					},
					{
						"id":      "5",
						"name":    "Lowest",
						"iconUrl": s.baseURL() + "/images/icons/priorities/lowest.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/5",
					},
				}
			case "issuetype":
				// Return issue types for this project
				var issueTypes []map[string]interface{}
				for _, it := range project.IssueTypes {
					issueTypes = append(issueTypes, map[string]interface{}{
						"id":          it.ID,
						"name":        it.Name,
						"description": it.Description,
						"iconUrl":     it.IconURL,
						"subtask":     it.Subtask,
						"self":        s.baseURLForVersion(apiVersion) + "/issuetype/" + it.ID,
					})
				}
				fieldMeta["allowedValues"] = issueTypes
			case "project":
				fieldMeta["allowedValues"] = []map[string]interface{}{
					{
						"id":   project.ID,
						"key":  project.Key,
						"name": project.Name,
						"self": s.baseURLForVersion(apiVersion) + "/project/" + project.Key,
					},
				}
			}
		}

		fieldArray = append(fieldArray, fieldMeta)
	}

	response := map[string]interface{}{
		"maxResults": len(fieldArray),
		"startAt":    0,
		"total":      len(fieldArray),
		"fields":     fieldArray,
	}

	s.respondJSON(w, http.StatusOK, response)
}

// handleServerInfo returns server information
func (s *JiraSimulator) handleServerInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	s.mu.RLock()
	// Make a copy of serverInfo to avoid modifying the original
	response := make(map[string]interface{})
	for k, v := range s.serverInfo {
		response[k] = v
	}
	s.mu.RUnlock()

	// Override baseUrl and serverTime with dynamic values
	response["baseUrl"] = s.baseURL()
	response["serverTime"] = s.formatTimestamp(time.Now())

	s.respondJSON(w, http.StatusOK, response)
}

// buildIssueFields builds the fields map with proper formatting for special fields like comments
func (s *JiraSimulator) buildIssueFields(issue *Issue, fieldsParam string) map[string]interface{} {
	// Start with all issue fields
	fields := make(map[string]interface{})
	for k, v := range issue.Fields {
		fields[k] = v
	}

	// Add comment field as CommentPage if not explicitly excluded.
	// "-comment" in the fields param means exclude comments.
	shouldIncludeComment := fieldsParam == "" || fieldsParam == "*all" ||
		(strings.Contains(fieldsParam, "comment") && !strings.Contains(fieldsParam, "-comment"))
	if shouldIncludeComment {
		s.mu.RLock()
		comments := s.comments[issue.Key]
		s.mu.RUnlock()

		if comments == nil {
			comments = []*Comment{}
		}

		fields["comment"] = &CommentPage{
			Comments:   comments,
			MaxResults: len(comments),
			Total:      len(comments),
			StartAt:    0,
		}
	}

	// Expand components field if present
	if componentsValue, hasComponents := fields["components"]; hasComponents {
		fields["components"] = s.expandComponents(issue, componentsValue)
	}

	// Filter fields if specific ones were requested.
	// Jira supports "*all" meaning all fields, "-field" meaning exclude that field,
	// and plain field names meaning include only those fields.
	if fieldsParam != "" && fieldsParam != "*all" {
		requestedFields := strings.Split(fieldsParam, ",")
		hasAll := false
		var excludeSet []string
		var includeList []string
		for _, field := range requestedFields {
			field = strings.TrimSpace(field)
			if field == "*all" {
				hasAll = true
			} else if strings.HasPrefix(field, "-") {
				excludeSet = append(excludeSet, strings.TrimPrefix(field, "-"))
			} else {
				includeList = append(includeList, field)
			}
		}
		if hasAll {
			// Include all fields except explicitly excluded ones
			for _, ex := range excludeSet {
				delete(fields, ex)
			}
			return fields
		}
		// Only include explicitly listed fields
		filteredFields := make(map[string]interface{})
		for _, field := range includeList {
			if val, ok := fields[field]; ok {
				filteredFields[field] = val
			}
		}
		return filteredFields
	}

	return fields
}

// handleCommentInFields processes comments from the fields section and adds them to the comments map
// Caller must hold s.mu lock
func (s *JiraSimulator) handleCommentInFields(issue *Issue, value interface{}, apiVersion int) {
	// Support both string and object formats
	var commentBody interface{}

	if str, ok := value.(string); ok {
		// Simple string comment
		commentBody = str
	} else if commentMap, ok := value.(map[string]interface{}); ok {
		// Comment object
		commentBody = commentMap
	} else {
		// Unsupported format
		return
	}

	// Create a proper Comment object
	commentID := s.nextCommentID()

	// Create rendered body from the comment
	renderedBody := ""
	if str, ok := commentBody.(string); ok {
		renderedBody = str
	} else {
		// For structured body, convert to string representation
		renderedBody = fmt.Sprintf("%v", commentBody)
	}

	comment := &Comment{
		ID:           commentID,
		Self:         s.baseURLForVersion(apiVersion) + "/issue/" + issue.Key + "/comment/" + commentID,
		Body:         commentBody,
		RenderedBody: renderedBody,
		Author:       s.getDefaultUser(),
		UpdateAuthor: s.getDefaultUser(),
		Created:      s.formatTimestamp(time.Now()),
		Updated:      s.formatTimestamp(time.Now()),
	}

	// Add to comments map
	if s.comments[issue.Key] == nil {
		s.comments[issue.Key] = []*Comment{}
	}
	s.comments[issue.Key] = append(s.comments[issue.Key], comment)
}

// normalizeComponentsField ensures components is always an array, never a scalar
func (s *JiraSimulator) normalizeComponentsField(value interface{}) interface{} {
	// If it's already an array, return as-is
	if _, ok := value.([]interface{}); ok {
		return value
	}

	// If it's a string (component name), wrap it in a component object and then an array
	if str, ok := value.(string); ok {
		return []interface{}{
			map[string]interface{}{"name": str},
		}
	}

	// If it's a map (single component object), wrap it in an array
	if compMap, ok := value.(map[string]interface{}); ok {
		return []interface{}{compMap}
	}

	// For any other type, return as-is (will likely fail validation later)
	return value
}

// expandComponents expands component IDs to full component objects
func (s *JiraSimulator) expandComponents(issue *Issue, componentsValue interface{}) interface{} {
	// If components is nil or not an array, return as-is
	componentsArray, ok := componentsValue.([]interface{})
	if !ok {
		return componentsValue
	}

	// Get the project for this issue
	projectField, hasProject := issue.Fields["project"]
	if !hasProject {
		return componentsValue
	}

	projectMap, ok := projectField.(map[string]interface{})
	if !ok {
		return componentsValue
	}

	projectKey, hasKey := projectMap["key"].(string)
	if !hasKey {
		return componentsValue
	}

	s.mu.RLock()
	project, projectExists := s.projects[projectKey]
	s.mu.RUnlock()

	if !projectExists || project.Components == nil {
		return componentsValue
	}

	// Build maps for component lookup by ID and name
	componentByID := make(map[string]*Component)
	componentByName := make(map[string]*Component)
	for _, comp := range project.Components {
		componentByID[comp.ID] = comp
		componentByName[comp.Name] = comp
	}

	// Expand each component
	expandedComponents := make([]interface{}, 0, len(componentsArray))
	for _, compValue := range componentsArray {
		compMap, ok := compValue.(map[string]interface{})
		if !ok {
			continue
		}

		var fullComponent *Component

		// Try to look up by ID first
		if compID, hasID := compMap["id"].(string); hasID {
			fullComponent = componentByID[compID]
		}

		// If not found by ID, try by name
		if fullComponent == nil {
			if compName, hasName := compMap["name"].(string); hasName {
				fullComponent = componentByName[compName]
			}
		}

		if fullComponent != nil {
			// Component found - return full object
			expandedComponents = append(expandedComponents, map[string]interface{}{
				"self":        fullComponent.Self,
				"id":          fullComponent.ID,
				"name":        fullComponent.Name,
				"description": fullComponent.Description,
			})
		} else {
			// Component not found, keep original
			expandedComponents = append(expandedComponents, compValue)
		}
	}

	return expandedComponents
}

// buildRenderedFields wraps field values in <span> tags for rendering
func (s *JiraSimulator) buildRenderedFields(issue *Issue) map[string]interface{} {
	renderedFields := make(map[string]interface{})

	for key, value := range issue.Fields {
		// Convert value to string representation and wrap in span
		var rendered string
		switch v := value.(type) {
		case string:
			rendered = fmt.Sprintf("<span>%s</span>", v)
		case nil:
			rendered = "null"
		default:
			// For complex types (objects, arrays), just wrap as-is
			renderedFields[key] = value
			continue
		}
		renderedFields[key] = rendered
	}

	return renderedFields
}

// buildFieldNames returns a map of field key to display name for all fields
func (s *JiraSimulator) buildFieldNames() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	names := make(map[string]string)
	for _, field := range s.fields {
		names[field.Key] = field.Name
	}

	return names
}

// buildFieldSchemas returns a map of field key to schema for all fields
func (s *JiraSimulator) buildFieldSchemas() map[string]interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()

	schemas := make(map[string]interface{})
	for _, field := range s.fields {
		if field.Schema != nil {
			schemas[field.Key] = field.Schema
		}
	}

	return schemas
}

// buildEditMeta returns edit metadata for an issue
func (s *JiraSimulator) buildEditMeta(issue *Issue, apiVersion int) map[string]interface{} {
	// Get issue type from issue fields
	issueTypeData, ok := issue.Fields["issuetype"].(map[string]interface{})
	if !ok {
		return map[string]interface{}{"fields": map[string]interface{}{}}
	}

	issueTypeID, ok := issueTypeData["id"].(string)
	if !ok {
		return map[string]interface{}{"fields": map[string]interface{}{}}
	}

	projectData, ok := issue.Fields["project"].(map[string]interface{})
	if !ok {
		return map[string]interface{}{"fields": map[string]interface{}{}}
	}

	projectKey, ok := projectData["key"].(string)
	if !ok {
		return map[string]interface{}{"fields": map[string]interface{}{}}
	}

	s.mu.RLock()
	project := s.projects[projectKey]
	issueType := s.issueTypes[issueTypeID]
	fields := s.fields
	s.mu.RUnlock()

	if project == nil || issueType == nil {
		return map[string]interface{}{"fields": map[string]interface{}{}}
	}

	// Build field metadata map (editmeta returns a map, not array)
	fieldMap := make(map[string]interface{})

	// Skip certain system fields that shouldn't be editable
	skipFields := map[string]bool{
		"created":        true,
		"updated":        true,
		"resolutiondate": true,
		"creator":        true,
		"issuekey":       true,
		"issuelinks":     true,
		"attachment":     true,
		"comment":        true,
		"timetracking":   true,
	}

	for _, field := range fields {
		if skipFields[field.ID] {
			continue
		}

		// Build field metadata
		fieldMeta := map[string]interface{}{
			"required":        false, // Most fields are not required for edit
			"name":            field.Name,
			"key":             field.Key,
			"hasDefaultValue": false,
			"operations":      []string{"set"},
		}

		// Add schema if present
		if field.Schema != nil {
			fieldMeta["schema"] = field.Schema
		}

		// Add allowedValues for certain field types if applicable
		if field.Schema != nil {
			switch field.Schema.Type {
			case "priority":
				fieldMeta["allowedValues"] = []map[string]interface{}{
					{
						"id":      "1",
						"name":    "Highest",
						"iconUrl": s.baseURL() + "/images/icons/priorities/highest.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/1",
					},
					{
						"id":      "2",
						"name":    "High",
						"iconUrl": s.baseURL() + "/images/icons/priorities/high.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/2",
					},
					{
						"id":      "3",
						"name":    "Medium",
						"iconUrl": s.baseURL() + "/images/icons/priorities/medium.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/3",
					},
					{
						"id":      "4",
						"name":    "Low",
						"iconUrl": s.baseURL() + "/images/icons/priorities/low.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/4",
					},
					{
						"id":      "5",
						"name":    "Lowest",
						"iconUrl": s.baseURL() + "/images/icons/priorities/lowest.svg",
						"self":    s.baseURLForVersion(apiVersion) + "/priority/5",
					},
				}
			case "issuetype":
				var issueTypes []map[string]interface{}
				for _, it := range project.IssueTypes {
					issueTypes = append(issueTypes, map[string]interface{}{
						"id":          it.ID,
						"name":        it.Name,
						"description": it.Description,
						"iconUrl":     it.IconURL,
						"subtask":     it.Subtask,
						"self":        s.baseURLForVersion(apiVersion) + "/issuetype/" + it.ID,
					})
				}
				fieldMeta["allowedValues"] = issueTypes
			case "project":
				fieldMeta["allowedValues"] = []map[string]interface{}{
					{
						"id":   project.ID,
						"key":  project.Key,
						"name": project.Name,
						"self": s.baseURLForVersion(apiVersion) + "/project/" + project.Key,
					},
				}
			}
		}

		fieldMap[field.Key] = fieldMeta
	}

	return map[string]interface{}{
		"fields": fieldMap,
	}
}

// buildTransitionsExpansion returns available transitions for an issue
func (s *JiraSimulator) buildTransitionsExpansion(issue *Issue) []interface{} {
	// Get issue type from issue fields
	issueTypeData, ok := issue.Fields["issuetype"].(map[string]interface{})
	if !ok {
		return []interface{}{}
	}

	issueTypeID, ok := issueTypeData["id"].(string)
	if !ok {
		return []interface{}{}
	}

	// Get current status
	statusData, ok := issue.Fields["status"].(*Status)
	if !ok {
		return []interface{}{}
	}

	s.mu.RLock()
	workflowTransitions := s.transitions[issueTypeID]
	s.mu.RUnlock()

	var availableTransitions []interface{}

	if workflowTransitions != nil {
		for _, trans := range workflowTransitions.Transitions {
			if trans.From != nil && strings.EqualFold(trans.From.Name, statusData.Name) {
				for _, target := range trans.Targets {
					availableTransitions = append(availableTransitions, map[string]interface{}{
						"id":          target.ID,
						"name":        target.Name,
						"to":          target.To,
						"hasScreen":   target.HasScreen,
						"isGlobal":    target.IsGlobal,
						"isAvailable": target.IsAvailable,
					})
				}
			}
		}
	}

	return availableTransitions
}

// handleExpressionEvaluate handles Jira expression evaluation
// This is a simplified implementation that only supports property filtering by update time
func (s *JiraSimulator) handleExpressionEvaluate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	// Parse request body
	var req struct {
		Expression string `json:"expression"`
		Context    struct {
			Issue struct {
				Key string `json:"key"`
			} `json:"issue"`
			Custom map[string]struct {
				Type  string      `json:"type"`
				Value interface{} `json:"value"`
			} `json:"custom"`
		} `json:"context"`
	}

	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Get the issue
	issueKey := req.Context.Issue.Key
	issue := s.getIssueByKeyOrID(issueKey)

	// If issue not found or has no properties, return empty list
	if issue == nil {
		s.respondJSON(w, http.StatusOK, map[string]interface{}{
			"value": map[string]interface{}{
				"properties": []interface{}{},
			},
		})
		return
	}

	// Get lastSyncedAt from custom context
	var lastSyncedAt time.Time
	if lastSyncedAtData, ok := req.Context.Custom["lastSyncedAt"]; ok {
		if lastSyncedAtData.Value == nil {
			// null value means use current time
			lastSyncedAt = time.Now()
		} else {
			// Try to parse the date time value
			switch v := lastSyncedAtData.Value.(type) {
			case string:
				// Try parsing with dateTimeFormat first, then fallback to other common formats
				if t, err := time.Parse(dateTimeFormat, v); err == nil {
					lastSyncedAt = t
				} else if t, err := time.Parse(time.RFC3339, v); err == nil {
					lastSyncedAt = t
				} else if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
					lastSyncedAt = t
				} else {
					lastSyncedAt = time.Now()
				}
			case map[string]interface{}:
				// DateTimeScheme might be passed as object with fields
				// Try to extract a time value from common field names
				if timeStr, ok := v["value"].(string); ok {
					if t, err := time.Parse(dateTimeFormat, timeStr); err == nil {
						lastSyncedAt = t
					} else if t, err := time.Parse(time.RFC3339, timeStr); err == nil {
						lastSyncedAt = t
					} else if t, err := time.Parse(time.RFC3339Nano, timeStr); err == nil {
						lastSyncedAt = t
					} else {
						lastSyncedAt = time.Now()
					}
				} else {
					lastSyncedAt = time.Now()
				}
			default:
				lastSyncedAt = time.Now()
			}
		}
	} else {
		lastSyncedAt = time.Now()
	}

	// Get issue properties and filter by update time
	s.mu.RLock()
	props := s.issueProperties[issue.Key]
	s.mu.RUnlock()

	var filteredProperties []interface{}
	for key, metadata := range props {
		if metadata.Updated.After(lastSyncedAt) {
			filteredProperties = append(filteredProperties, map[string]interface{}{
				"key":     key,
				"updated": s.formatTimestamp(metadata.Updated),
				"value":   metadata.Value,
			})
		}
	}

	if filteredProperties == nil {
		filteredProperties = []interface{}{}
	}

	// Return response in Jira expression evaluation format
	s.respondJSON(w, http.StatusOK, map[string]interface{}{
		"value": map[string]interface{}{
			"properties": filteredProperties,
		},
		"meta": map[string]interface{}{
			"complexity": map[string]interface{}{
				"steps": map[string]interface{}{
					"value": 1,
					"limit": 10000,
				},
				"expensiveOperations": map[string]interface{}{
					"value": 0,
					"limit": 10,
				},
				"beans": map[string]interface{}{
					"value": 0,
					"limit": 1000,
				},
				"primitiveValues": map[string]interface{}{
					"value": len(filteredProperties),
					"limit": 10000,
				},
			},
		},
	})
}

// handleAttachmentContent handles GET/HEAD /secure/attachment/{id}/{filename}.
// It returns a 307 redirect to /file/{mediaUUID}/binary so callers can discover the media UUID.
func (s *JiraSimulator) handleAttachmentContent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	// Path: /secure/attachment/{id}/{filename}
	path := strings.TrimPrefix(r.URL.Path, "/secure/attachment/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) < 1 || parts[0] == "" {
		s.respondError(w, http.StatusBadRequest, "Invalid attachment URL")
		return
	}
	attachmentID := parts[0]

	s.mu.RLock()
	attachment := s.attachments[attachmentID]
	s.mu.RUnlock()

	if attachment == nil {
		s.respondError(w, http.StatusNotFound, "Attachment not found: "+attachmentID)
		return
	}

	location := s.baseURL() + "/file/" + attachment.MediaID + "/binary"
	http.Redirect(w, r, location, http.StatusTemporaryRedirect)
}

// handleMediaBinary handles GET /file/{mediaUUID}/binary.
// It serves the raw file bytes for the attachment identified by the media UUID.
func (s *JiraSimulator) handleMediaBinary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	// Path: /file/{uuid}/binary
	path := strings.TrimPrefix(r.URL.Path, "/file/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) < 1 || parts[0] == "" {
		s.respondError(w, http.StatusBadRequest, "Invalid media URL")
		return
	}
	mediaID := parts[0]

	s.mu.RLock()
	attachment := s.attachmentByMediaID[mediaID]
	var data []byte
	if attachment != nil {
		data = s.attachmentData[attachment.ID]
	}
	s.mu.RUnlock()

	if attachment == nil {
		s.respondError(w, http.StatusNotFound, "Media not found: "+mediaID)
		return
	}

	if attachment.MimeType != "" {
		w.Header().Set("Content-Type", attachment.MimeType)
	}
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// extractADFText extracts plain text from an Atlassian Document Format (ADF) node tree.
// ADF is the JSON structure used by the Jira v3 API for rich text fields.
func extractADFText(node interface{}) string {
	m, ok := node.(map[string]interface{})
	if !ok {
		return fmt.Sprintf("%v", node)
	}

	// Leaf text node: {"type": "text", "text": "..."}
	if nodeType, _ := m["type"].(string); nodeType == "text" {
		if text, ok := m["text"].(string); ok {
			return text
		}
	}

	// Recurse into content array
	var sb strings.Builder
	if content, ok := m["content"].([]interface{}); ok {
		for _, child := range content {
			sb.WriteString(extractADFText(child))
		}
	}
	return sb.String()
}

func parseSMPagination(r *http.Request) (int, int) {
	start := 0
	if v, err := strconv.Atoi(r.URL.Query().Get("start")); err == nil && v >= 0 {
		start = v
	}
	limit := 50
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = v
	}
	return start, limit
}

// handleServiceDeskAPI handles Jira Service Management API endpoints.
// service_desk_id maps to project_id; request_type_id maps to issue_type_id.
//
// Supported paths:
//
//	GET  /rest/servicedeskapi/servicedesk/{serviceDeskID}
//	GET  /rest/servicedeskapi/servicedesk/{serviceDeskID}/requesttype/{requestTypeID}
//	GET  /rest/servicedeskapi/servicedesk/{serviceDeskID}/requesttype/{requestTypeID}/field
func (s *JiraSimulator) handleServiceDeskAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/rest/servicedeskapi/servicedesk/")
	parts := strings.Split(path, "/")
	serviceDeskID := parts[0]

	// GET /rest/servicedeskapi/servicedesk/{id}
	if len(parts) == 1 {
		project := s.getProjectByKeyOrID(serviceDeskID)
		if project == nil {
			s.respondError(w, http.StatusNotFound, "Service desk not found: "+serviceDeskID)
			return
		}
		s.respondJSON(w, http.StatusOK, map[string]any{
			"id":          project.ID,
			"projectId":   project.ID,
			"projectKey":  project.Key,
			"projectName": project.Name,
		})
		return
	}

	// GET /rest/servicedeskapi/servicedesk/{id}/requesttype
	if len(parts) == 2 && parts[1] == "requesttype" {
		project := s.getProjectByKeyOrID(serviceDeskID)
		if project == nil {
			s.respondError(w, http.StatusNotFound, "Service desk not found: "+serviceDeskID)
			return
		}
		start, limit := parseSMPagination(r)
		values := make([]map[string]any, 0, len(project.IssueTypes))
		for i, it := range project.IssueTypes {
			if i < start {
				continue
			}
			if len(values) >= limit {
				break
			}
			values = append(values, map[string]any{
				"id":            it.ID,
				"name":          it.Name,
				"description":   it.Description,
				"issueTypeId":   it.ID,
				"serviceDeskId": project.ID,
			})
		}
		isLast := start+len(values) >= len(project.IssueTypes)
		s.respondJSON(w, http.StatusOK, map[string]any{
			"size":       len(values),
			"start":      start,
			"limit":      limit,
			"isLastPage": isLast,
			"values":     values,
		})
		return
	}

	// GET /rest/servicedeskapi/servicedesk/{id}/requesttype/{rtid}[/field]
	if len(parts) >= 3 && parts[1] == "requesttype" {
		project := s.getProjectByKeyOrID(serviceDeskID)
		if project == nil {
			s.respondError(w, http.StatusNotFound, "Service desk not found: "+serviceDeskID)
			return
		}
		requestTypeID := parts[2]

		// GET .../requesttype/{rtid}/field
		if len(parts) == 4 && parts[3] == "field" {
			s.mu.RLock()
			fields := s.fields
			s.mu.RUnlock()

			var requestTypeFields []map[string]any
			for _, field := range fields {
				// Skip fields that aren't settable on create
				if field.ID == "created" || field.ID == "updated" || field.ID == "status" || field.ID == "creator" {
					continue
				}
				schema := map[string]any{"type": "string"}
				if field.Schema != nil {
					schema = map[string]any{
						"type":   field.Schema.Type,
						"system": field.Schema.System,
					}
					if field.Schema.Items != "" {
						schema["items"] = field.Schema.Items
					}
					if field.Schema.Custom != "" {
						schema["custom"] = field.Schema.Custom
					}
				}
				requestTypeFields = append(requestTypeFields, map[string]any{
					"fieldId":    field.ID,
					"name":       field.Name,
					"required":   field.ID == "summary",
					"jiraSchema": schema,
				})
			}
			s.respondJSON(w, http.StatusOK, map[string]any{
				"requestTypeFields": requestTypeFields,
			})
			return
		}

		// GET .../requesttype/{rtid}
		if len(parts) == 3 {
			for _, it := range project.IssueTypes {
				if it.ID == requestTypeID {
					s.respondJSON(w, http.StatusOK, map[string]any{
						"id":            it.ID,
						"issueTypeId":   it.ID,
						"name":          it.Name,
						"description":   it.Description,
						"serviceDeskId": project.ID,
					})
					return
				}
			}
			s.respondError(w, http.StatusNotFound, "Request type not found: "+requestTypeID)
			return
		}
	}

	s.respondError(w, http.StatusNotFound, "Unknown servicedeskapi path")
}

// handleSMCreateRequest handles POST /rest/servicedeskapi/request.
// Creates an issue using the SM API format (serviceDeskId + requestTypeId + requestFieldValues).
func (s *JiraSimulator) handleSMCreateRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var req struct {
		ServiceDeskID      string         `json:"serviceDeskId"`
		RequestTypeID      string         `json:"requestTypeId"`
		RequestFieldValues map[string]any `json:"requestFieldValues"`
	}
	if err := s.parseRequestBody(r, &req); err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	project := s.getProjectByKeyOrID(req.ServiceDeskID)
	if project == nil {
		s.respondError(w, http.StatusBadRequest, "Service desk not found: "+req.ServiceDeskID)
		return
	}

	var issueType *IssueType
	for _, it := range project.IssueTypes {
		if it.ID == req.RequestTypeID {
			issueType = it
			break
		}
	}
	if issueType == nil {
		s.respondError(w, http.StatusBadRequest, "Request type not found: "+req.RequestTypeID)
		return
	}

	summary, _ := req.RequestFieldValues["summary"].(string)
	if summary == "" {
		s.respondError(w, http.StatusBadRequest, "summary is required")
		return
	}

	s.mu.Lock()
	issueID := s.nextIssueID()
	issueKey := fmt.Sprintf("%s-%s", project.Key, issueID)

	now := time.Now()

	status := &Status{
		ID:   "1",
		Name: "Open",
		StatusCategory: &StatusCategory{
			ID:        2,
			Key:       "new",
			Name:      "To Do",
			ColorName: "blue-gray",
			Self:      s.baseURLForVersion(3) + "/statuscategory/2",
		},
		Self: s.baseURLForVersion(3) + "/status/1",
	}

	// Check for workflow-defined initial status
	if transitions, ok := s.transitions[req.RequestTypeID]; ok {
		for _, trans := range transitions.Transitions {
			if trans.From == nil && len(trans.Targets) > 0 {
				status = trans.Targets[0].To
				break
			}
		}
	}

	fields := make(map[string]any)
	for k, v := range req.RequestFieldValues {
		fields[k] = v
	}
	fields["project"] = map[string]any{
		"key":            project.Key,
		"id":             project.ID,
		"projectTypeKey": project.ProjectTypeKey,
	}
	fields["issuetype"] = map[string]any{"id": issueType.ID, "name": issueType.Name}
	// "Request Type" is the JSM customfield that scopes JQL like
	// `"Request Type" = R`. The fixture maps it to the issue type so the
	// scoped search in RequestTypeScope can find the created request.
	fields["Request Type"] = map[string]any{"id": issueType.ID, "name": issueType.Name}
	fields["status"] = status
	fields["created"] = s.formatTimestamp(now)
	fields["updated"] = s.formatTimestamp(now)
	fields["creator"] = s.getDefaultUser()
	fields["reporter"] = s.getDefaultUser()

	issue := &Issue{
		ID:          issueID,
		Key:         issueKey,
		Self:        s.baseURLForVersion(3) + "/issue/" + issueKey,
		Fields:      fields,
		CreatedDate: now,
		UpdatedDate: now,
	}
	s.issues[issueKey] = issue
	s.issues[issueID] = issue
	s.mu.Unlock()

	s.addChangelogEntry(issueKey, "status", "jira", "", "", status.ID, status.Name)

	s.respondJSON(w, http.StatusCreated, map[string]any{
		"issueId":  issueID,
		"issueKey": issueKey,
		"_links":   map[string]any{"self": s.baseURL() + "/rest/servicedeskapi/request/" + issueKey},
	})
}

func (s *JiraSimulator) handleSMRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.respondError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/rest/servicedeskapi/request/"), "/")
	if parts[0] == "" {
		s.respondError(w, http.StatusNotFound, "missing issue key")
		return
	}
	switch {
	case len(parts) == 1:
		s.handleSMGetRequest(w, parts[0])
	case len(parts) == 2 && parts[1] == "status":
		s.handleSMGetRequestStatus(w, r, parts[0])
	default:
		s.respondError(w, http.StatusNotFound, "Unknown servicedeskapi request path")
	}
}

// handleSMGetRequest handles GET /rest/servicedeskapi/request/{issueIdOrKey}.
// Used by wi.request_type() to resolve the request type info for a JSM wi
// in a single round trip. Fixture rule: request_type_id == issue_type_id and
// service_desk_id == project_id (see handleServiceDeskAPI).
func (s *JiraSimulator) handleSMGetRequest(w http.ResponseWriter, key string) {
	issue := s.getIssueByKeyOrID(key)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "request not found: "+key)
		return
	}
	itMap, _ := issue.Fields["issuetype"].(map[string]interface{})
	itID, _ := itMap["id"].(string)
	prjMap, _ := issue.Fields["project"].(map[string]interface{})
	prjID, _ := prjMap["id"].(string)

	var requestType map[string]any
	if itID != "" {
		s.mu.RLock()
		it := s.issueTypes[itID]
		s.mu.RUnlock()
		if it != nil {
			requestType = map[string]any{
				"id":            it.ID,
				"name":          it.Name,
				"description":   it.Description,
				"issueTypeId":   it.ID,
				"serviceDeskId": prjID,
			}
		}
	}
	s.respondJSON(w, http.StatusOK, map[string]any{
		"issueId":       issue.ID,
		"issueKey":      issue.Key,
		"requestTypeId": itID,
		"serviceDeskId": prjID,
		"requestType":   requestType,
	})
}

func (s *JiraSimulator) handleSMGetRequestStatus(w http.ResponseWriter, r *http.Request, key string) {
	issue := s.getIssueByKeyOrID(key)
	if issue == nil {
		s.respondError(w, http.StatusNotFound, "request not found: "+key)
		return
	}

	s.mu.RLock()
	var statuses []map[string]any
	entries := s.changelog[issue.Key]
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		for _, item := range entry.Items {
			if item.FieldID == "status" {
				statuses = append(statuses, map[string]any{
					"status": item.ToString,
					"statusDate": map[string]any{
						"iso8601": entry.Created,
					},
				})
			}
		}
	}
	s.mu.RUnlock()

	start, limit := parseSMPagination(r)
	end := start + limit
	if end > len(statuses) {
		end = len(statuses)
	}
	values := make([]map[string]any, 0)
	if start < len(statuses) {
		values = append(values, statuses[start:end]...)
	}
	s.respondJSON(w, http.StatusOK, map[string]any{
		"size":       len(values),
		"start":      start,
		"limit":      limit,
		"isLastPage": end >= len(statuses),
		"values":     values,
	})
}
