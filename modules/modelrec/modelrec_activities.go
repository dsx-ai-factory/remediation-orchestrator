// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package modelrec

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

func processArchive(ctx context.Context, archive string) (string, error) {
	tempDir, err := os.MkdirTemp("", "modelrec_logs_")
	if err != nil {
		return "", fmt.Errorf("mkdir: %w", err)
	}
	defer os.RemoveAll(tempDir)

	if error := extractArchive(ctx, archive, tempDir); error != nil {
		return "", error
	}

	files, err := collectLogFiles(tempDir)
	if err != nil {
		return "", err
	}

	counts, err := scanLogs(files)
	if err != nil {
		return "", err
	}

	result := summarize(counts)
	return result, nil
}

// Unpack tar.xz into dest
func extractArchive(ctx context.Context, archive, dest string) error {
	cmd := exec.CommandContext(ctx, "tar", "-xJf", archive, "-C", dest)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Extract %q: %v\n%s", archive, err, out)
	}
	return nil
}

// Walks dest and returns all .txt under var/log
func collectLogFiles(dest string) ([]string, error) {
	var files []string
	err := filepath.Walk(dest, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(strings.ToLower(p), ".txt") {
			return nil
		}
		files = append(files, p)
		return nil
	})
	return files, err
}

// Fills count map to reduce repeating log messages
func scanLogs(files []string) (map[string]int, error) {
	matchRe := regexp.MustCompile(`(?i)\b(error|warning|invalid|failed)\b`)
	normRe := regexp.MustCompile(`\b[0-9A-Fa-f]{6,}\b`)
	counts := make(map[string]int)

	for _, f := range files {
		file, _ := os.Open(f)
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			line := scanner.Text()
			if matchRe.MatchString(line) {
				counts[strings.TrimSpace(normRe.ReplaceAllString(line, "<ID>"))]++
			}
		}
		file.Close()
	}
	return counts, nil
}

// Builds the single string result from counts
func summarize(counts map[string]int) string {
	var sb strings.Builder
	for msg, cnt := range counts {
		if cnt > 1 {
			sb.WriteString(fmt.Sprintf("%s (%d times)\n", msg, cnt))
		} else {
			sb.WriteString(msg + "\n")
		}
	}
	return sb.String()
}
