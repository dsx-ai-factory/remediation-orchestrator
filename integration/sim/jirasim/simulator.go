// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasim

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

// dateTimeFormat parses Jira API times, with or without milliseconds.
const dateTimeFormat = "2006-01-02T15:04:05-0700"

// timestampFormat is the ISO 8601 extended format with milliseconds that Jira API writes.
// Example: 2022-04-05T20:59:32.000+0000
const timestampFormat = "2006-01-02T15:04:05.000-0700"

// API version constants
const (
	APIVersionV2 = 2
	APIVersionV3 = 3
)

// JiraSimulator implements integration.ManagedSimulator for testing Jira REST API interactions.
type JiraSimulator struct {
	mu             sync.RWMutex
	mux            *http.ServeMux
	listener       net.Listener
	address        string
	connectionName ConnectionName // Name of this simulator connection

	// In-memory storage
	issues              map[string]*Issue                       // key or ID -> Issue
	comments            map[string][]*Comment                   // issueKey -> Comments
	attachments         map[string]*Attachment                  // attachmentID -> Attachment
	attachmentData      map[string][]byte                       // attachmentID -> file content
	attachmentByMediaID map[string]*Attachment                  // mediaUUID -> Attachment
	issueProperties     map[string]map[string]*PropertyMetadata // issueKey -> propertyKey -> metadata
	remoteLinks         map[string]map[string]*RemoteLink       // issueKey -> linkID -> RemoteLink
	changelog           map[string][]*ChangelogEntry            // issueKey -> changelog entries
	transitions         map[string]*WorkflowTransitions         // issueTypeID -> transitions

	// Assets in-memory store: workspaceID -> objectID -> object
	assets map[string]map[string]*assetObject

	// Static data loaded from embedded files
	serverInfo map[string]interface{}
	fields     []Field
	projects   map[string]*Project   // projectKey -> Project
	issueTypes map[string]*IssueType // issueTypeID -> IssueType

	// ID counters
	issueIDCounter      atomic.Uint64
	commentIDCounter    atomic.Uint64
	attachmentIDCounter atomic.Uint64
	linkIDCounter       atomic.Uint64
}

// Issue represents a Jira issue
type Issue struct {
	ID          string                 `json:"id"`
	Key         string                 `json:"key"`
	Self        string                 `json:"self"`
	Fields      map[string]interface{} `json:"fields"`
	CreatedDate time.Time              `json:"-"`
	UpdatedDate time.Time              `json:"-"`
}

// CommentVisibility represents the role or group visibility restriction on a comment.
type CommentVisibility struct {
	Type  string `json:"type"`  // "role" or "group"
	Value string `json:"value"` // role/group name
}

// CommentProperty mirrors Jira's EntityPropertyScheme for inline expansion.
type CommentProperty struct {
	Key   string      `json:"key"`
	Value interface{} `json:"value"`
}

// Comment represents a Jira comment
type Comment struct {
	ID           string             `json:"id"`
	Self         string             `json:"self"`
	Body         interface{}        `json:"body"` // ADF format
	RenderedBody string             `json:"renderedBody,omitempty"`
	Author       *User              `json:"author,omitempty"`
	UpdateAuthor *User              `json:"updateAuthor,omitempty"`
	Created      string             `json:"created"`
	Updated      string             `json:"updated"`
	JSDPublic    *bool              `json:"jsdPublic,omitempty"`
	Visibility   *CommentVisibility `json:"visibility,omitempty"`
	Properties   []*CommentProperty `json:"properties,omitempty"`
}

// CommentPage represents a paginated list of comments
type CommentPage struct {
	Comments   []*Comment `json:"comments"`
	MaxResults int        `json:"maxResults"`
	Total      int        `json:"total"`
	StartAt    int        `json:"startAt"`
}

// Attachment represents a file attachment
type Attachment struct {
	ID        string `json:"id"`
	Self      string `json:"self"`
	Filename  string `json:"filename"`
	Author    *User  `json:"author,omitempty"`
	Created   string `json:"created"`
	Size      int    `json:"size"`
	MimeType  string `json:"mimeType"`
	Content   string `json:"content"`
	Thumbnail string `json:"thumbnail,omitempty"`
	MediaID   string `json:"mediaId,omitempty"`
}

// PropertyMetadata stores a property value with its update timestamp.
type PropertyMetadata struct {
	Value   any
	Updated time.Time
}

// RemoteLink represents an issue remote link.
type RemoteLink struct {
	ID           int               `json:"id"`
	Self         string            `json:"self"`
	GlobalID     string            `json:"globalId,omitempty"`
	Application  *Application      `json:"application,omitempty"`
	Relationship string            `json:"relationship,omitempty"`
	Object       *RemoteLinkObject `json:"object,omitempty"`
}

// RemoteLinkObject represents the object in a remote link
type RemoteLinkObject struct {
	URL     string            `json:"url"`
	Title   string            `json:"title"`
	Summary string            `json:"summary,omitempty"`
	Icon    *Icon             `json:"icon,omitempty"`
	Status  *RemoteLinkStatus `json:"status,omitempty"`
}

// RemoteLinkStatus represents the status of a remote link object
type RemoteLinkStatus struct {
	Resolved bool  `json:"resolved"`
	Icon     *Icon `json:"icon,omitempty"`
}

// Icon represents an icon
type Icon struct {
	URL16x16 string `json:"url16x16,omitempty"`
	Title    string `json:"title,omitempty"`
}

// Application represents an application in a remote link
type Application struct {
	Type string `json:"type"`
	Name string `json:"name,omitempty"`
}

// ChangelogEntry represents a changelog entry
type ChangelogEntry struct {
	ID      string          `json:"id"`
	Author  *User           `json:"author,omitempty"`
	Created string          `json:"created"`
	Items   []ChangelogItem `json:"items"`
}

// ChangelogItem represents a single field change
type ChangelogItem struct {
	Field      string `json:"field"`
	FieldType  string `json:"fieldtype"`
	FieldID    string `json:"fieldId,omitempty"`
	From       string `json:"from,omitempty"`
	FromString string `json:"fromString,omitempty"`
	To         string `json:"to,omitempty"`
	ToString   string `json:"toString,omitempty"`
}

// User represents a Jira user
type User struct {
	AccountID    string            `json:"accountId"`
	DisplayName  string            `json:"displayName"`
	Active       bool              `json:"active"`
	EmailAddress string            `json:"emailAddress,omitempty"`
	AvatarURLs   map[string]string `json:"avatarUrls,omitempty"`
	Self         string            `json:"self"`
}

// Field represents a Jira field definition
type Field struct {
	ID          string       `json:"id"`
	Key         string       `json:"key"`
	Name        string       `json:"name"`
	Custom      bool         `json:"custom"`
	Orderable   bool         `json:"orderable"`
	Navigable   bool         `json:"navigable"`
	Searchable  bool         `json:"searchable"`
	ClauseNames []string     `json:"clauseNames"`
	Schema      *FieldSchema `json:"schema,omitempty"`
}

// FieldSchema represents the schema of a field
type FieldSchema struct {
	Type     string `json:"type"`
	System   string `json:"system,omitempty"`
	Custom   string `json:"custom,omitempty"`
	CustomID int    `json:"customId,omitempty"`
	Items    string `json:"items,omitempty"`
}

// Project represents a Jira project
type Project struct {
	ID             string            `json:"id"`
	Key            string            `json:"key"`
	Name           string            `json:"name"`
	Description    string            `json:"description,omitempty"`
	Lead           *User             `json:"lead,omitempty"`
	ProjectTypeKey string            `json:"projectTypeKey"`
	Self           string            `json:"self"`
	AvatarURLs     map[string]string `json:"avatarUrls,omitempty"`
	IssueTypes     []*IssueType      `json:"issueTypes,omitempty"`
	Components     []*Component      `json:"components,omitempty"`
	Simplified     bool              `json:"simplified"`
	Style          string            `json:"style"`
}

// Component represents a Jira project component
type Component struct {
	ID          string `json:"id"`
	Self        string `json:"self"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// IssueType represents a Jira issue type
type IssueType struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	IconURL        string `json:"iconUrl,omitempty"`
	Subtask        bool   `json:"subtask"`
	AvatarID       int    `json:"avatarId,omitempty"`
	HierarchyLevel int    `json:"hierarchyLevel"`
	Self           string `json:"self"`
}

// WorkflowTransitions represents transitions for an issue type
type WorkflowTransitions struct {
	IssueTypeID   string       `json:"issuetypeID"`
	IssueTypeName string       `json:"issuetypeName"`
	Transitions   []Transition `json:"transitions"`
}

// Transition represents a workflow transition
type Transition struct {
	From    *Status            `json:"from,omitempty"`
	Targets []TransitionTarget `json:"targets"`
}

// TransitionTarget represents a target status of a transition
type TransitionTarget struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	To          *Status `json:"to"`
	HasScreen   bool    `json:"hasScreen"`
	IsAvailable bool    `json:"isAvailable"`
	IsGlobal    bool    `json:"isGlobal,omitempty"`
}

// Status represents a Jira status
type Status struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Description    string          `json:"description,omitempty"`
	IconURL        string          `json:"iconUrl,omitempty"`
	StatusCategory *StatusCategory `json:"statusCategory,omitempty"`
	Self           string          `json:"self,omitempty"`
}

// StatusCategory represents a status category
type StatusCategory struct {
	ID        int    `json:"id"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	ColorName string `json:"colorName,omitempty"`
	Self      string `json:"self,omitempty"`
}

// Priority represents issue priority
type Priority struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	IconURL string `json:"iconUrl,omitempty"`
	Self    string `json:"self,omitempty"`
}

// NewJiraSimulator creates a new unstarted Jira simulator
// NewJiraSimulator creates a new Jira simulator instance for the specified connection.
// Each connection is isolated with its own static data (projects, fields, workflows).
func NewJiraSimulator(connectionName ConnectionName) (*JiraSimulator, error) {
	// Validate connection name
	if err := ValidateConnectionName(connectionName); err != nil {
		return nil, err
	}

	sim := &JiraSimulator{
		connectionName:      connectionName,
		mux:                 http.NewServeMux(),
		issues:              make(map[string]*Issue),
		comments:            make(map[string][]*Comment),
		attachments:         make(map[string]*Attachment),
		attachmentData:      make(map[string][]byte),
		attachmentByMediaID: make(map[string]*Attachment),
		issueProperties:     make(map[string]map[string]*PropertyMetadata),
		remoteLinks:         make(map[string]map[string]*RemoteLink),
		changelog:           make(map[string][]*ChangelogEntry),
		transitions:         make(map[string]*WorkflowTransitions),
		projects:            make(map[string]*Project),
		issueTypes:          make(map[string]*IssueType),
	}

	// Load static data for this connection
	if err := sim.loadStaticData(); err != nil {
		return nil, fmt.Errorf("failed to load static data for connection %q: %w", connectionName, err)
	}

	// Setup routes
	sim.setupRoutes()

	return sim, nil
}

// GetConnectionName returns the name of this simulator connection
func (s *JiraSimulator) GetConnectionName() ConnectionName {
	return s.connectionName
}

// Start launches the Jira simulator HTTP server and stops it when the test ends.
func (s *JiraSimulator) Start(t *testing.T) (address string, err error) {
	address, stop, err := s.Serve(t.Logf)
	if err != nil {
		return "", err
	}
	t.Logf("Jira Simulator for %q listening on %s", s.connectionName, address)
	t.Cleanup(func() {
		t.Logf("Closing Jira Simulator listener on %s", address)
		stop()
	})
	return address, nil
}

// Serve launches the Jira simulator HTTP server for callers without a
// *testing.T, such as script tests. It returns the server URL and a function
// that stops the server; logf reports server errors.
func (s *JiraSimulator) Serve(logf func(format string, args ...any)) (url string, stop func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.listener != nil {
		return "", nil, fmt.Errorf("Jira simulator for %q already started", s.connectionName)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, fmt.Errorf("failed to listen for Jira simulator: %w", err)
	}
	s.listener = listener
	s.address = listener.Addr().String()

	server := &http.Server{
		Handler: s.mux,
	}

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			logf("Jira Simulator HTTP server error: %v", err)
		}
	}()

	stop = func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.listener != nil {
			s.listener.Close()
			s.listener = nil
		}
	}
	return "http://" + s.address, stop, nil
}

// GetModuleConfigSnippet provides the TOML configuration for the Jira module
func (s *JiraSimulator) GetModuleConfigSnippet(address string) (moduleBasename string, configSnippet string, err error) {
	moduleBasename = "*"

	configSnippet = fmt.Sprintf(`
[modules.jira.connections.%s]	
url = "%s"
authentication.basic.username = "testuser@example.com"
authentication.basic.password = "testpassword"
`, s.connectionName, address)

	return moduleBasename, configSnippet, nil
}

// ServeHTTP implements http.Handler
func (s *JiraSimulator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// setupRoutes configures all HTTP routes
func (s *JiraSimulator) setupRoutes() {
	// Register handlers for both v2 and v3 API versions
	// The handlers auto-detect version from path and convert content accordingly

	// Field endpoints (v2 and v3)
	s.mux.HandleFunc("/rest/api/3/field", s.handleGetFields)
	s.mux.HandleFunc("/rest/api/2/field", s.handleGetFields)

	// Issue endpoints (v2 and v3)
	s.mux.HandleFunc("/rest/api/3/issue/createmeta/", s.handleCreateMetaRoute)
	s.mux.HandleFunc("/rest/api/2/issue/createmeta/", s.handleCreateMetaRoute)
	s.mux.HandleFunc("/rest/api/3/issue", s.handleIssueRoot)
	s.mux.HandleFunc("/rest/api/2/issue", s.handleIssueRoot)
	s.mux.HandleFunc("/rest/api/3/issue/", s.handleIssue)
	s.mux.HandleFunc("/rest/api/2/issue/", s.handleIssue)

	// Project endpoints (v2 and v3)
	s.mux.HandleFunc("/rest/api/3/project/", s.handleProject)
	s.mux.HandleFunc("/rest/api/2/project/", s.handleProject)

	// Comment bulk fetch by ID (v3 only — Cloud-only endpoint).
	s.mux.HandleFunc("/rest/api/3/comment/list", s.handleCommentList)

	// Service Management API endpoints (service desk, request types, and request creation)
	// Maps service_desk_id = project_id and request_type_id = issue_type_id.
	s.mux.HandleFunc("/rest/servicedeskapi/servicedesk/", s.handleServiceDeskAPI)
	s.mux.HandleFunc("/rest/servicedeskapi/request", s.handleSMCreateRequest)
	s.mux.HandleFunc("/rest/servicedeskapi/request/", s.handleSMRequest)

	// Attachment endpoints (v2 and v3)
	s.mux.HandleFunc("/rest/api/3/attachment/", s.handleAttachmentOps)
	s.mux.HandleFunc("/rest/api/2/attachment/", s.handleAttachmentOps)

	// Search endpoints (v2 and v3)
	s.mux.HandleFunc("/rest/api/3/search/jql", s.handleSearchJQL)
	s.mux.HandleFunc("/rest/api/2/search/jql", s.handleSearchJQL)
	s.mux.HandleFunc("/rest/api/3/search", s.handleSearch)
	s.mux.HandleFunc("/rest/api/2/search", s.handleSearch)

	// Server info (v2 and v3)
	s.mux.HandleFunc("/rest/api/3/serverInfo", s.handleServerInfo)
	s.mux.HandleFunc("/rest/api/2/serverInfo", s.handleServerInfo)

	// Jira Expressions (v2 and v3)
	s.mux.HandleFunc("/rest/api/3/expression/evaluate", s.handleExpressionEvaluate)
	s.mux.HandleFunc("/rest/api/2/expression/evaluate", s.handleExpressionEvaluate)

	// Attachment content redirect and media binary endpoints
	s.mux.HandleFunc("/secure/attachment/", s.handleAttachmentContent)
	s.mux.HandleFunc("/file/", s.handleMediaBinary)

	// Assets API
	s.mux.HandleFunc("/jsm/assets/workspace/", s.handleAssetsWorkspace)
}

// getAPIVersion extracts the API version from the request path
// Returns 2 for /rest/api/2/... and 3 for /rest/api/3/...
func getAPIVersion(r *http.Request) int {
	if strings.Contains(r.URL.Path, "/rest/api/2/") {
		return APIVersionV2
	}
	return APIVersionV3 // Default to v3
}

// isV2Request returns true if the request is for API v2
func isV2Request(r *http.Request) bool {
	return getAPIVersion(r) == APIVersionV2
}

// convertResponseForV2 converts ADF content to Wiki Markup for v2 API responses.
// This modifies the response data in-place to convert description and comment bodies.
func (s *JiraSimulator) convertResponseForV2(data interface{}) {
	switch v := data.(type) {
	case map[string]interface{}:
		s.convertMapForV2(v)
	case []interface{}:
		for _, item := range v {
			s.convertResponseForV2(item)
		}
	}
}

// convertMapForV2 recursively converts ADF fields to Wiki Markup in a map.
func (s *JiraSimulator) convertMapForV2(m map[string]interface{}) {
	for key, value := range m {
		switch key {
		case "body", "description":
			// These fields contain ADF content in v3, need Wiki Markup for v2.
			if adfMap, ok := value.(map[string]interface{}); ok {
				// Resolve media UUIDs to content URLs before converting to Wiki Markup.
				s.resolveMediaIDsForV2(adfMap)
				if wiki, err := atlassian.ADFToWikiMarkup(adfMap); err == nil {
					m[key] = wiki
				}
				// On error, keep original ADF (best-effort)
			}
		case "comments":
			// Recursively convert comment array
			if arr, ok := value.([]interface{}); ok {
				for _, item := range arr {
					if itemMap, ok := item.(map[string]interface{}); ok {
						s.convertMapForV2(itemMap)
					}
				}
			}
		case "comment":
			// comment field might be a CommentPage object
			if commentObj, ok := value.(map[string]interface{}); ok {
				s.convertMapForV2(commentObj)
			}
		case "issues":
			// Recursively convert issue array
			if arr, ok := value.([]interface{}); ok {
				for _, item := range arr {
					if itemMap, ok := item.(map[string]interface{}); ok {
						s.convertMapForV2(itemMap)
					}
				}
			}
		case "fields":
			// Recursively convert fields map
			if fieldsMap, ok := value.(map[string]interface{}); ok {
				s.convertMapForV2(fieldsMap)
			}
		default:
			// Check if value is a nested map that might contain body/description
			if nestedMap, ok := value.(map[string]interface{}); ok {
				if _, hasBody := nestedMap["body"]; hasBody {
					s.convertMapForV2(nestedMap)
				} else if _, hasDesc := nestedMap["description"]; hasDesc {
					s.convertMapForV2(nestedMap)
				}
			}
		}
	}
}

// resolveMediaIDsForV2 traverses an ADF map in-place and replaces media node attrs.id
// (Atlassian media service UUIDs) with the attachment content URL for v2 API responses.
func (s *JiraSimulator) resolveMediaIDsForV2(node map[string]interface{}) {
	nodeType, _ := node["type"].(string)
	if nodeType == "media" {
		attrs, ok := node["attrs"].(map[string]interface{})
		if !ok {
			return
		}
		id, ok := attrs["id"].(string)
		if !ok {
			return
		}
		s.mu.RLock()
		attachment := s.attachmentByMediaID[id]
		s.mu.RUnlock()
		if attachment != nil {
			attrs["id"] = attachment.Content
		}
		return
	}
	content, ok := node["content"].([]interface{})
	if !ok {
		return
	}
	for _, child := range content {
		if childMap, ok := child.(map[string]interface{}); ok {
			s.resolveMediaIDsForV2(childMap)
		}
	}
}

// convertRequestFromV2 converts Wiki Markup to ADF for v2 API requests
// This is called when receiving v2 requests to convert content to internal v3 format
func convertRequestFromV2(data map[string]interface{}) {
	// Convert body and description fields from Wiki Markup to ADF
	for key, value := range data {
		switch key {
		case "body", "description":
			if wikiStr, ok := value.(string); ok {
				// Convert Wiki Markup to ADF
				if adf, err := atlassian.WikiMarkupToADF(wikiStr); err == nil {
					data[key] = adf
				}
				// On error, keep original (best-effort)
			}
		case "fields", "update":
			// Recursively process nested structures
			if nested, ok := value.(map[string]interface{}); ok {
				convertRequestFromV2(nested)
			}
		}
	}
}

// Utility methods

// SeedIssue directly inserts an issue into the simulator's in-memory store,
// bypassing the HTTP layer.  It is intended for test setup only.
//
// key must be in "PROJECT-NNN" format (e.g. "TEST-9001").  fields is stored
// verbatim as the issue's Fields map and should include at minimum "summary"
// (string), "project" (map with "key"), and "issuetype" (map with "name").
// Custom field values such as "customfield_10005" can be set as plain strings.
func (s *JiraSimulator) SeedIssue(key string, fields map[string]interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextIssueID()
	now := time.Now()
	issue := &Issue{
		ID:          id,
		Key:         key,
		Self:        s.baseURL() + "/rest/api/2/issue/" + id,
		Fields:      fields,
		CreatedDate: now,
		UpdatedDate: now,
	}
	s.issues[key] = issue
	s.issues[id] = issue
}

func (s *JiraSimulator) nextIssueID() string {
	return strconv.FormatUint(s.issueIDCounter.Add(1), 10)
}

func (s *JiraSimulator) nextCommentID() string {
	return strconv.FormatUint(s.commentIDCounter.Add(1), 10)
}

func (s *JiraSimulator) nextAttachmentID() string {
	return strconv.FormatUint(s.attachmentIDCounter.Add(1), 10)
}

func (s *JiraSimulator) nextLinkID() string {
	return strconv.FormatUint(s.linkIDCounter.Add(1), 10)
}

func (s *JiraSimulator) getIssueByKeyOrID(keyOrID string) *Issue {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.issues[keyOrID]
}

func (s *JiraSimulator) formatTimestamp(t time.Time) string {
	// Format as UTC in ISO 8601 extended format (standard Jira format)
	return t.UTC().Format(timestampFormat)
}

func (s *JiraSimulator) baseURL() string {
	if s.address == "" {
		return "http://localhost:8080"
	}
	return "http://" + s.address
}

// getAPIVersion extracts the API version (2 or 3) from the request path
func (s *JiraSimulator) getAPIVersion(r *http.Request) int {
	if strings.Contains(r.URL.Path, "/rest/api/2/") {
		return APIVersionV2
	}
	return APIVersionV3
}

// baseURLForVersion returns the base URL including the API version path
func (s *JiraSimulator) baseURLForVersion(version int) string {
	return fmt.Sprintf("%s/rest/api/%d", s.baseURL(), version)
}

func (s *JiraSimulator) respondJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// respondJSONWithRequest is like respondJSON but handles v2/v3 content conversion based on request
func (s *JiraSimulator) respondJSONWithRequest(w http.ResponseWriter, r *http.Request, status int, data interface{}) {
	// If this is a v2 request, convert ADF content to Wiki Markup.
	// Marshal and unmarshal first so struct types (e.g. *CommentPage) become plain maps
	// that convertResponseForV2 can traverse.
	if isV2Request(r) {
		raw, err := json.Marshal(data)
		if err == nil {
			var plain interface{}
			if err = json.Unmarshal(raw, &plain); err == nil {
				s.convertResponseForV2(plain)
				s.respondJSON(w, status, plain)
				return
			}
		}
		// Fall through to direct encode on error
	}

	s.respondJSON(w, status, data)
}

func (s *JiraSimulator) respondError(w http.ResponseWriter, status int, message string) {
	s.respondJSON(w, status, map[string]interface{}{
		"errorMessages": []string{message},
		"errors":        map[string]string{},
	})
}

func (s *JiraSimulator) parseRequestBody(r *http.Request, v interface{}) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("failed to read request body: %w", err)
	}
	defer r.Body.Close()

	// For v2 requests, first unmarshal to a map, convert Wiki Markup to ADF, then marshal back
	if isV2Request(r) {
		var data map[string]interface{}
		if err := json.Unmarshal(body, &data); err != nil {
			return fmt.Errorf("failed to parse JSON: %w", err)
		}

		// Convert Wiki Markup to ADF for v2 requests
		convertRequestFromV2(data)

		// Marshal back to JSON
		converted, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("failed to marshal converted data: %w", err)
		}
		body = converted
	}

	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("failed to parse JSON: %w", err)
	}
	return nil
}

// addChangelogEntry adds a changelog entry for an issue
func (s *JiraSimulator) addChangelogEntry(issueKey string, field, fieldType, from, fromString, to, toString string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addChangelogEntryLocked(issueKey, field, fieldType, from, fromString, to, toString)
}

// addChangelogEntryLocked adds a changelog entry without acquiring the lock (caller must hold it)
func (s *JiraSimulator) addChangelogEntryLocked(issueKey string, field, fieldType, from, fromString, to, toString string) {
	entry := &ChangelogEntry{
		ID:      s.nextCommentID(), // Reuse counter for simplicity
		Created: s.formatTimestamp(time.Now()),
		Author:  s.getDefaultUser(),
		Items: []ChangelogItem{
			{
				Field:      field,
				FieldType:  fieldType,
				FieldID:    field,
				From:       from,
				FromString: fromString,
				To:         to,
				ToString:   toString,
			},
		},
	}

	s.changelog[issueKey] = append(s.changelog[issueKey], entry)
}

// getDefaultUser returns a default user for testing
func (s *JiraSimulator) getDefaultUser() *User {
	return &User{
		AccountID:    "testuser-12345",
		DisplayName:  "Test User",
		Active:       true,
		EmailAddress: "testuser@example.com",
		Self:         s.baseURL() + "/rest/api/3/user?accountId=testuser-12345",
		AvatarURLs: map[string]string{
			"16x16": s.baseURL() + "/avatar/16x16",
			"24x24": s.baseURL() + "/avatar/24x24",
			"32x32": s.baseURL() + "/avatar/32x32",
			"48x48": s.baseURL() + "/avatar/48x48",
		},
	}
}

// getProjectByKeyOrID retrieves a project by key or ID
func (s *JiraSimulator) getProjectByKeyOrID(keyOrID string) *Project {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Try as key first
	if proj, ok := s.projects[keyOrID]; ok {
		return proj
	}

	// Try as ID
	for _, proj := range s.projects {
		if proj.ID == keyOrID {
			return proj
		}
	}

	return nil
}

// extractIssueKeyOrID extracts the issue key/ID from a URL path
func extractIssueKeyOrID(path string) string {
	// Path format: /rest/api/3/issue/{issueKeyOrID}/...
	parts := strings.Split(strings.TrimPrefix(path, "/rest/api/3/issue/"), "/")
	if len(parts) > 0 {
		return parts[0]
	}
	return ""
}
