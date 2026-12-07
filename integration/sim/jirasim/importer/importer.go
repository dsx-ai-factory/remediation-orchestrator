// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

// Config holds the configuration for importing Jira data
type Config struct {
	JiraURL        string
	Email          string // For Basic Auth
	APIToken       string // For Basic Auth
	BearerToken    string // For Bearer token auth (alternative to Basic Auth)
	ConnectionName string
	ProjectFilter  []string // If empty, import all projects
	OutputDir      string
	DryRun         bool
	Force          bool
	Verbose        bool
}

// Importer handles importing Jira configuration
type Importer struct {
	config     Config
	client     *http.Client
	apiVersion int // 2 or 3, detected from server
}

// New creates a new Importer
func New(config Config) *Importer {
	return &Importer{
		config: config,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// Import performs the import operation
func (imp *Importer) Import() error {
	// Check if connection already exists
	outputPath := filepath.Join(imp.config.OutputDir, imp.config.ConnectionName)
	if _, err := os.Stat(outputPath); err == nil && !imp.config.Force {
		return fmt.Errorf("connection %q already exists at %s (use --force to overwrite)",
			imp.config.ConnectionName, outputPath)
	}

	// Detect server API version and fetch server info
	fmt.Println("Detecting server API version...")
	serverInfo, err := imp.detectAPIVersion()
	if err != nil {
		return fmt.Errorf("failed to detect API version: %w", err)
	}
	fmt.Printf("  ✓ Using API v%d\n", imp.apiVersion)
	if version, ok := serverInfo["version"].(string); ok {
		fmt.Printf("  ✓ Server version: %s\n", version)
	}

	// Fetch data from Jira
	fmt.Println("\nFetching fields...")
	fields, err := imp.fetchFields()
	if err != nil {
		return fmt.Errorf("failed to fetch fields: %w", err)
	}
	fmt.Printf("  ✓ Found %d fields\n", len(fields))

	fmt.Println("\nFetching projects...")
	projects, err := imp.fetchProjects()
	if err != nil {
		return fmt.Errorf("failed to fetch projects: %w", err)
	}

	// Filter projects if needed
	if len(imp.config.ProjectFilter) > 0 {
		projects = imp.filterProjects(projects)
	}

	if len(projects) == 0 {
		return fmt.Errorf("no projects found matching filter")
	}

	fmt.Printf("  ✓ Found %d project(s)\n", len(projects))
	for _, proj := range projects {
		fmt.Printf("    - %s (%s)\n", proj["key"], proj["name"])
	}

	// Convert Wiki Markup to ADF if we fetched from v2 API
	if imp.apiVersion == 2 {
		fmt.Println("\nConverting Wiki Markup to ADF...")
		for _, proj := range projects {
			imp.convertProjectToADF(proj)
		}
		fmt.Println("  ✓ Conversion complete")
	}

	// Fetch components for each project
	fmt.Println("\nFetching components...")
	for _, proj := range projects {
		projKey := proj["key"].(string)
		components, err := imp.fetchComponents(projKey)
		if err != nil {
			fmt.Printf("  ⚠ Warning: failed to fetch components for %s: %v\n", projKey, err)
			continue
		}
		if len(components) > 0 {
			proj["components"] = components
			fmt.Printf("  ✓ %s: Found %d component(s)\n", projKey, len(components))
		} else {
			fmt.Printf("  - %s: No components\n", projKey)
		}
	}

	// Fetch workflows for each issue type
	fmt.Println("\nFetching workflows...")
	workflows := make(map[string]interface{})
	seenIssueTypes := make(map[string]bool)

	for _, proj := range projects {
		projKey := proj["key"].(string)

		fmt.Printf("  Fetching statuses for %s...\n", projKey)
		statusesByID, issueTypesFromStatuses, err := imp.fetchProjectStatusesByIssueType(projKey)
		if err != nil {
			fmt.Printf("  ⚠ Warning: failed to fetch statuses for %s: %v\n", projKey, err)
			continue
		}

		// Fall back to statuses endpoint when project list didn't return issueTypes
		projIssueTypes, ok := proj["issueTypes"].([]interface{})
		if !ok || len(projIssueTypes) == 0 {
			projIssueTypes = issueTypesFromStatuses
			if len(projIssueTypes) > 0 {
				proj["issueTypes"] = projIssueTypes
			}
		}

		for _, it := range projIssueTypes {
			issueType := it.(map[string]interface{})
			issueTypeID := issueType["id"].(string)
			issueTypeName := issueType["name"].(string)

			if seenIssueTypes[issueTypeID] {
				continue
			}
			seenIssueTypes[issueTypeID] = true

			statuses := statusesByID[issueTypeID]
			if len(statuses) == 0 {
				fmt.Printf("    ⚠ No statuses for issue type %s\n", issueTypeName)
				continue
			}

			transitions := imp.buildTransitions(statuses)
			workflows[issueTypeID] = map[string]interface{}{
				"issuetypeID":   issueTypeID,
				"issuetypeName": issueTypeName,
				"transitions":   transitions,
			}
			fmt.Printf("    ✓ %s: %d transitions\n", issueTypeName, len(transitions))
		}
	}

	// Resolve every file name before writing, so a rejected name leaves no
	// partial connection behind.
	projectFiles := make([]string, len(projects))
	for i, proj := range projects {
		projKey := proj["key"].(string)
		filename, ok := jsonFileName(projKey)
		if !ok {
			return fmt.Errorf("project key %q does not name a file in the projects directory", projKey)
		}
		projectFiles[i] = filename
	}
	issueTypeFiles := make(map[string]string, len(workflows))
	for issueTypeID, workflow := range workflows {
		issueTypeName := workflow.(map[string]interface{})["issuetypeName"].(string)
		filename, ok := jsonFileName(issueTypeFileStem(issueTypeName))
		if !ok {
			return fmt.Errorf("issue type name %q does not name a file in the issuetypes directory", issueTypeName)
		}
		issueTypeFiles[issueTypeID] = filename
	}

	// Write files
	if !imp.config.DryRun {
		fmt.Println("\nWriting files...")

		// Create output directory structure
		fieldsDir := filepath.Join(outputPath, "fields")
		projectsDir := filepath.Join(outputPath, "projects")
		issuetypesDir := filepath.Join(outputPath, "issuetypes")

		if err := os.MkdirAll(fieldsDir, 0o755); err != nil {
			return fmt.Errorf("failed to create fields directory: %w", err)
		}
		if err := os.MkdirAll(projectsDir, 0o755); err != nil {
			return fmt.Errorf("failed to create projects directory: %w", err)
		}
		if err := os.MkdirAll(issuetypesDir, 0o755); err != nil {
			return fmt.Errorf("failed to create issuetypes directory: %w", err)
		}

		// Write serverinfo.json
		serverInfoFile := filepath.Join(outputPath, "serverinfo.json")
		if err := imp.writeJSON(serverInfoFile, serverInfo); err != nil {
			return fmt.Errorf("failed to write serverinfo.json: %w", err)
		}
		fmt.Println("  ✓ serverinfo.json")

		// Write fields/fields.json
		fieldsFile := filepath.Join(fieldsDir, "fields.json")
		if err := imp.writeJSON(fieldsFile, fields); err != nil {
			return fmt.Errorf("failed to write fields.json: %w", err)
		}
		fmt.Println("  ✓ fields/fields.json")

		// Write project files
		for i, proj := range projects {
			filename := projectFiles[i]
			if err := imp.writeJSON(filepath.Join(projectsDir, filename), proj); err != nil {
				return fmt.Errorf("failed to write %s: %w", filename, err)
			}
			fmt.Printf("  ✓ projects/%s\n", filename)
		}

		// Write workflow files
		for issueTypeID, workflow := range workflows {
			filename := issueTypeFiles[issueTypeID]
			if err := imp.writeJSON(filepath.Join(issuetypesDir, filename), workflow); err != nil {
				return fmt.Errorf("failed to write %s: %w", filename, err)
			}
			fmt.Printf("  ✓ issuetypes/%s (issue type ID: %s)\n", filename, issueTypeID)
		}
	} else {
		fmt.Println("\n[DRY RUN] Would write:")
		fmt.Println("  - serverinfo.json")
		fmt.Printf("  - fields/fields.json (%d fields)\n", len(fields))
		for _, filename := range projectFiles {
			fmt.Printf("  - projects/%s\n", filename)
		}
		for _, filename := range issueTypeFiles {
			fmt.Printf("  - issuetypes/%s\n", filename)
		}
	}

	return nil
}

// issueTypeFileStem returns the workflow file stem for an issue type name.
func issueTypeFileStem(name string) string {
	stem := strings.ToLower(name)
	stem = strings.ReplaceAll(stem, " ", "_")
	return strings.ReplaceAll(stem, "-", "_")
}

// jsonFileName returns stem + ".json" and whether that is a single file name.
// The simulator loads only files directly inside projects/ and issuetypes/.
func jsonFileName(stem string) (string, bool) {
	filename := stem + ".json"
	return filename, filepath.IsLocal(filename) && filepath.Base(filename) == filename
}

// detectAPIVersion detects whether the Jira server uses v2 or v3 API and returns serverInfo
func (imp *Importer) detectAPIVersion() (map[string]interface{}, error) {
	// All Jira servers support the v2 serverInfo endpoint
	url := fmt.Sprintf("%s/rest/api/2/serverInfo", strings.TrimSuffix(imp.config.JiraURL, "/"))
	var serverInfo map[string]interface{}
	if err := imp.doRequest(url, &serverInfo); err != nil {
		return nil, fmt.Errorf("unable to connect to Jira server: %w", err)
	}

	// Determine API version from deploymentType
	// Server = v2, Cloud = v3
	deploymentType, _ := serverInfo["deploymentType"].(string)
	if strings.EqualFold(deploymentType, "Server") {
		imp.apiVersion = 2
	} else {
		// Default to v3 for Cloud and other deployment types
		imp.apiVersion = 3
	}

	if imp.config.Verbose {
		version, _ := serverInfo["version"].(string)
		fmt.Printf("  Server version: %s, deployment: %s\n", version, deploymentType)
	}

	return serverInfo, nil
}

// apiPath returns the appropriate API path prefix for the detected version
func (imp *Importer) apiPath(endpoint string) string {
	return fmt.Sprintf("%s/rest/api/%d/%s",
		strings.TrimSuffix(imp.config.JiraURL, "/"),
		imp.apiVersion,
		endpoint)
}

// fetchFields fetches all field definitions
func (imp *Importer) fetchFields() ([]interface{}, error) {
	url := imp.apiPath("field")

	var fields []interface{}
	if err := imp.doRequest(url, &fields); err != nil {
		return nil, err
	}

	return fields, nil
}

// fetchProjects fetches all projects with their issue types
func (imp *Importer) fetchProjects() ([]map[string]interface{}, error) {
	url := imp.apiPath("project?expand=issueTypes")

	var projects []map[string]interface{}
	if err := imp.doRequest(url, &projects); err != nil {
		return nil, err
	}

	return projects, nil
}

// fetchComponents fetches all components for a project
func (imp *Importer) fetchComponents(projectKey string) ([]interface{}, error) {
	url := imp.apiPath(fmt.Sprintf("project/%s/components", projectKey))

	var components []interface{}
	if err := imp.doRequest(url, &components); err != nil {
		return nil, err
	}

	// Transform components to match our simulator's format
	// Only keep id, self, name, description
	result := make([]interface{}, 0, len(components))
	for _, comp := range components {
		compMap := comp.(map[string]interface{})
		simplified := map[string]interface{}{
			"id":   compMap["id"],
			"self": compMap["self"],
			"name": compMap["name"],
		}
		if desc, hasDesc := compMap["description"]; hasDesc && desc != nil && desc != "" {
			simplified["description"] = desc
		}
		result = append(result, simplified)
	}

	return result, nil
}

// fetchProjectStatusesByIssueType fetches all statuses for a project grouped by issue type.
// Returns a map of issueTypeID -> statuses and a slice of minimal issueType entries.
func (imp *Importer) fetchProjectStatusesByIssueType(projectKey string) (map[string][]interface{}, []interface{}, error) {
	url := imp.apiPath(fmt.Sprintf("project/%s/statuses", projectKey))

	var statusesByIssueType []interface{}
	if err := imp.doRequest(url, &statusesByIssueType); err != nil {
		return nil, nil, err
	}

	statusMap := make(map[string][]interface{})
	var issueTypes []interface{}

	for _, item := range statusesByIssueType {
		itemMap := item.(map[string]interface{})
		id, _ := itemMap["id"].(string)
		statuses, _ := itemMap["statuses"].([]interface{})
		if id == "" {
			continue
		}
		statusMap[id] = statuses
		issueType := map[string]interface{}{
			"id":   id,
			"name": itemMap["name"],
		}
		if subtask, ok := itemMap["subtask"]; ok {
			issueType["subtask"] = subtask
		}
		issueTypes = append(issueTypes, issueType)
	}

	return statusMap, issueTypes, nil
}

// buildTransitions builds simplified workflow transitions from a list of statuses.
func (imp *Importer) buildTransitions(statuses []interface{}) []interface{} {
	var transitions []interface{}
	for i, status := range statuses {
		statusMap := status.(map[string]interface{})
		targets := []interface{}{
			map[string]interface{}{
				"id":   fmt.Sprintf("t%d", i),
				"name": fmt.Sprintf("Keep %s", statusMap["name"]),
				"to":   statusMap,
			},
		}
		if i < len(statuses)-1 {
			next := statuses[i+1].(map[string]interface{})
			targets = append(targets, map[string]interface{}{
				"id":   fmt.Sprintf("t%d_to_%d", i, i+1),
				"name": fmt.Sprintf("Move to %s", next["name"]),
				"to":   next,
			})
		}
		if i > 0 {
			prev := statuses[i-1].(map[string]interface{})
			targets = append(targets, map[string]interface{}{
				"id":   fmt.Sprintf("t%d_to_%d", i, i-1),
				"name": fmt.Sprintf("Back to %s", prev["name"]),
				"to":   prev,
			})
		}
		transitions = append(transitions, map[string]interface{}{
			"from":    statusMap,
			"targets": targets,
		})
	}
	return transitions
}

// filterProjects filters projects based on the project filter
func (imp *Importer) filterProjects(projects []map[string]interface{}) []map[string]interface{} {
	if len(imp.config.ProjectFilter) == 0 {
		return projects
	}

	filterMap := make(map[string]bool)
	for _, key := range imp.config.ProjectFilter {
		filterMap[strings.ToUpper(key)] = true
	}

	var filtered []map[string]interface{}
	for _, proj := range projects {
		fmt.Printf("checking %s\n", proj["key"])
		if filterMap[strings.ToUpper(proj["key"].(string))] {
			filtered = append(filtered, proj)
		}
	}

	return filtered
}

// doRequest performs an authenticated request to the Jira API
func (imp *Importer) doRequest(url string, result interface{}) error {
	if imp.config.Verbose {
		fmt.Printf("  → GET %s\n", url)
	}

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}

	// Set authentication: Bearer token or Basic Auth
	if imp.config.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+imp.config.BearerToken)
	} else {
		req.SetBasicAuth(imp.config.Email, imp.config.APIToken)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := imp.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if imp.config.Verbose {
		fmt.Printf("  ← HTTP %d (%d bytes)\n", resp.StatusCode, len(body))
	}

	return json.Unmarshal(body, result)
}

// convertProjectToADF converts Wiki Markup content to ADF for a project
func (imp *Importer) convertProjectToADF(proj map[string]interface{}) {
	// Convert project description
	if desc, ok := proj["description"].(string); ok && desc != "" {
		if adf, err := atlassian.WikiMarkupToADF(desc); err == nil {
			proj["description"] = adf
		}
	}

	// Convert component descriptions
	if components, ok := proj["components"].([]interface{}); ok {
		for _, comp := range components {
			if compMap, ok := comp.(map[string]interface{}); ok {
				if desc, ok := compMap["description"].(string); ok && desc != "" {
					if adf, err := atlassian.WikiMarkupToADF(desc); err == nil {
						compMap["description"] = adf
					}
				}
			}
		}
	}
}

// sortJSONData recursively sorts arrays of objects by id, key, or name fields
func sortJSONData(data interface{}) {
	switch v := data.(type) {
	case []interface{}:
		// Sort this array if it contains objects with id/key/name fields
		if len(v) > 0 {
			// Check if first element is an object with sortable fields
			if obj, ok := v[0].(map[string]interface{}); ok {
				hasSortableField := false
				var sortField string

				// Prefer id, then key, then name
				if _, hasID := obj["id"]; hasID {
					sortField = "id"
					hasSortableField = true
				} else if _, hasKey := obj["key"]; hasKey {
					sortField = "key"
					hasSortableField = true
				} else if _, hasName := obj["name"]; hasName {
					sortField = "name"
					hasSortableField = true
				}

				if hasSortableField {
					sort.Slice(v, func(i, j int) bool {
						objI, okI := v[i].(map[string]interface{})
						objJ, okJ := v[j].(map[string]interface{})
						if !okI || !okJ {
							return false
						}

						valI, okI := objI[sortField]
						valJ, okJ := objJ[sortField]
						if !okI || !okJ {
							return false
						}

						// Convert to strings for comparison
						strI := fmt.Sprintf("%v", valI)
						strJ := fmt.Sprintf("%v", valJ)
						return strI < strJ
					})
				}
			}
		}

		// Recursively sort nested structures
		for _, item := range v {
			sortJSONData(item)
		}

	case map[string]interface{}:
		// Recursively sort all values in the map
		for _, value := range v {
			sortJSONData(value)
		}
	}
}

// writeJSON writes data to a JSON file with pretty formatting
func (imp *Importer) writeJSON(filename string, data interface{}) error {
	// Sort arrays before marshaling
	sortJSONData(data)

	jsonData, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(filename, jsonData, 0o644)
}
