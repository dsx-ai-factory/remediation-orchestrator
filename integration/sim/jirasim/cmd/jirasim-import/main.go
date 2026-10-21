// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim/importer"
)

func main() {
	// Define CLI flags
	connectionName := flag.String("connection", "", "Connection name (required)")
	jiraURL := flag.String("url", os.Getenv("JIRA_URL"), "Jira server URL (or set JIRA_URL env var)")
	email := flag.String("email", os.Getenv("JIRA_EMAIL"), "Jira email for Basic Auth (or set JIRA_EMAIL env var)")
	apiToken := flag.String("token", os.Getenv("JIRA_API_TOKEN"), "Jira API token for Basic Auth (or set JIRA_API_TOKEN env var)")
	bearerToken := flag.String("bearer", os.Getenv("JIRA_BEARER_TOKEN"), "Jira Bearer token (or set JIRA_BEARER_TOKEN env var)")
	projects := flag.String("projects", "", "Comma-separated list of project keys to include (default: all)")
	outputDir := flag.String("output", "", "Output directory for static files (required)")
	dryRun := flag.Bool("dry-run", false, "Print what would be done without writing files")
	force := flag.Bool("force", false, "Overwrite existing connection data")
	verbose := flag.Bool("verbose", false, "Print detailed information including API call URLs")

	flag.Parse()

	// Validate required parameters
	if *connectionName == "" {
		fmt.Fprintf(os.Stderr, "Error: --connection is required\n")
		flag.Usage()
		os.Exit(1)
	}

	if *outputDir == "" {
		fmt.Fprintf(os.Stderr, "Error: --output is required\n")
		flag.Usage()
		os.Exit(1)
	}

	if *jiraURL == "" {
		fmt.Fprintf(os.Stderr, "Error: --url or JIRA_URL environment variable is required\n")
		flag.Usage()
		os.Exit(1)
	}

	// Validate authentication: either Basic Auth (email + token) OR Bearer token
	hasBasicAuth := *email != "" && *apiToken != ""
	hasBearerToken := *bearerToken != ""

	if !hasBasicAuth && !hasBearerToken {
		fmt.Fprintf(os.Stderr, "Error: Authentication required. Provide either:\n")
		fmt.Fprintf(os.Stderr, "  - Basic Auth: --email/--token or JIRA_EMAIL/JIRA_API_TOKEN environment variables\n")
		fmt.Fprintf(os.Stderr, "  - Bearer Token: --bearer or JIRA_BEARER_TOKEN environment variable\n")
		flag.Usage()
		os.Exit(1)
	}

	if hasBasicAuth && hasBearerToken {
		fmt.Fprintf(os.Stderr, "Error: Provide either Basic Auth OR Bearer token, not both\n")
		flag.Usage()
		os.Exit(1)
	}

	// Parse project filter
	var projectFilter []string
	if *projects != "" {
		projectFilter = strings.Split(*projects, ",")
		for i := range projectFilter {
			projectFilter[i] = strings.TrimSpace(projectFilter[i])
		}
	}

	// Create importer config
	config := importer.Config{
		JiraURL:        *jiraURL,
		Email:          *email,
		APIToken:       *apiToken,
		BearerToken:    *bearerToken,
		ConnectionName: *connectionName,
		ProjectFilter:  projectFilter,
		OutputDir:      *outputDir,
		DryRun:         *dryRun,
		Force:          *force,
		Verbose:        *verbose,
	}

	// Run import
	fmt.Printf("Importing Jira configuration from %s\n", *jiraURL)
	fmt.Printf("Connection name: %s\n", *connectionName)
	if len(projectFilter) > 0 {
		fmt.Printf("Project filter: %v\n", projectFilter)
	}
	fmt.Println()

	imp := importer.New(config)
	if err := imp.Import(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	if *dryRun {
		fmt.Println("\nDry run completed. No files were written.")
		fmt.Println("Run without --dry-run to write files.")
	} else {
		fmt.Println("\nImport completed successfully!")
		fmt.Printf("Files written to: %s/%s/\n", *outputDir, *connectionName)
		fmt.Println("\nNext steps:")
		fmt.Println("1. Review the generated files")
		fmt.Println("2. Embed the directory in a package that registers it with jirasim.RegisterConnection from init()")
		fmt.Println("3. Blank-import that package in the tests that use the connection")
	}
}
