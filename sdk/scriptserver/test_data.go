// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptserver

import "time"

// GetMockWorkflowData returns mock workflow data for testing the timeline UI
func GetMockWorkflowData() map[string]interface{} {
	return map[string]interface{}{
		"events": []map[string]interface{}{
			{
				"type":        "FunctionCall",
				"sequence_id": 1,
				"details": map[string]interface{}{
					"functionName": "break_fix_entry",
					"args": []interface{}{
						"cluster_id_triage_class_counts_arg",
						map[string]interface{}{
							"hardware": 2,
							"software": 1,
						},
					},
					"kwargs": map[string]interface{}{
						"cluster_id": "example-dc-h100-001",
						"triage_class_counts": map[string]interface{}{
							"node_triage_runbook": 1,
							"cluster_id_triage_class_counts": map[string]interface{}{
								"hardware": 2,
								"software": 1,
							},
						},
					},
					"position": "break_fix.star:123",
				},
				"timing": map[string]interface{}{
					"started_time":   time.Now().Add(-2 * time.Minute).Format(time.RFC3339),
					"completed_time": time.Now().Add(-1 * time.Minute).Format(time.RFC3339),
				},
			},
			{
				"type":        "Activity",
				"sequence_id": 2,
				"details": map[string]interface{}{
					"name": "get_workflow_logs_url",
					"input": map[string]interface{}{
						"cluster_id_triage_class_counts_input": map[string]interface{}{
							"hardware": 2,
							"software": 1,
						},
					},
					"result": map[string]interface{}{
						"url": "https://logs.example.com/123",
						"cluster_id_triage_class_counts": map[string]interface{}{
							"hardware": 2,
							"software": 1,
						},
					},
					"activityType": "LogActivity",
				},
				"timing": map[string]interface{}{
					"started_time":   time.Now().Add(-1 * time.Minute).Format(time.RFC3339),
					"completed_time": time.Now().Format(time.RFC3339),
				},
			},
			{
				"type":        "Activity",
				"sequence_id": 3,
				"details": map[string]interface{}{
					"name": "query_signals",
					"args": []interface{}{
						"cluster_id_triage_class_counts",
						map[string]interface{}{
							"hardware": 2,
							"software": 1,
						},
					},
					"input": map[string]interface{}{
						"signal_name": "cluster_id_triage_class_counts_signal",
					},
					"result": map[string]interface{}{
						"signal_value": map[string]interface{}{
							"cluster_id_triage_class_counts_result": true,
						},
					},
					"activityType": "SignalActivity",
				},
				"timing": map[string]interface{}{
					"started_time":   time.Now().Add(-30 * time.Second).Format(time.RFC3339),
					"completed_time": time.Now().Add(-25 * time.Second).Format(time.RFC3339),
				},
			},
			{
				"type":        "Activity",
				"sequence_id": 4,
				"details": map[string]interface{}{
					"name": "check_node_health",
					"input": map[string]interface{}{
						"node_id": "example-dc-h100-001",
						"health_checks": []interface{}{
							"gpu_health",
							"memory_health",
							"network_health",
						},
					},
					"result": map[string]interface{}{
						"status": "healthy",
						"metrics": map[string]interface{}{
							"gpu_utilization":   85,
							"memory_usage":      75,
							"network_bandwidth": 10000,
						},
					},
					"activityType": "HealthCheckActivity",
					"error":        nil,
				},
				"timing": map[string]interface{}{
					"started_time":   time.Now().Add(-20 * time.Second).Format(time.RFC3339),
					"completed_time": time.Now().Add(-15 * time.Second).Format(time.RFC3339),
				},
			},
			{
				"type":        "Activity",
				"sequence_id": 5,
				"details": map[string]interface{}{
					"name": "update_node_metadata",
					"input": map[string]interface{}{
						"node_id": "example-dc-h100-001",
						"metadata": map[string]interface{}{
							"last_health_check":  time.Now().Format(time.RFC3339),
							"maintenance_window": "2025-08-06T00:00:00Z",
							"tags": []interface{}{
								"gpu=h100",
								"datacenter=example-dc",
								"maintenance=scheduled",
							},
						},
					},
					"result": map[string]interface{}{
						"success": true,
						"updated_fields": []interface{}{
							"last_health_check",
							"maintenance_window",
							"tags",
						},
					},
					"activityType": "MetadataActivity",
				},
				"timing": map[string]interface{}{
					"started_time":   time.Now().Add(-15 * time.Second).Format(time.RFC3339),
					"completed_time": time.Now().Add(-10 * time.Second).Format(time.RFC3339),
				},
			},
			{
				"type":        "Activity",
				"sequence_id": 6,
				"details": map[string]interface{}{
					"name": "notify_slack",
					"input": map[string]interface{}{
						"channel": "#node-maintenance",
						"message": "Node example-dc-h100-001 health check passed",
						"attachments": []interface{}{
							map[string]interface{}{
								"title": "Health Check Results",
								"fields": []interface{}{
									map[string]interface{}{
										"name":  "Node ID",
										"value": "example-dc-h100-001",
									},
									map[string]interface{}{
										"name":  "Status",
										"value": "healthy",
									},
								},
							},
						},
					},
					"result": map[string]interface{}{
						"message_id": "1234567890",
						"thread_id":  "0987654321",
						"timestamp":  time.Now().Format(time.RFC3339),
					},
					"activityType": "NotificationActivity",
				},
				"timing": map[string]interface{}{
					"started_time":   time.Now().Add(-10 * time.Second).Format(time.RFC3339),
					"completed_time": time.Now().Add(-5 * time.Second).Format(time.RFC3339),
				},
			},
		},
		"workflow_status":     "COMPLETED",
		"workflow_start_time": time.Now().Add(-2 * time.Minute).Format(time.RFC3339),
		"workflow_close_time": time.Now().Format(time.RFC3339),
		"workflow_execution_info": map[string]interface{}{
			"type": "ScriptWorkflow",
		},
	}
}
