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
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

//go:embed static/*
var staticFS embed.FS

// workflowData holds workflow file data
type workflowData struct {
	data []byte
	name string
}

// loadStaticDataForConnection loads a connection's fixture data
func loadStaticDataForConnection(conn ConnectionName) (serverInfo []byte, fields []byte, projects [][]byte, workflows []workflowData, err error) {
	fsys, err := connectionFS(conn)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// Load serverinfo
	serverInfoData, readErr := fs.ReadFile(fsys, "serverinfo.json")
	if readErr != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to load serverinfo for connection %q: %w", conn, readErr)
	}

	// Load fields
	fieldsData, readErr := fs.ReadFile(fsys, "fields/fields.json")
	if readErr != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to load fields for connection %q: %w", conn, readErr)
	}

	// Load projects (all .json files in projects directory)
	projectsDir := "projects"
	projectFiles, readDirErr := fs.ReadDir(fsys, projectsDir)
	if readDirErr != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to read projects directory for connection %q: %w", conn, readDirErr)
	}

	var projectsData [][]byte
	for _, entry := range projectFiles {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		projectPath := path.Join(projectsDir, entry.Name())
		projectData, readErr := fs.ReadFile(fsys, projectPath)
		if readErr != nil {
			return nil, nil, nil, nil, fmt.Errorf("failed to load project %s for connection %q: %w", entry.Name(), conn, readErr)
		}
		projectsData = append(projectsData, projectData)
	}

	// Load issue type workflows (all .json files in issuetypes directory)
	issuetypesDir := "issuetypes"
	workflowFiles, readDirErr2 := fs.ReadDir(fsys, issuetypesDir)
	if readDirErr2 != nil {
		// issuetypes directory is optional
		return serverInfoData, fieldsData, projectsData, nil, nil
	}

	var workflowsData []workflowData
	for _, entry := range workflowFiles {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		workflowPath := path.Join(issuetypesDir, entry.Name())
		workflowBytes, readErr := fs.ReadFile(fsys, workflowPath)
		if readErr != nil {
			return nil, nil, nil, nil, fmt.Errorf("failed to load workflow %s for connection %q: %w", entry.Name(), conn, readErr)
		}

		// Extract name from filename (e.g., "bug.json" -> "bug")
		name := strings.TrimSuffix(entry.Name(), ".json")
		workflowsData = append(workflowsData, workflowData{
			data: workflowBytes,
			name: name,
		})
	}

	return serverInfoData, fieldsData, projectsData, workflowsData, nil
}

// loadStaticData loads embedded static data for the simulator's connection
func (s *JiraSimulator) loadStaticData() error {
	// Load static data from embedded filesystem
	serverInfoData, fieldsData, projectsData, workflowsData, err := loadStaticDataForConnection(s.connectionName)
	if err != nil {
		return err
	}

	// Load server info
	if err := json.Unmarshal(serverInfoData, &s.serverInfo); err != nil {
		return fmt.Errorf("failed to unmarshal serverInfo for connection %q: %w", s.connectionName, err)
	}

	// Load fields
	if err := json.Unmarshal(fieldsData, &s.fields); err != nil {
		return fmt.Errorf("failed to unmarshal fields for connection %q: %w", s.connectionName, err)
	}

	// Load projects
	projects := []*Project{}
	for i, projectData := range projectsData {
		var project Project
		if err := json.Unmarshal(projectData, &project); err != nil {
			return fmt.Errorf("failed to unmarshal project %d for connection %q: %w", i, s.connectionName, err)
		}
		projects = append(projects, &project)
	}

	// Index projects and issue types
	for _, proj := range projects {
		proj.Self = s.baseURL() + "/rest/api/3/project/" + proj.Key
		s.projects[proj.Key] = proj

		for _, issueType := range proj.IssueTypes {
			issueType.Self = s.baseURL() + "/rest/api/3/issuetype/" + issueType.ID
			s.issueTypes[issueType.ID] = issueType
		}
	}

	// Load workflows
	for _, wf := range workflowsData {
		var transitions WorkflowTransitions
		if err := json.Unmarshal(wf.data, &transitions); err != nil {
			return fmt.Errorf("failed to unmarshal %s workflow for connection %q: %w", wf.name, s.connectionName, err)
		}

		// Fix up self URLs in transitions
		for i := range transitions.Transitions {
			if transitions.Transitions[i].From != nil {
				transitions.Transitions[i].From.Self = s.baseURL() + "/rest/api/3/status/" + transitions.Transitions[i].From.ID
				if transitions.Transitions[i].From.StatusCategory != nil {
					transitions.Transitions[i].From.StatusCategory.Self = s.baseURL() + "/rest/api/3/statuscategory/" + fmt.Sprint(transitions.Transitions[i].From.StatusCategory.ID)
				}
			}
			for j := range transitions.Transitions[i].Targets {
				if transitions.Transitions[i].Targets[j].To != nil {
					transitions.Transitions[i].Targets[j].To.Self = s.baseURL() + "/rest/api/3/status/" + transitions.Transitions[i].Targets[j].To.ID
					if transitions.Transitions[i].Targets[j].To.StatusCategory != nil {
						transitions.Transitions[i].Targets[j].To.StatusCategory.Self = s.baseURL() + "/rest/api/3/statuscategory/" + fmt.Sprint(transitions.Transitions[i].Targets[j].To.StatusCategory.ID)
					}
				}
			}
		}

		s.transitions[transitions.IssueTypeID] = &transitions
	}

	return nil
}
