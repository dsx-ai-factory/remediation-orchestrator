// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurmutil

import (
	"fmt"
	"iter"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// upstream docs: https://slurm.schedmd.com/slurm.conf.html#SECTION_NODE-CONFIGURATION
// Multiple node names may be comma separated (e.g. "alpha,beta,gamma") and/or a simple node range expression may optionally be used to specify numeric ranges of nodes to avoid building a configuration file with large numbers of entries. The node range expression can contain one pair of square brackets with a sequence of comma-separated numbers and/or ranges of numbers separated by a "-" (e.g. "linux[0-64,128]", or "lx[15,18,32-33]"). Note that the numeric ranges can include one or more leading zeros to indicate the numeric portion has a fixed number of digits (e.g. "linux[0000-1023]"). Multiple numeric ranges can be included in the expression (e.g. "rack[0-63]_blade[0-41]"). If one or more numeric expressions are included, one of them must be at the end of the name (e.g. "unit[0-31]rack" is invalid), but arbitrary names can always be used in a comma-separated list.

// nodeInfo holds information about a parsed node
type nodeInfo struct {
	original string // original hostname
	prefix   string // non-numeric prefix
	number   int    // numeric suffix as integer
	format   string // original numeric suffix with padding
	index    int    // original input order for stable sorting
}

// ConvertToNodeListSyntax converts a list of hostnames to SLURM node list syntax
// e.g., ["node001", "node002", "node003"] -> "node[001-003]".
//
// The implementation is slice-based (no map iteration) so it is safe to call
// from Temporal workflow code without tripping workflowcheck.
func ConvertToNodeListSyntax(hostnames []string) string {
	return strings.Join(NodeListElements(hostnames), ",")
}

// NodeListElements returns the comma-separated elements of the SLURM node
// list for hostnames, sorted, e.g. ["login1", "node[001-003]"].
func NodeListElements(hostnames []string) []string {
	if len(hostnames) == 0 {
		return nil
	}

	nodeInfos := parseAndDeduplicateNodes(hostnames)

	// Sort by (prefix, number, index) so nodes sharing a prefix end up
	// adjacent in a deterministic per-prefix order. This replaces the older
	// map-based grouping with a pure slice operation.
	sort.Slice(nodeInfos, func(i, j int) bool {
		if nodeInfos[i].prefix != nodeInfos[j].prefix {
			return nodeInfos[i].prefix < nodeInfos[j].prefix
		}
		a, b := nodeInfos[i], nodeInfos[j]
		if a.number == -1 && b.number == -1 {
			return a.original < b.original
		}
		if a.number == -1 {
			return false
		}
		if b.number == -1 {
			return true
		}
		if a.number != b.number {
			return a.number < b.number
		}
		return a.index < b.index
	})

	var results []string
	for i := 0; i < len(nodeInfos); {
		j := i + 1
		for j < len(nodeInfos) && nodeInfos[j].prefix == nodeInfos[i].prefix {
			j++
		}
		group := nodeInfos[i:j]
		if len(group) == 1 {
			results = append(results, group[0].original)
		} else {
			results = append(results, formatNodesAsRanges(group[0].prefix, group))
		}
		i = j
	}

	sort.Strings(results)
	return results
}

// parseAndDeduplicateNodes parses hostnames and removes duplicates
func parseAndDeduplicateNodes(hostnames []string) []nodeInfo {
	seen := make(map[string]bool)
	var result []nodeInfo
	nodeNumRegex := regexp.MustCompile(`^(.+?)(\d+)$`)

	for i, hostname := range hostnames {
		if seen[hostname] {
			continue // Skip duplicates
		}
		seen[hostname] = true

		matches := nodeNumRegex.FindStringSubmatch(hostname)
		if len(matches) == 3 {
			// Node with numeric suffix
			prefix := matches[1]
			numericPart := matches[2]
			number, err := strconv.Atoi(numericPart)
			if err != nil {
				// Shouldn't happen with regex, but handle gracefully
				result = append(result, nodeInfo{
					original: hostname,
					prefix:   hostname,
					number:   -1, // Special marker for non-numeric
					format:   "",
					index:    i,
				})
			} else {
				result = append(result, nodeInfo{
					original: hostname,
					prefix:   prefix,
					number:   number,
					format:   numericPart,
					index:    i,
				})
			}
		} else {
			// Node without numeric suffix
			result = append(result, nodeInfo{
				original: hostname,
				prefix:   hostname,
				number:   -1, // Special marker for non-numeric
				format:   "",
				index:    i,
			})
		}
	}

	return result
}

// formatNodesAsRanges formats a group of nodes as ranges where possible
func formatNodesAsRanges(prefix string, nodes []nodeInfo) string {
	if len(nodes) == 0 {
		return ""
	}

	// Handle non-numeric nodes (those with number == -1)
	if nodes[0].number == -1 {
		// All nodes in this group should be non-numeric
		var names []string
		for _, node := range nodes {
			names = append(names, node.original)
		}
		return strings.Join(names, ",")
	}

	// Check if all nodes have the same padding format
	canCreateRanges := true
	firstFormatLen := len(nodes[0].format)
	for _, node := range nodes {
		if len(node.format) != firstFormatLen {
			canCreateRanges = false
			break
		}
	}

	if !canCreateRanges {
		// Mixed padding - list individually
		var formats []string
		for _, node := range nodes {
			formats = append(formats, node.format)
		}
		return prefix + "[" + strings.Join(formats, ",") + "]"
	}

	// Create ranges for consecutive sequences
	ranges := createRanges(nodes, firstFormatLen)

	if len(ranges) == 1 && !strings.Contains(ranges[0], "-") {
		// Single node or single non-range item
		return nodes[0].original
	}

	return prefix + "[" + strings.Join(ranges, ",") + "]"
}

// createRanges creates range expressions for consecutive sequences
func createRanges(nodes []nodeInfo, padWidth int) []string {
	if len(nodes) == 0 {
		return nil
	}

	var ranges []string
	i := 0

	for i < len(nodes) {
		start := i
		// Find consecutive sequence
		for i+1 < len(nodes) && nodes[i+1].number == nodes[i].number+1 {
			i++
		}
		end := i

		seqLen := end - start + 1
		if seqLen >= 2 {
			// Create range for 2+ consecutive nodes
			startNum := nodes[start].number
			endNum := nodes[end].number
			ranges = append(ranges, fmt.Sprintf("%0*d-%0*d", padWidth, startNum, padWidth, endNum))
		} else {
			// Single node
			ranges = append(ranges, nodes[start].format)
		}
		i++
	}

	return ranges
}

func checkBracketBalance(nodelist string) error {
	var depth int
	for _, c := range nodelist {
		switch c {
		case '[':
			depth++
		case ']':
			depth--
		default:
		}
		if depth < 0 {
			return fmt.Errorf("more closing brackets than opening brackets: %s", nodelist)
		}
	}
	if depth > 0 {
		return fmt.Errorf("more opening brackets than closing brackets: %s", nodelist)
	}
	return nil
}

// EnumerateNodeList enumerates the nodes in a "node list" as specified using the slurm.conf node list syntax
// The quirks of this format are documented in the upstream docs: https://slurm.schedmd.com/slurm.conf.html#SECTION_NODE-CONFIGURATION
func EnumerateNodeList(nodeList string) (iter.Seq[string], error) {
	nodeList = strings.TrimSpace(nodeList)
	if nodeList == "" {
		// empty block emits an empty sequence
		return func(yield func(string) bool) {}, nil
	}

	// split the nodelist on commas if they are not inside square brackets
	parts, err := splitOnCommasOutsideBrackets(nodeList)
	if err != nil {
		return nil, err
	}

	// enumerate the elements
	subSeqs := make([]iter.Seq[string], 0, len(parts))
	for _, part := range parts {
		subIter, err := enumerateNodeListElement(part)
		if err != nil {
			return nil, err
		}
		subSeqs = append(subSeqs, subIter)
	}

	// combine the sub-sequences
	return func(yield func(string) bool) {
		for _, subSeq := range subSeqs {
			for num := range subSeq {
				if !yield(num) {
					return
				}
			}
		}
	}, nil
}

// splitOnCommasOutsideBrackets splits a string on commas that are not inside square brackets
// e.g. "node0,node1,node[10,12]" -> ["node0", "node1", "node[10,12]"]
func splitOnCommasOutsideBrackets(s string) ([]string, error) {
	var result []string
	var current strings.Builder
	var bracketDepth int

	for _, r := range s {
		switch r {
		case '[':
			bracketDepth++
			current.WriteRune(r)
		case ']':
			bracketDepth--
			current.WriteRune(r)
		case ',':
			if bracketDepth == 0 {
				// Comma outside brackets - split here
				if current.Len() > 0 {
					result = append(result, current.String())
					current.Reset()
				}
			} else {
				// Comma inside brackets - keep it
				current.WriteRune(r)
			}
		default:
			current.WriteRune(r)
		}
		if bracketDepth < 0 {
			return nil, fmt.Errorf("more closing brackets than opening brackets: %s", s)
		}
	}
	if bracketDepth > 0 {
		return nil, fmt.Errorf("more opening brackets than closing brackets: %s", s)
	}

	// Add the last part
	if current.Len() > 0 {
		result = append(result, current.String())
	}

	return result, nil
}

// enumerateNodeListItem enumerates the nodes in a single item of a node list
// The quirks of this format are documented in the upstream docs: https://slurm.schedmd.com/slurm.conf.html#SECTION_NODE-CONFIGURATION
func enumerateNodeListElement(elem string) (iter.Seq[string], error) {
	elem = strings.TrimSpace(elem)
	if elem == "" {
		// emit an empty sequence
		return func(yield func(string) bool) {}, nil
	}

	// make sure the square brackets all have buddies
	if err := checkBracketBalance(elem); err != nil {
		return nil, err
	}

	// Find the last occurrence of [ and ], handle range expressions from right-to-left
	lastOpen := strings.LastIndex(elem, "[")
	lastClose := strings.LastIndex(elem, "]")

	if lastOpen == -1 && lastClose == -1 {
		// no ranges, just a sclar value
		return func(yield func(string) bool) {
			yield(elem)
		}, nil
	}

	if lastOpen == -1 || lastClose == -1 || lastClose < lastOpen {
		return nil, fmt.Errorf("invalid range expression: %s", elem)
	}

	prefix := elem[:lastOpen]
	suffix := elem[lastClose+1:]
	rangePart := elem[lastOpen+1 : lastClose]

	// Parse the range part
	numbers, err := expandRangeExpr(rangePart)
	if err != nil {
		return nil, fmt.Errorf("failed to parse range part '%s': %w", rangePart, err)
	}

	// Recursively expand the prefix, in case there are multiple range expressions
	var prefixes iter.Seq[string]
	if prefix == "" {
		// Bare bracket expression like "[001-003]" -- yield one empty prefix
		// so the range values pass through as-is.
		prefixes = func(yield func(string) bool) { yield("") }
	} else {
		prefixes, err = EnumerateNodeList(prefix)
		if err != nil {
			return nil, fmt.Errorf("failed to parse prefix '%s': %w", prefix, err)
		}
	}

	// Generate hostnames for each number
	return func(yield func(string) bool) {
		for prefix := range prefixes {
			for num := range numbers {
				hostname := prefix + num + suffix
				if !yield(hostname) {
					return
				}
			}
		}
	}, nil
}

// expandRangeExpr parses a range expression like "0-64,128" or "15,18,32-33"
func expandRangeExpr(rangePart string) (iter.Seq[string], error) {
	// Split by comma
	parts := strings.Split(rangePart, ",")

	subSeqs := make([]iter.Seq[string], 0, len(parts))

	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		if strings.Contains(part, "-") {
			// Handle range like "0-64" or "32-33"
			rangeNumbers, err := expandRangeNumeric(part)
			if err != nil {
				return nil, fmt.Errorf("invalid range '%s': %w", part, err)
			}
			subSeqs = append(subSeqs, rangeNumbers)
		} else {
			// Handle single number
			_, err := strconv.Atoi(part)
			if err != nil {
				return nil, fmt.Errorf("invalid number '%s': %w", part, err)
			}

			subSeqs = append(subSeqs, func(yield func(string) bool) {
				yield(part)
			})
		}
	}

	return func(yield func(string) bool) {
		for _, subSeq := range subSeqs {
			for num := range subSeq {
				if !yield(num) {
					return
				}
			}
		}
	}, nil
}

// expandRangeNumeric expands a range like "0-64" into a slice of stringified integers
// . with leading zeros if specified in the input pattern.
func expandRangeNumeric(rangeStr string) (iter.Seq[string], error) {
	parts := strings.Split(rangeStr, "-")
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid range format: %s", rangeStr)
	}

	startStr := strings.TrimSpace(parts[0])
	endStr := strings.TrimSpace(parts[1])

	// If the start number has a leading zero, we need to zero-pad the numbers in the range.
	// "0" is a special case, and does not count as a leading zero.
	// (e.g. "0-12" is considered a valid range, and single digit numbers in it should not be zero-padded,
	// but for "00-12" we should zero-pad the numbers 00-09)
	var shouldZeroPad bool
	var padToLen int
	if strings.HasPrefix(startStr, "0") && startStr != "0" {
		shouldZeroPad = true
		padToLen = len(startStr)
	}

	// he start and end of the range need to have the same number of digits.
	if shouldZeroPad && len(startStr) != len(endStr) {
		return nil, fmt.Errorf("zero-padding specified, butstart and end numbers have different lengths: %s and %s", startStr, endStr)
	}

	start, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return nil, fmt.Errorf("invalid start number '%s': %w", parts[0], err)
	}

	end, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return nil, fmt.Errorf("invalid end number '%s': %w", parts[1], err)
	}

	if start > end {
		return nil, fmt.Errorf("start number %d is greater than end number %d", start, end)
	}

	return func(yield func(string) bool) {
		for i := start; i <= end; i++ {
			var outStr string
			if shouldZeroPad {
				outStr = fmt.Sprintf("%0*d", padToLen, i)
			} else {
				outStr = strconv.Itoa(i)
			}
			if !yield(outStr) {
				return
			}
		}
	}, nil
}
