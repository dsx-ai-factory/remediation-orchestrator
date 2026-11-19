// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	defaultResourcePageSize = 50
	maxResourcePageSize     = 200
)

type (
	getPodArgs           struct{ ClusterName, Namespace, PodName string }
	getPodResult         struct{ Object map[string]any }
	listPodResourcesArgs struct {
		ClusterName, Namespace, NodeName, LabelSelector string
		Limit                                           int
		ContinueToken                                   string
	}
)

type listEventsArgs struct {
	ClusterName, Namespace, ObjectName, ObjectKind, ObjectUID string
	Limit                                                     int
	ContinueToken                                             string
}
type listDaemonSetsArgs struct {
	ClusterName, Namespace, LabelSelector string
	Limit                                 int
	ContinueToken                         string
}
type diagnosticPage struct {
	Items           []map[string]any `json:"items"`
	ContinueToken   string           `json:"continue_token"`
	ResourceVersion string           `json:"resource_version"`
}
type diagnosticPageArgs struct {
	ClusterName, Namespace, LabelSelector, FieldSelector string
	Limit                                                int
	ContinueToken                                        string
}

func validateDiagnosticNamespace(namespace string) error {
	if namespace != "" && len(validation.IsDNS1123Label(namespace)) != 0 {
		return invalidDiagnosticArgs("invalid namespace")
	}
	return nil
}

func (a *Activities) getPod(ctx context.Context, args getPodArgs) (*getPodResult, error) {
	if err := validateDiagnosticNamespace(args.Namespace); err != nil {
		return nil, err
	}
	if args.Namespace == "" || len(validation.IsDNS1123Subdomain(args.PodName)) != 0 {
		return nil, invalidDiagnosticArgs("valid namespace and pod name are required")
	}
	client, err := a.DynamicClientForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get Kubernetes client: %w", err)
	}
	pod, err := client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "pods"}).Namespace(args.Namespace).Get(ctx, args.PodName, metav1.GetOptions{})
	if err != nil {
		return nil, wrapDiagnosticReadError(err, "couldn't get pod %s/%s", args.Namespace, args.PodName)
	}
	if err := checkDiagnosticPayload(pod.Object); err != nil {
		return nil, err
	}
	return &getPodResult{Object: pod.Object}, nil
}

func (a *Activities) listPodResources(ctx context.Context, args listPodResourcesArgs) (*diagnosticPage, error) {
	if args.NodeName != "" && len(validation.IsDNS1123Subdomain(args.NodeName)) != 0 {
		return nil, invalidDiagnosticArgs("invalid node name")
	}
	selector := ""
	if args.NodeName != "" {
		selector = fields.OneTermEqualSelector("spec.nodeName", args.NodeName).String()
	}
	return a.readDiagnosticPage(ctx, schema.GroupVersionResource{Version: "v1", Resource: "pods"}, diagnosticPageArgs{
		ClusterName: args.ClusterName, Namespace: args.Namespace, LabelSelector: args.LabelSelector, FieldSelector: selector, Limit: args.Limit, ContinueToken: args.ContinueToken,
	})
}

func (a *Activities) listEvents(ctx context.Context, args listEventsArgs) (*diagnosticPage, error) {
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
	return a.readDiagnosticPage(ctx, schema.GroupVersionResource{Version: "v1", Resource: "events"}, diagnosticPageArgs{
		ClusterName: args.ClusterName, Namespace: args.Namespace, FieldSelector: fields.AndSelectors(selectors...).String(), Limit: args.Limit, ContinueToken: args.ContinueToken,
	})
}

func (a *Activities) listDaemonSets(ctx context.Context, args listDaemonSetsArgs) (*diagnosticPage, error) {
	if args.Namespace == "" {
		return nil, invalidDiagnosticArgs("namespace is required for DaemonSets")
	}
	return a.readDiagnosticPage(ctx, schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, diagnosticPageArgs{
		ClusterName: args.ClusterName, Namespace: args.Namespace, LabelSelector: args.LabelSelector, Limit: args.Limit, ContinueToken: args.ContinueToken,
	})
}

// Fixed-resource activities share pagination and payload bounds so diagnostic reads cannot silently drop fields or pages.
func (a *Activities) readDiagnosticPage(ctx context.Context, gvr schema.GroupVersionResource, args diagnosticPageArgs) (*diagnosticPage, error) {
	if err := validateDiagnosticNamespace(args.Namespace); err != nil {
		return nil, err
	}
	if args.Limit < 1 || args.Limit > maxResourcePageSize {
		return nil, invalidDiagnosticArgs("limit must be between 1 and 200")
	}
	if _, err := labels.Parse(args.LabelSelector); err != nil {
		return nil, invalidDiagnosticArgs("invalid label_selector: " + err.Error())
	}
	client, err := a.DynamicClientForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get Kubernetes client: %w", err)
	}
	page, err := client.Resource(gvr).Namespace(args.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: args.LabelSelector, FieldSelector: args.FieldSelector, Limit: int64(args.Limit), Continue: args.ContinueToken,
	})
	if err != nil {
		return nil, wrapDiagnosticReadError(err, "couldn't list %s", gvr.Resource)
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
