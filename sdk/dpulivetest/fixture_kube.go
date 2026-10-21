// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

type (
	kubeFixture struct {
		cfg     FixtureConfig
		execute func(context.Context, []byte, ...string) ([]byte, error)
	}
	kubeDeployment struct {
		Metadata struct{ UID, ResourceVersion string }
		Spec     struct {
			Replicas int
			Selector struct{ MatchLabels map[string]string }
			Template struct {
				Metadata struct{ Annotations map[string]string }
				Spec     struct {
					Containers []struct {
						Name, Image  string
						VolumeMounts []struct{ Name string }
					}
					Volumes []struct {
						Name      string
						ConfigMap *struct {
							Name  string
							Items []struct{ Key string }
						}
					}
				}
			}
		}
	}
)

type kubePod struct {
	Metadata struct {
		Name, UID         string
		DeletionTimestamp *time.Time
		OwnerReferences   []struct{ UID string }
	}
	Status struct {
		Conditions        []struct{ Type, Status string }
		ContainerStatuses []struct{ Name, ImageID string }
	}
}

func (k kubeFixture) run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	scoped := append([]string{"--context", k.cfg.KubeContext, "--namespace", k.cfg.Namespace}, args...)
	if k.execute != nil {
		return k.execute(ctx, stdin, scoped...)
	}
	cmd := exec.CommandContext(ctx, "kubectl", scoped...)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = time.Second
	var out limitedBuffer
	out.limit = 4 * 1024 * 1024
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, errors.New("scoped Kubernetes operation failed")
	}
	return out.Bytes(), nil
}

func (k kubeFixture) deployment(ctx context.Context) (kubeDeployment, error) {
	var d kubeDeployment
	raw, err := k.run(ctx, nil, "get", "deployment", k.cfg.Deployment, "-o", "json")
	if err != nil {
		return d, err
	}
	if err = json.Unmarshal(raw, &d); err != nil {
		return d, err
	}
	if d.Metadata.UID != k.cfg.DeploymentUID || len(d.Spec.Selector.MatchLabels) == 0 {
		return d, errors.New("deployment UID or selector differs from approved fixture")
	}
	return d, nil
}

func (k kubeFixture) pods(ctx context.Context) ([]kubePod, error) {
	d, err := k.deployment(ctx)
	if err != nil {
		return nil, err
	}
	labels := []string{}
	for key, value := range d.Spec.Selector.MatchLabels {
		labels = append(labels, key+"="+value)
	}
	slices.Sort(labels)
	raw, err := k.run(ctx, nil, "get", "pods", "-l", strings.Join(labels, ","), "-o", "json")
	if err != nil {
		return nil, err
	}
	var list struct{ Items []kubePod }
	if err = json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	// A shared label is insufficient authority to delete a pod. Its ReplicaSet
	// must itself belong to the exact approved Deployment UID.
	var sets struct {
		Items []struct {
			Metadata struct {
				UID             string
				OwnerReferences []struct{ UID string }
			}
		}
	}
	raw, err = k.run(ctx, nil, "get", "replicasets", "-l", strings.Join(labels, ","), "-o", "json")
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &sets); err != nil {
		return nil, err
	}
	owners := map[string]bool{}
	for _, set := range sets.Items {
		for _, owner := range set.Metadata.OwnerReferences {
			if owner.UID == d.Metadata.UID {
				owners[set.Metadata.UID] = true
			}
		}
	}
	pods := []kubePod{}
	for _, pod := range list.Items {
		for _, owner := range pod.Metadata.OwnerReferences {
			if owners[owner.UID] {
				pods = append(pods, pod)
				break
			}
		}
	}
	return pods, nil
}

func readyPod(p kubePod) bool {
	if p.Metadata.DeletionTimestamp != nil {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == "Ready" && c.Status == "True" {
			return true
		}
	}
	return false
}

func (k kubeFixture) revision(ctx context.Context) (string, error) {
	pods, err := k.pods(ctx)
	if err != nil {
		return "", err
	}
	d, err := k.deployment(ctx)
	if err != nil {
		return "", err
	}
	if d.Spec.Replicas == 0 {
		for _, c := range d.Spec.Template.Spec.Containers {
			if c.Name == k.cfg.Container && imageDigest(c.Image) != "" {
				return imageDigest(c.Image), nil
			}
		}
		return "", errors.New("stopped test deployment must pin its image digest")
	}
	revision := ""
	for _, p := range pods {
		if !readyPod(p) {
			continue
		}
		for _, c := range p.Status.ContainerStatuses {
			if c.Name == k.cfg.Container {
				value := imageDigest(c.ImageID)
				if value == "" || (revision != "" && revision != value) {
					return "", errors.New("deployment image identity is absent or inconsistent")
				}
				revision = value
			}
		}
	}
	if revision == "" {
		return "", errors.New("no ready approved container")
	}
	return revision, nil
}

func (k kubeFixture) instanceIDs(ctx context.Context) (string, error) {
	pods, err := k.pods(ctx)
	if err != nil {
		return "", err
	}
	ids := []string{}
	for _, p := range pods {
		if readyPod(p) {
			ids = append(ids, p.Metadata.UID)
		}
	}
	slices.Sort(ids)
	if len(ids) == 0 {
		return "", errors.New("no ready fixture workers")
	}
	return strings.Join(ids, ","), nil
}

func (k kubeFixture) ready(ctx context.Context) error {
	_, err := k.run(ctx, nil, "rollout", "status", "deployment/"+k.cfg.Deployment, "--timeout=120s")
	return err
}

func (k kubeFixture) failover(ctx context.Context, identity string) (string, error) {
	pods, err := k.pods(ctx)
	if err != nil {
		return "", err
	}
	count := 0
	var victim *kubePod
	for i := range pods {
		p := &pods[i]
		if readyPod(*p) {
			count++
		}
		if identity == p.Metadata.Name || strings.HasSuffix(identity, "@"+p.Metadata.Name) {
			victim = p
		}
	}
	if count < 2 || victim == nil || !readyPod(*victim) {
		return "", errors.New("failover requires two ready workers and an exact worker-to-pod identity")
	}
	before, err := k.instanceIDs(ctx)
	if err != nil {
		return "", err
	}
	// UID preconditions prevent a recreated pod from being deleted by a stale
	// activity identity. No node or shared service is modified.
	patch, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": map[string]string{"uid": victim.Metadata.UID}})
	_, err = k.run(ctx, patch, "delete", "--raw", "/api/v1/namespaces/"+k.cfg.Namespace+"/pods/"+victim.Metadata.Name, "-f", "-")
	return before, err
}

func (k kubeFixture) scale(ctx context.Context, n int) error {
	d, err := k.deployment(ctx)
	if err != nil {
		return err
	}
	if d.Metadata.ResourceVersion == "" {
		return errors.New("deployment resource version is missing")
	}
	_, err = k.run(ctx, nil, "scale", "deployment/"+k.cfg.Deployment, "--resource-version="+d.Metadata.ResourceVersion, fmt.Sprintf("--current-replicas=%d", d.Spec.Replicas), fmt.Sprintf("--replicas=%d", n))
	return err
}

func (k kubeFixture) resume(ctx context.Context, n int) error {
	if n < 1 {
		return errors.New("missing original replica count")
	}
	if err := k.scale(ctx, n); err != nil {
		return err
	}
	return k.ready(ctx)
}

type kubeConfigMap struct {
	Metadata struct{ UID, ResourceVersion string }
	Data     map[string]string
}

func (k kubeFixture) configMap(ctx context.Context) (kubeConfigMap, error) {
	var object kubeConfigMap
	raw, err := k.run(ctx, nil, "get", "configmap", k.cfg.ConfigMap, "-o", "json")
	if err != nil {
		return object, err
	}
	if err = json.Unmarshal(raw, &object); err != nil {
		return object, err
	}
	if object.Metadata.UID != k.cfg.ConfigMapUID || object.Metadata.ResourceVersion == "" || object.Data[k.cfg.ConfigKey] == "" {
		return object, errors.New("configuration identity, resource version or approved key mismatch")
	}
	return object, nil
}

func (k kubeFixture) configuration(ctx context.Context) (string, error) {
	object, err := k.configMap(ctx)
	return object.Data[k.cfg.ConfigKey], err
}

func (k kubeFixture) restore(ctx context.Context, expected, original string) error {
	object, err := k.configMap(ctx)
	if err != nil {
		return err
	}
	current := object.Data[k.cfg.ConfigKey]
	if current != expected && current != original {
		return errors.New("test ConfigMap changed externally; refusing to overwrite operator configuration")
	}
	key := strings.ReplaceAll(strings.ReplaceAll(k.cfg.ConfigKey, "~", "~0"), "/", "~1")
	patch := []map[string]any{{"op": "test", "path": "/metadata/uid", "value": object.Metadata.UID}, {"op": "test", "path": "/metadata/resourceVersion", "value": object.Metadata.ResourceVersion}, {"op": "test", "path": "/data/" + key, "value": current}, {"op": "replace", "path": "/data/" + key, "value": original}}
	raw, _ := json.Marshal(patch)
	if _, err = k.run(ctx, raw, "patch", "configmap", k.cfg.ConfigMap, "--type=json", "--patch-file=/dev/stdin"); err != nil {
		return err
	}
	d, err := k.deployment(ctx)
	if err != nil {
		return err
	}
	annotations := d.Spec.Template.Metadata.Annotations
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations["kubectl.kubernetes.io/restartedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	patch = []map[string]any{{"op": "test", "path": "/metadata/uid", "value": d.Metadata.UID}, {"op": "test", "path": "/metadata/resourceVersion", "value": d.Metadata.ResourceVersion}, {"op": "add", "path": "/spec/template/metadata/annotations", "value": annotations}}
	raw, _ = json.Marshal(patch)
	if _, err = k.run(ctx, raw, "patch", "deployment", k.cfg.Deployment, "--type=json", "--patch-file=/dev/stdin"); err != nil {
		return err
	}
	return k.ready(ctx)
}

func (k kubeFixture) waitStopped(ctx context.Context) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		pods, err := k.pods(ctx)
		if err != nil {
			return err
		}
		if len(pods) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func imageDigest(image string) string {
	at := strings.LastIndex(image, "sha256:")
	if at < 0 {
		return ""
	}
	digest := image[at:]
	if len(digest) != 71 {
		return ""
	}
	if _, err := hex.DecodeString(digest[7:]); err != nil {
		return ""
	}
	return digest
}
