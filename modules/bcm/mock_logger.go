// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package bcm

// mockLogger is a mock object that implements the logger interface
// and can be used interchangeably with the temporal logger objects.
// This enables us to mock temporal logging at the module level without undue headaches.
type mockLogger struct {
	entries []*logEntry
}

type logEntry struct {
	level string
	msg   string
	tags  []interface{}
}

func (c *mockLogger) addEntry(level, msg string, tags []interface{}) {
	c.entries = append(c.entries, &logEntry{level, msg, tags})
}

func (c *mockLogger) Debug(msg string, tags ...interface{}) { c.addEntry("DEBUG", msg, tags) }
func (c *mockLogger) Info(msg string, tags ...interface{})  { c.addEntry("INFO", msg, tags) }
func (c *mockLogger) Warn(msg string, tags ...interface{})  { c.addEntry("WARN", msg, tags) }
func (c *mockLogger) Error(msg string, tags ...interface{}) { c.addEntry("ERROR", msg, tags) }

func (c *mockLogger) hasEntry(level, msg string, atLeastTags ...interface{}) bool {
	for _, entry := range c.entries {
		if entry.level == level && entry.msg == msg {
			allTagsFound := true
			for i := 0; i < len(atLeastTags); i += 2 {
				if i+1 >= len(atLeastTags) || !entry.hasTag(atLeastTags[i], atLeastTags[i+1]) {
					allTagsFound = false
					break
				}
			}
			if allTagsFound {
				return true
			}
		}
	}
	return false
}

func (l *logEntry) hasTag(k, v interface{}) bool {
	for i := 0; i < len(l.tags); i += 2 {
		if l.tags[i] == k && i+1 < len(l.tags) && l.tags[i+1] == v {
			return true
		}
	}
	return false
}
