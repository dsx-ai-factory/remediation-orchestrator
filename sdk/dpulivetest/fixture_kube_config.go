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
	"errors"

	"github.com/BurntSushi/toml"
)

func (k kubeFixture) routes(ctx context.Context, tc Case) (string, error) {
	d, err := k.deployment(ctx)
	if err != nil {
		return "", err
	}
	mounted := false
	for _, volume := range d.Spec.Template.Spec.Volumes {
		if volume.ConfigMap == nil || volume.ConfigMap.Name != k.cfg.ConfigMap {
			continue
		}
		keyFound := len(volume.ConfigMap.Items) == 0
		for _, item := range volume.ConfigMap.Items {
			if item.Key == k.cfg.ConfigKey {
				keyFound = true
			}
		}
		if !keyFound {
			continue
		}
		for _, container := range d.Spec.Template.Spec.Containers {
			if container.Name == k.cfg.Container {
				for _, mount := range container.VolumeMounts {
					if mount.Name == volume.Name {
						mounted = true
					}
				}
			}
		}
	}
	if !mounted {
		return "", errors.New("approved ConfigMap key is not mounted by the selected test container")
	}
	raw, err := k.configuration(ctx)
	if err != nil {
		return "", err
	}
	var config map[string]any
	if _, err = toml.Decode(raw, &config); err != nil {
		return "", err
	}
	modules, _ := config["modules"].(map[string]any)
	nico, _ := modules[tc.NICoModule].(map[string]any)
	mqtt, _ := modules[k.cfg.MQTTModule].(map[string]any)
	halls, _ := nico["data_halls"].([]map[string]any)
	matched := 0
	for _, hall := range halls {
		if hall["cluster"] == tc.DataHall {
			matched++
			if hall["site_id"] != tc.SiteID || hall["rest_base_url"] != k.cfg.RESTPublicURL || hall["admin_grpc_addr"] != k.cfg.GRPCPublicAddress || hall["agent_grpc_addr"] != nil && hall["agent_grpc_addr"] != "" || hall["agent_call_home"] == true || (hall["agent_rest_url"] != nil && hall["agent_rest_url"] != "") {
				return "", errors.New("test NICo routes bypass fixture")
			}
		}
	}
	if matched != 1 || nico["org"] != k.cfg.Org || nico["disable_nico_rest"] == true || mqtt["broker_url"] != k.cfg.MQTTPublicURL || nico["enable_dpu_remediation"] != true {
		return "", errors.New("fixture routes and enabled gate must be explicit in the test deployment config")
	}
	return raw, nil
}

func disabledConfig(raw, module string) (string, error) {
	var config map[string]any
	if _, err := toml.Decode(raw, &config); err != nil {
		return "", err
	}
	modules, _ := config["modules"].(map[string]any)
	nico, _ := modules[module].(map[string]any)
	if nico == nil {
		return "", errors.New("missing test NICo module")
	}
	nico["enable_dpu_remediation"] = false
	var out bytes.Buffer
	if err := toml.NewEncoder(&out).Encode(config); err != nil {
		return "", err
	}
	return out.String(), nil
}
