// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	defaultResourcePageSize = 50
	maxResourcePageSize     = 200
)

type listEventsArgs struct {
	ClusterName, Namespace, ObjectName, ObjectKind, ObjectUID string
	Limit                                                     int
	ContinueToken                                             string
}
type diagnosticPage struct {
	Items           []map[string]any `json:"items"`
	ContinueToken   string           `json:"continue_token"`
	ResourceVersion string           `json:"resource_version"`
}

func validateDiagnosticNamespace(namespace string) error {
	if namespace != "" && len(validation.IsDNS1123Label(namespace)) != 0 {
		return invalidDiagnosticArgs("invalid namespace")
	}
	return nil
}

func (a *Activities) listEvents(ctx context.Context, args listEventsArgs) (*diagnosticPage, error) {
	if err := validateDiagnosticNamespace(args.Namespace); err != nil {
		return nil, err
	}
	if args.Limit < 1 || args.Limit > maxResourcePageSize {
		return nil, invalidDiagnosticArgs("limit must be between 1 and 200")
	}
	selectors := []fields.Selector{}
	if args.ObjectName != "" {
		selectors = append(selectors, fields.OneTermEqualSelector("involvedObject.name", args.ObjectName))
	}
	if args.ObjectKind != "" {
		selectors = append(selectors, fields.OneTermEqualSelector("involvedObject.kind", args.ObjectKind))
	}
	if args.ObjectUID != "" {
		selectors = append(selectors, fields.OneTermEqualSelector("involvedObject.uid", args.ObjectUID))
	}
	client, err := a.DynamicClientForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get Kubernetes client: %w", err)
	}
	page, err := client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "events"}).Namespace(args.Namespace).List(ctx, metav1.ListOptions{
		FieldSelector: fields.AndSelectors(selectors...).String(), Limit: int64(args.Limit), Continue: args.ContinueToken,
	})
	if err != nil {
		return nil, wrapDiagnosticReadError(err, "couldn't list events")
	}
	if len(page.Items) > args.Limit {
		return nil, invalidDiagnosticArgs("server exceeded requested limit; narrow selectors or namespace")
	}
	result := &diagnosticPage{Items: make([]map[string]any, 0, len(page.Items)), ContinueToken: page.GetContinue(), ResourceVersion: page.GetResourceVersion()}
	for _, item := range page.Items {
		result.Items = append(result.Items, item.Object)
	}
	if err := checkDiagnosticPayload(result); err != nil {
		return nil, err
	}
	return result, nil
}

func checkDiagnosticPayload(value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("couldn't encode diagnostic response: %w", err)
	}
	if len(payload) > maxDiagnosticResultBytes {
		return invalidDiagnosticArgs("diagnostic response exceeds 256 KiB; for lists reduce limit or narrow selectors")
	}
	return nil
}
