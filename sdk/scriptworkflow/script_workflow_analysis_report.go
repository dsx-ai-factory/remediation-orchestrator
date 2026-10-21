// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"
	"sort"
)

// AnalysisSizeReport attributes the serialized event payload retained by an analysis log.
type AnalysisSizeReport struct {
	EventCount              int                     `json:"event_count"`
	TotalSerializedBytes    int64                   `json:"total_serialized_bytes"`
	FunctionSerializedBytes int64                   `json:"function_serialized_bytes"`
	OtherSerializedBytes    int64                   `json:"other_serialized_bytes"`
	EventTypes              []EventTypeSizeAnalysis `json:"event_types"`
	Functions               []FunctionSizeAnalysis  `json:"functions"`
}

// EventTypeSizeAnalysis fingerprints one event class for before/after comparisons.
type EventTypeSizeAnalysis struct {
	EventType            EventType `json:"event_type"`
	EventCount           int       `json:"event_count"`
	TotalSerializedBytes int64     `json:"total_serialized_bytes"`
	MaxEventBytes        int       `json:"max_event_bytes"`
	SHA256               string    `json:"sha256"`
}

// FunctionSizeAnalysis describes how much serialized output one function contributes.
type FunctionSizeAnalysis struct {
	FunctionName         string  `json:"function_name"`
	CallCount            int     `json:"call_count"`
	ReturnCount          int     `json:"return_count"`
	ErrorCount           int     `json:"error_count"`
	TotalSerializedBytes int64   `json:"total_serialized_bytes"`
	MaxEventBytes        int     `json:"max_event_bytes"`
	PercentOfAnalysisLog float64 `json:"percent_of_analysis_log"`
}

// SerializedSizeReport measures the spooled event JSON without retaining decoded events.
func (al *AnalysisLog) SerializedSizeReport() (*AnalysisSizeReport, error) {
	report := &AnalysisSizeReport{EventCount: al.EventCount()}
	byFunction := make(map[string]*FunctionSizeAnalysis)
	type eventTypeAccumulator struct {
		stats  EventTypeSizeAnalysis
		digest hash.Hash
	}
	byEventType := make(map[EventType]*eventTypeAccumulator)

	err := al.ForEachEvent(func(event Event, data json.RawMessage) error {
		size := len(data)
		report.TotalSerializedBytes += int64(size)
		eventType := event.GetType()
		typeStats := byEventType[eventType]
		if typeStats == nil {
			typeStats = &eventTypeAccumulator{
				stats:  EventTypeSizeAnalysis{EventType: eventType},
				digest: sha256.New(),
			}
			byEventType[eventType] = typeStats
		}
		typeStats.stats.EventCount++
		typeStats.stats.TotalSerializedBytes += int64(size)
		typeStats.stats.MaxEventBytes = max(typeStats.stats.MaxEventBytes, size)
		var sizePrefix [8]byte
		binary.BigEndian.PutUint64(sizePrefix[:], uint64(size))
		_, _ = typeStats.digest.Write(sizePrefix[:])
		_, _ = typeStats.digest.Write(data)

		name, isFunction := analysisEventFunctionName(event)
		if !isFunction {
			report.OtherSerializedBytes += int64(size)
			return nil
		}

		report.FunctionSerializedBytes += int64(size)
		stats := byFunction[name]
		if stats == nil {
			stats = &FunctionSizeAnalysis{FunctionName: name}
			byFunction[name] = stats
		}
		switch event.GetType() {
		case EventTypeFunctionCall:
			stats.CallCount++
		case EventTypeFunctionReturn:
			stats.ReturnCount++
		case EventTypeFunctionError:
			stats.ErrorCount++
		}
		stats.TotalSerializedBytes += int64(size)
		stats.MaxEventBytes = max(stats.MaxEventBytes, size)
		return nil
	})
	if err != nil {
		return nil, err
	}
	report.EventTypes = make([]EventTypeSizeAnalysis, 0, len(byEventType))
	for _, accumulator := range byEventType {
		accumulator.stats.SHA256 = hex.EncodeToString(accumulator.digest.Sum(nil))
		report.EventTypes = append(report.EventTypes, accumulator.stats)
	}
	sort.Slice(report.EventTypes, func(i, j int) bool {
		return report.EventTypes[i].EventType < report.EventTypes[j].EventType
	})

	report.Functions = make([]FunctionSizeAnalysis, 0, len(byFunction))
	for _, stats := range byFunction {
		if report.TotalSerializedBytes > 0 {
			stats.PercentOfAnalysisLog = float64(stats.TotalSerializedBytes) / float64(report.TotalSerializedBytes) * 100
		}
		report.Functions = append(report.Functions, *stats)
	}
	sort.Slice(report.Functions, func(i, j int) bool {
		if report.Functions[i].TotalSerializedBytes != report.Functions[j].TotalSerializedBytes {
			return report.Functions[i].TotalSerializedBytes > report.Functions[j].TotalSerializedBytes
		}
		return report.Functions[i].FunctionName < report.Functions[j].FunctionName
	})
	return report, nil
}

func analysisEventFunctionName(event Event) (string, bool) {
	switch event := event.(type) {
	case *FunctionCallEvent:
		return event.Details.FunctionName, true
	case *FunctionReturnEvent:
		return event.Details.FunctionName, true
	case *FunctionErrorEvent:
		return event.Details.FunctionName, true
	default:
		return "", false
	}
}
