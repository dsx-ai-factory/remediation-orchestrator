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

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"

	sshmod "github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
)

const (
	BcmCloudService                           = "cmcloud"
	BcmCloudServiceGetOCIGpuMemoryClusterCall = "getOCIGPUMemoryCluster"
	BcmCloudServiceTerminateCall              = "terminate"

	BcmDeviceService                         = "cmdevice"
	BcmDeviceServiceGetCloudNodeCall         = "getCloudNode"
	BcmDeviceServiceGetComputeNodesCall      = "getComputeNodes"
	BcmDeviceServiceGetNodeCall              = "getNode"
	BcmDeviceServiceGetNodesCall             = "getNodes"
	BcmDeviceServiceGetSysInfoCollectorsCall = "getSysInfoCollectors"
	BcmDeviceServicePowerOperationCall       = "powerOperation"
	BcmDeviceServicePpoweroperationCall      = "ppoweroperation"
	BcmDeviceServicePrebootCall              = "preboot"
	BcmDeviceServiceGetCategoriesCall        = "getCategories"
	BcmDeviceServiceRemoveDeviceCall         = "removeDevice"

	BcmGuiService                  = "cmgui"
	BcmGuiServiceGetNodeStatusCall = "getNodeStatus"

	BcmMainService                    = "cmmain"
	BcmMainServiceGetServerStatusCall = "getServerStatus"

	BcmStatusService          = "cmstatus"
	BcmStatusServiceCloseCall = "close"

	BcmAvailableCall = "available"

	BcmNodeStatusUp   = "UP"
	BcmNodeStatusDown = "DOWN"

	errorInvalidArgument        = "InvalidArgument"
	errorHttpRequestBodyMarshal = "HttpRequestBodyMarshalError"
	errorHttpRequestCreate      = "HttpRequestCreateError"
	errorHttpClientCreate       = "HttpClientCreateError"
	errorHttpRequestSend        = "HttpRequestSendError"
	errorHttpResponseRead       = "HttpResponseReadError"
	errorBcmResponse            = "BcmResponseError"
	errorBcmNodeState           = "BcmNodeStateError"
)

type bcmActivities struct {
	// cachedClient is a fallback for direct invokeRPC test paths. Registered
	// activities use bcmActivitySession so concurrent activity executions do
	// not share one tunnel.
	cachedClient      *http.Client
	cachedClientClose func()
	clientMu          sync.Mutex
	newHTTPClient     func(context.Context, ModuleConfig, bcmTunnelCreator) (*http.Client, func(), error)
	createTunnel      bcmTunnelCreator
	config            ModuleConfig
	baseURL           string
	logger            Logger
}

type bcmTunnelCreator func(context.Context, string, int) (*sshmod.Tunnel, error)

type bcmActivitySessionContextKey struct{}

type bcmActivitySession struct {
	bcma   *bcmActivities
	client *http.Client
	close  func()
}

func (s *bcmActivitySession) Client(ctx context.Context) (*http.Client, error) {
	if s.client != nil {
		return s.client, nil
	}
	client, closeClient, err := s.bcma.newHTTPClient(ctx, s.bcma.config, s.bcma.createTunnel)
	if err != nil {
		return nil, err
	}
	s.client = client
	s.close = closeClient
	return client, nil
}

func (s *bcmActivitySession) Close() {
	if s.close != nil {
		s.close()
		s.close = nil
	}
}

func bcmTLSConfig(config ModuleConfig) (*tls.Config, error) {
	tlsConfig := &tls.Config{
		InsecureSkipVerify: config.DisableSSLVerification,
	}
	if config.CertFile != "" && config.CertKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(config.CertFile, config.CertKeyFile)
		if err != nil {
			return nil, fmt.Errorf("could not load client certificate: %w", err)
		}
		tlsConfig.Certificates = []tls.Certificate{cert}
	}
	return tlsConfig, nil
}

func newBCMHTTPClient(ctx context.Context, config ModuleConfig, createTunnel bcmTunnelCreator) (*http.Client, func(), error) {
	tlsConfig, err := bcmTLSConfig(config)
	if err != nil {
		return nil, nil, err
	}

	transport := &http.Transport{
		TLSClientConfig: tlsConfig,
	}
	closeClient := transport.CloseIdleConnections
	if createTunnel != nil {
		targetHost, targetPort, err := bcmTunnelTarget(config.URL)
		if err != nil {
			return nil, nil, err
		}
		tunnel, err := createTunnel(ctx, targetHost, targetPort)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create BCM SSH tunnel: %w", err)
		}
		if tunnel == nil || tunnel.Listener == nil {
			if tunnel != nil && tunnel.Cancel != nil {
				tunnel.Cancel()
			}
			return nil, nil, fmt.Errorf("failed to create BCM SSH tunnel: tunnel listener is not available")
		}
		listenerAddr := tunnel.Listener.Addr().String()
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialer := net.Dialer{}
			return dialer.DialContext(ctx, network, listenerAddr)
		}
		closeClient = func() {
			transport.CloseIdleConnections()
			if tunnel.Cancel != nil {
				tunnel.Cancel()
			}
		}
	}

	return &http.Client{
		Transport: otelhttp.NewTransport(transport),
	}, closeClient, nil
}

func bcmActivitySessionFromContext(ctx context.Context) (*bcmActivitySession, bool) {
	session, ok := ctx.Value(bcmActivitySessionContextKey{}).(*bcmActivitySession)
	return session, ok && session != nil
}

func (bcma *bcmActivities) sessionContext(ctx context.Context) (context.Context, func()) {
	if _, ok := bcmActivitySessionFromContext(ctx); ok {
		return ctx, func() {}
	}
	session := &bcmActivitySession{bcma: bcma}
	return context.WithValue(ctx, bcmActivitySessionContextKey{}, session), session.Close
}

func bcmHTTPClientCreateApplicationError(err error) error {
	return temporal.NewApplicationError(
		fmt.Sprintf("failed to create HTTP client: %v", err),
		errorHttpClientCreate,
		err,
	)
}

func withBCMActivitySession[I, O any](bcma *bcmActivities, fn func(context.Context, I) (*O, error)) func(context.Context, I) (*O, error) {
	return func(ctx context.Context, input I) (*O, error) {
		sessionCtx, closeSession := bcma.sessionContext(ctx)
		defer closeSession()
		return fn(sessionCtx, input)
	}
}

func bcmTunnelTarget(rawURL string) (string, int, error) {
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return "", 0, fmt.Errorf("failed to parse BCM URL: %w", err)
	}
	targetHost := parsedURL.Hostname()
	if targetHost == "" {
		return "", 0, fmt.Errorf("BCM URL must include a host")
	}
	if port := parsedURL.Port(); port != "" {
		targetPort, err := strconv.Atoi(port)
		if err != nil {
			return "", 0, fmt.Errorf("BCM URL port must be numeric: %w", err)
		}
		if targetPort <= 0 || targetPort > 65535 {
			return "", 0, fmt.Errorf("BCM URL port must be between 1 and 65535")
		}
		return targetHost, targetPort, nil
	}
	if parsedURL.Scheme == "http" {
		return targetHost, 80, nil
	}
	return targetHost, 443, nil
}

func (bcma *bcmActivities) client(ctx context.Context) (*http.Client, error) {
	if session, ok := bcmActivitySessionFromContext(ctx); ok {
		return session.Client(ctx)
	}

	bcma.clientMu.Lock()
	defer bcma.clientMu.Unlock()

	if bcma.cachedClient != nil {
		return bcma.cachedClient, nil
	}

	client, closeClient, err := bcma.newHTTPClient(ctx, bcma.config, bcma.createTunnel)
	if err != nil {
		return nil, err
	}
	bcma.cachedClient = client
	bcma.cachedClientClose = closeClient
	return client, nil
}

func (bcma *bcmActivities) closeCachedClient(staleClient *http.Client) {
	bcma.clientMu.Lock()
	defer bcma.clientMu.Unlock()

	if bcma.cachedClient != staleClient {
		return
	}
	if bcma.cachedClientClose != nil {
		bcma.cachedClientClose()
	}
	bcma.cachedClient = nil
	bcma.cachedClientClose = nil
}

type (
	getAvailableOciNodesArgs struct{}
	getOciNodesArgs          struct{}
	getOciNodesResult        struct {
		Nodes []OCICloudNode
	}
)

// fetchOciComputeNodes fetches OCI cloud nodes and filters out service nodes without a valid GPU memory cluster.
func (bcma *bcmActivities) fetchOciComputeNodes(ctx context.Context) ([]OCICloudNode, error) {
	nodes, err := bcma.invokeGetComputeNodesRPC(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get compute nodes: %w", err)
	}

	res := make([]OCICloudNode, 0)
	for _, node := range nodes {
		if node.CloudSettings == nil {
			continue
		}
		// "Service" nodes like the mgmt and login nodes do not belong to a GPU memory cluster.
		gmc := node.CloudSettings.GpuMemoryCluster
		if gmcUUID, err := uuid.Parse(gmc); err != nil || gmcUUID == uuid.Nil {
			continue
		}
		res = append(res, node)
	}
	return res, nil
}

// getAvailableOciNodes returns OCI cloud nodes that are not yet powered on.
func (bcma *bcmActivities) getAvailableOciNodes(ctx context.Context, _ getAvailableOciNodesArgs) (*getOciNodesResult, error) {
	nodes, err := bcma.fetchOciComputeNodes(ctx)
	if err != nil {
		return nil, err
	}

	res := make([]OCICloudNode, 0)
	for _, node := range nodes {
		// IP will be 0.0.0.0 if the node is not powered on.
		if len(node.Interfaces) == 0 || node.Interfaces[0].IP != "0.0.0.0" {
			continue
		}
		res = append(res, node)
	}
	return &getOciNodesResult{Nodes: res}, nil
}

// getOciNodes returns all OCI cloud nodes regardless of power state.
func (bcma *bcmActivities) getOciNodes(ctx context.Context, _ getOciNodesArgs) (*getOciNodesResult, error) {
	nodes, err := bcma.fetchOciComputeNodes(ctx)
	if err != nil {
		return nil, err
	}
	return &getOciNodesResult{Nodes: nodes}, nil
}

type (
	getNodeArgs struct {
		Node string
	}
	getNodeResult struct {
		NodeUUID string
	}
)

func (bcma *bcmActivities) getNode(ctx context.Context, args getNodeArgs) (*getNodeResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = log.With(activity.GetLogger(ctx), "node", args.Node)
	} else {
		logger = bcma.logger
	}

	if args.Node == "" {
		return nil, temporal.NewNonRetryableApplicationError("node name is required", "InvalidArgument", nil)
	}

	logger.Info("Getting node...")
	node, err := bcma.invokeGetNodeRPC(ctx, args.Node)
	if err != nil {
		logger.Error("Error returned when attempting to call getNode RPC")
		return nil, err
	}

	logger.Info("Got node", "nodeObject", node)
	if node.UUID == "" {
		logger.Error("node UUID is empty")
		return nil, temporal.NewNonRetryableApplicationError("failed to get node UUID", errorBcmResponse, nil)
	}

	return &getNodeResult{NodeUUID: node.UUID}, nil
}

type (
	getNodeWithCloudSettingsArgs struct {
		Node string
	}
	getNodeWithCloudSettingsResult struct {
		Node NodeWithCloudSettings
	}
)

func (bcma *bcmActivities) getNodeWithCloudSettings(ctx context.Context, args getNodeWithCloudSettingsArgs) (*getNodeWithCloudSettingsResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = log.With(activity.GetLogger(ctx), "node", args.Node)
	} else {
		logger = bcma.logger
	}

	if args.Node == "" {
		return nil, temporal.NewNonRetryableApplicationError("node name is required", "InvalidArgument", nil)
	}

	logger.Info("Getting node with cloud settings...")
	node, err := bcma.invokeGetNodeWithCloudSettingsRPC(ctx, args.Node)
	if err != nil {
		logger.Error("Error returned when attempting to call getNodeWithCloudSettings RPC")
		return nil, err
	}

	logger.Info("Got node with cloud settings", "nodeObject", node)
	if node.UUID == "" {
		logger.Error("node UUID is empty")
		return nil, temporal.NewNonRetryableApplicationError("failed to get node UUID", errorBcmResponse, nil)
	}

	return &getNodeWithCloudSettingsResult{Node: *node}, nil
}

type (
	getNodesArgs   struct{}
	getNodesResult struct {
		Nodes []Node
	}
)

func (bcma *bcmActivities) getNodes(ctx context.Context, args getNodesArgs) (*getNodesResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = log.With(activity.GetLogger(ctx), "bcm_rpc", "getNodes")
	} else {
		logger = bcma.logger
	}

	logger.Info("Getting nodes...")
	nodes, err := bcma.invokeGetNodesRPC(ctx)
	if err != nil {
		logger.Error("Error returned when attempting to call getNodes RPC", "error", err)
		return nil, err
	}
	return &getNodesResult{Nodes: *nodes}, nil
}

type (
	getSysInfoCollectorsArgs struct {
		NodeUUIDs []string
	}
	getSysInfoCollectorsResult struct {
		SysInfoCollectors []SysInfoCollector
	}
	getVendorTagsResult struct {
		VendorTags map[string]string
	}
	getSysinfoResult struct {
		Sysinfo map[string]map[string]string
	}
	getSysinfoGPUsHashResult struct {
		GPUSerialHashes map[string]string
	}
)

func (bcma *bcmActivities) getSysInfoCollectors(ctx context.Context, args getSysInfoCollectorsArgs) (*getSysInfoCollectorsResult, error) {
	sysInfoCollectors, err := bcma.fetchSysInfoCollectors(ctx, args)
	if err != nil {
		return nil, err
	}

	return &getSysInfoCollectorsResult{SysInfoCollectors: sysInfoCollectors}, nil
}

func (bcma *bcmActivities) getVendorTags(ctx context.Context, args getSysInfoCollectorsArgs) (*getVendorTagsResult, error) {
	sysInfoCollectors, err := bcma.fetchSysInfoCollectors(ctx, args)
	if err != nil {
		return nil, err
	}

	return &getVendorTagsResult{VendorTags: sysInfoCollectorsVendorTags(sysInfoCollectors)}, nil
}

func (bcma *bcmActivities) getSysinfo(ctx context.Context, args getSysInfoCollectorsArgs) (*getSysinfoResult, error) {
	sysInfoCollectors, err := bcma.fetchSysInfoCollectors(ctx, args)
	if err != nil {
		return nil, err
	}

	return &getSysinfoResult{Sysinfo: sysInfoCollectorsMap(sysInfoCollectors)}, nil
}

func (bcma *bcmActivities) getSysinfoGPUsHash(ctx context.Context, args getSysInfoCollectorsArgs) (*getSysinfoGPUsHashResult, error) {
	sysInfoCollectors, err := bcma.fetchSysInfoCollectors(ctx, args)
	if err != nil {
		return nil, err
	}

	return &getSysinfoGPUsHashResult{GPUSerialHashes: sysInfoCollectorsGPUSerialHashes(sysInfoCollectors)}, nil
}

func (bcma *bcmActivities) fetchSysInfoCollectors(ctx context.Context, args getSysInfoCollectorsArgs) ([]SysInfoCollector, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
	} else {
		logger = bcma.logger
	}

	logger.Info("Getting SysinfoCollectors...", "nodeUUIDs", args.NodeUUIDs)
	sysInfoCollectors, err := bcma.invokeGetSysInfoCollectorsRPC(ctx, args.NodeUUIDs)
	if err != nil {
		logger.Error("Error returned when attempting to call getSysInfoCollectors RPC", "nodeUUIDs", args.NodeUUIDs)
		return nil, err
	}

	return sysInfoCollectors, nil
}

type (
	resetNodeArgs struct {
		NodeUUID string
	}
	bcmResetNodeResult struct {
		Success bool
	}
)

// resetNode sends the command to BCM to restart the node using BMC or CSP APIs
// If all goes well, the node should come back shortly and be accessible without any further action taken.
func (bcma *bcmActivities) resetNode(ctx context.Context, args resetNodeArgs) (*bcmResetNodeResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
	} else {
		logger = bcma.logger
	}
	nodes := []string{args.NodeUUID}
	success, err := bcma.invokePowerOperationRPC(ctx, args.NodeUUID, "RESET")
	if err != nil {
		logger.Error("Error returned when attempting to call power operation API", "nodes", nodes)
		return nil, err
	}

	if !success {
		logger.Error("failed to reset node")
		return nil, temporal.NewApplicationError("failed to reset node", errorBcmResponse, nil)
	}

	return &bcmResetNodeResult{Success: success}, nil
}

type (
	restartNodeArgs struct {
		NodeUUID string
	}
	restartNodeResult struct {
		Success bool
	}
)

// restartNode sends the command to BCM to restart the node from userspace
// If all goes well, the node should come back shortly and be accessible without any further action taken.
func (bcma *bcmActivities) restartNode(ctx context.Context, args restartNodeArgs) (*restartNodeResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
	} else {
		logger = bcma.logger
	}
	nodes := []string{args.NodeUUID}
	success, err := bcma.invokePRebootRPC(ctx, logger, nodes)
	if err != nil {
		logger.Error("Error returned when attempting to call preboot API", "nodes", nodes)
		return nil, err
	}

	if !success {
		logger.Error("failed to reset node")
		return nil, temporal.NewApplicationError("failed to reset node", errorBcmResponse, nil)
	}

	return &restartNodeResult{Success: success}, nil
}

type (
	terminateNodeArgs struct {
		NodeUUID string
	}
	terminateNodeResult struct {
		Success bool
	}
)

// terminateNode sends the command to BCM to tear down the VM associated with the node and release the hardware.
// This is usually done in order to return the hardware back to the data center operators for maintenance.
func (bcma *bcmActivities) terminateNode(ctx context.Context, args terminateNodeArgs) (*terminateNodeResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
	} else {
		logger = bcma.logger
	}

	nodes := []string{args.NodeUUID}
	logger = log.With(logger, "nodes", nodes)

	logger.Info("Terminating nodes...")
	success, err := bcma.invokeTerminateRPC(ctx, logger, nodes)
	if err != nil {
		logger.Error("Error returned when attempting to call terminate API", "nodes", nodes)
		return nil, err
	}

	logger.Info("Successfully terminated nodes")
	return &terminateNodeResult{Success: success}, nil
}

type (
	closeNodeArgs struct {
		NodeUUID      string
		UserMessage   string
		UpdateMessage bool
	}
	closeNodeResult struct {
		Success bool
	}
)

func (bcma *bcmActivities) closeNode(ctx context.Context, args closeNodeArgs) (*closeNodeResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
	} else {
		logger = bcma.logger
	}

	if args.NodeUUID == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"node UUID is required",
			errorInvalidArgument,
			nil,
		)
	}

	logger = log.With(logger, "node_uuid", args.NodeUUID)
	logger.Info("Closing device in BCM")

	success, err := bcma.invokeCloseRPC(ctx, args.NodeUUID, args.UserMessage, args.UpdateMessage)
	if err != nil {
		logger.Error("Error returned when attempting to call close API")
		return nil, err
	}
	if success {
		logger.Info("Successfully closed device in BCM")
	} else {
		logger.Error("BCM did not close device")
	}

	return &closeNodeResult{Success: success}, nil
}

type (
	waitForNodeTerminatedArgs struct {
		Node string
	}
	waitForNodeTerminatedResult struct{}
)

func (bcma *bcmActivities) waitForNodeTerminated(ctx context.Context, args waitForNodeTerminatedArgs) (*waitForNodeTerminatedResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
	} else {
		logger = bcma.logger
	}

	if args.Node == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"node name is required",
			errorInvalidArgument,
			nil,
		)
	}

	cn, err := bcma.invokeGetCloudNodeRPC(ctx, args.Node)
	if err != nil {
		return nil, fmt.Errorf("failed to get cloud node info: %w", err)
	}

	if cn.CloudSettings == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			"missing cloud settings from bcm node info",
			errorBcmResponse,
			nil,
		)
	}

	// successful termination of a node will result in the InstanceID being empty
	if cn.CloudSettings.InstanceID != "" {
		logger.Info("OCI instance has not yet been terminated", "InstanceID", cn.CloudSettings.InstanceID)
		return nil, temporal.NewApplicationError(
			"OCI instance has not yet been terminated",
			errorBcmNodeState,
			nil,
		)
	}

	return &waitForNodeTerminatedResult{}, nil
}

type (
	removeDeviceArgs struct {
		NodeUUID string
	}
	removeDeviceResult struct {
		Success bool
	}
)

// removeDevice removes a device from BCM entirely via CMDevice.removeDevice.
// The node must be in a DOWN state for removal to succeed.
func (bcma *bcmActivities) removeDevice(ctx context.Context, args removeDeviceArgs) (*removeDeviceResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
	} else {
		logger = bcma.logger
	}

	nodes := []string{args.NodeUUID}
	logger = log.With(logger, "nodes", nodes)

	logger.Info("Removing device from BCM...")
	success, err := bcma.invokeRemoveDeviceRPC(ctx, args.NodeUUID)
	if err != nil {
		logger.Error("Error returned when attempting to call removeDevice API")
		return nil, err
	}

	logger.Info("Successfully removed device from BCM")
	return &removeDeviceResult{Success: success}, nil
}

type (
	powerOnNodeArgs struct {
		NodeUUID string
	}
	powerOnNodeResult struct{}
)

func (bcma *bcmActivities) powerOnNode(ctx context.Context, args powerOnNodeArgs) (*powerOnNodeResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
		logger = log.With(logger, "node", args.NodeUUID)
	} else {
		logger = bcma.logger
	}

	logger.Info("Powering on node", "node", args.NodeUUID)
	_, err := bcma.invokePowerOperationRPC(ctx, args.NodeUUID, "ON")
	if err != nil {
		logger.Error("Error returned when attempting to call poweroperation API in powerOnNode()", "error", err)
		return nil, err
	}

	logger.Info("Successfully powered on node", "node", args.NodeUUID)
	return &powerOnNodeResult{}, nil
}

type (
	powerOffNodeArgs struct {
		NodeUUID string
	}
	powerOffNodeResult struct{}
)

func (bcma *bcmActivities) powerOffNode(ctx context.Context, args powerOffNodeArgs) (*powerOffNodeResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
		logger = log.With(logger, "node", args.NodeUUID)
	} else {
		logger = bcma.logger
	}

	logger.Info("Powering off node", "node", args.NodeUUID)
	_, err := bcma.invokePowerOperationRPC(ctx, args.NodeUUID, "OFF")
	if err != nil {
		logger.Error("Error returned when attempting to call poweroperation API in powerOnNode()", "error", err)
		return nil, err
	}

	logger.Info("Successfully powered off node", "node", args.NodeUUID)
	return &powerOffNodeResult{}, nil
}

type (
	bulkRecreateArgs struct {
		Nodes []string
	}
	bulkRecreateResult struct {
		Success bool
	}
)

// bulkRecreate attempts to terminate all the submitted nodes and then tries to power them back on.
// It doesn't wait to see if any of the nodes were rebuilt/powered on as expected.
func (bcma *bcmActivities) bulkRecreate(ctx context.Context, args bulkRecreateArgs) (*bulkRecreateResult, error) {
	var logger Logger
	if bcma.logger == nil {
		logger = activity.GetLogger(ctx)
	} else {
		logger = bcma.logger
	}
	logger = log.With(logger, "nodes", args.Nodes)

	success, err := bcma.invokeTerminateRPC(ctx, logger, args.Nodes)
	if err != nil {
		logger.Error("Error returned when attempting to call terminate API in bulkRecreate()", "nodes", args.Nodes)
		return nil, err
	}
	if !success {
		return nil, temporal.NewNonRetryableApplicationError(
			"bulk terminate returned failure.  Halting.",
			"BCMError",
			nil,
		)
	}

	_, err = bcma.invokePPowerOperationRPC(ctx, args.Nodes, "ON")
	if err != nil {
		logger.Error("Error returned when attempting to call ppoweroperation API in bulkRecreate()", "nodes", args.Nodes)
		return nil, err
	}

	// We currently don't try to figure out whether the operation worked, since it's async.
	// It's an open question as to whether we should make this call synchronous and wait here for all the nodes to come back.
	// Note that in the Temporal workflow context, this operation must appear synchronous at the Starlark level.
	// So the question is whether or not we need to use the power operation API to track the operations we've launched here.
	// For now, we're relying on higher-level logic to determine what's "good enough" in this case.
	return &bulkRecreateResult{Success: true}, nil
}

type (
	getNodeStatusArgs struct {
		NodeUUID string
	}
	getNodeStatusResult struct {
		NodeStatus *GuiNodeStatus
	}
)

func (bcma *bcmActivities) getNodeStatus(ctx context.Context, args getNodeStatusArgs) (*getNodeStatusResult, error) {
	nodeStatuses, err := bcma.getNodeStatusList(ctx, getNodeStatusListArgs{NodeUUIDs: []string{args.NodeUUID}})
	if err != nil {
		return nil, err
	}

	return &getNodeStatusResult{NodeStatus: &(*nodeStatuses.NodeStatusList)[0]}, nil
}

type (
	getNodeStatusListArgs struct {
		NodeUUIDs []string
	}
	getNodeStatusListResult struct {
		NodeStatusList *[]GuiNodeStatus
	}
)

func (bcma *bcmActivities) getNodeStatusList(ctx context.Context, args getNodeStatusListArgs) (*getNodeStatusListResult, error) {
	var l Logger
	if bcma.logger == nil {
		l = activity.GetLogger(ctx)
		l = log.With(l, "node", args.NodeUUIDs)
	} else {
		l = bcma.logger
	}

	if len(args.NodeUUIDs) == 0 {
		l.Error("No node UUIDs provided")
		return nil, temporal.NewNonRetryableApplicationError(
			"no node UUIDs provided",
			errorInvalidArgument,
			nil,
		)
	}

	l.Info("Getting node status list...")
	nodeStatusList, err := bcma.invokeGetNodeStatusRPC(ctx, args.NodeUUIDs)
	if err != nil {
		l.Error("Error returned when attempting to get the node status")
		return nil, err
	}

	if len(nodeStatusList) == 0 {
		l.Error("No statuses returned from getNodeStatusRPC")
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("no statuses returned from getNodeStatusRPC for nodes %s", args.NodeUUIDs),
			errorBcmResponse,
			nil,
		)
	}
	l.Info("Got node status list", "nodeStatus", nodeStatusList)
	return &getNodeStatusListResult{NodeStatusList: &nodeStatusList}, nil
}

type (
	getNodeStatusesByHostnameArgs struct {
		Hostnames []string
	}
	getNodeStatusesByHostnameResult struct {
		Statuses map[string]string
		Errors   map[string]string
	}
)

func (bcma *bcmActivities) getNodeStatusesByHostname(ctx context.Context, args getNodeStatusesByHostnameArgs) (*getNodeStatusesByHostnameResult, error) {
	if len(args.Hostnames) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			"no hostnames provided",
			errorInvalidArgument,
			nil,
		)
	}

	nodesResult, err := bcma.getNodes(ctx, getNodesArgs{})
	if err != nil {
		return nil, fmt.Errorf("failed to get BCM nodes: %w", err)
	}

	uuidByHostname := make(map[string]string, len(nodesResult.Nodes))
	for _, node := range nodesResult.Nodes {
		if node.Hostname != "" {
			uuidByHostname[strings.ToLower(node.Hostname)] = node.UUID
		}
	}

	result := &getNodeStatusesByHostnameResult{
		Statuses: make(map[string]string, len(args.Hostnames)),
		Errors:   make(map[string]string),
	}
	requestedUUIDs := make([]string, 0, len(args.Hostnames))
	hostnamesByUUID := make(map[string][]string, len(args.Hostnames))
	for _, hostname := range args.Hostnames {
		uuid := uuidByHostname[strings.ToLower(hostname)]
		if uuid == "" {
			result.Errors[hostname] = "node not found in BCM"
			continue
		}
		if _, seen := hostnamesByUUID[uuid]; !seen {
			requestedUUIDs = append(requestedUUIDs, uuid)
		}
		hostnamesByUUID[uuid] = append(hostnamesByUUID[uuid], hostname)
	}

	if len(requestedUUIDs) == 0 {
		return result, nil
	}

	statusListResult, err := bcma.getNodeStatusList(ctx, getNodeStatusListArgs{NodeUUIDs: requestedUUIDs})
	if err != nil {
		return nil, fmt.Errorf("failed to get BCM node statuses: %w", err)
	}

	statusByUUID := nodeStatusesByUUID(*statusListResult.NodeStatusList)
	for _, uuid := range requestedUUIDs {
		status, ok := statusByUUID[uuid]
		for _, hostname := range hostnamesByUUID[uuid] {
			if !ok {
				result.Errors[hostname] = "BCM status missing from batch response"
				continue
			}
			result.Statuses[hostname] = status
		}
	}

	return result, nil
}

type (
	waitForNodeStatusArgs struct {
		NodeUUID string
		Status   string
	}
	waitForNodeStatusResult struct {
		NodeStatus *GuiNodeStatus
	}
)

// waitForNodeStatus checks node status
func (bcma *bcmActivities) waitForNodeStatus(ctx context.Context, args waitForNodeStatusArgs) (*waitForNodeStatusResult, error) {
	var l Logger
	if bcma.logger == nil {
		l = activity.GetLogger(ctx)
		l = log.With(l, "Node", args.NodeUUID, "DesiredStatus", args.Status)
	} else {
		l = bcma.logger
	}

	l.Info("Getting node status...")
	nodeUUIDs := []string{args.NodeUUID}
	nodeStatuses, err := bcma.invokeGetNodeStatusRPC(ctx, nodeUUIDs)
	if err != nil {
		l.Error("Error returned when attempting to get the node status")
		return nil, err
	}

	if len(nodeStatuses) == 0 {
		l.Error("No statuses returned from getNodeStatusRPC")
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("no statuses returned from getNodeStatusRPC for node %s", args.NodeUUID),
			errorBcmResponse,
			nil,
		)
	}

	ns := nodeStatuses[0]
	if ns.Status.Status != args.Status {
		l.Info(fmt.Sprintf("node not yet in desired status: %s", args.Status), "CurrentStatus", ns.Status)
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("node %s not yet in desired status: %s", args.NodeUUID, args.Status),
			"BCMNodeStatus",
			nil,
		)
	}

	l.Info("Node is in desired status", "CurrentStatus", ns.Status.Status)
	return &waitForNodeStatusResult{NodeStatus: &ns}, nil
}

type (
	waitForNodeStatusChangedArgs struct {
		NodeUUID       string
		OriginalStatus string
	}
	waitForNodeStatusChangedResult struct {
		NodeStatus *GuiNodeStatus
	}
)

// waitForNodeStatusChanged checks if node status has changed from the original status
func (bcma *bcmActivities) waitForNodeStatusChanged(ctx context.Context, args waitForNodeStatusChangedArgs) (*waitForNodeStatusChangedResult, error) {
	var l Logger
	if bcma.logger == nil {
		l = activity.GetLogger(ctx)
		l = log.With(l, "Node", args.NodeUUID, "OriginalStatus", args.OriginalStatus)
	} else {
		l = bcma.logger
	}

	l.Info("Checking if node status has changed from original status...")
	nodeUUIDs := []string{args.NodeUUID}
	nodeStatuses, err := bcma.invokeGetNodeStatusRPC(ctx, nodeUUIDs)
	if err != nil {
		l.Error("Error returned when attempting to get the node status")
		return nil, err
	}

	if len(nodeStatuses) == 0 {
		l.Error("No statuses returned from getNodeStatusRPC")
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("no statuses returned from getNodeStatusRPC for node %s", args.NodeUUID),
			errorBcmResponse,
			nil,
		)
	}

	ns := nodeStatuses[0]
	if ns.Status.Status == args.OriginalStatus {
		l.Info("Node status has not changed yet", "CurrentStatus", ns.Status.Status)
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("node %s status has not changed from: %s", args.NodeUUID, args.OriginalStatus),
			"BCMNodeStatus",
			nil,
		)
	}

	l.Info("Node status has changed", "OriginalStatus", args.OriginalStatus, "CurrentStatus", ns.Status.Status)
	return &waitForNodeStatusChangedResult{NodeStatus: &ns}, nil
}

type (
	getOciCloudNodeArgs struct {
		Node string
	}
	getOciCloudNodeResult struct {
		Node *OCICloudNode
	}
)

func (bcma *bcmActivities) getOciCloudNode(ctx context.Context, args getOciCloudNodeArgs) (*getOciCloudNodeResult, error) {
	var l Logger
	if bcma.logger == nil {
		l = activity.GetLogger(ctx)
	} else {
		l = bcma.logger
	}

	if args.Node == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"node is required",
			errorInvalidArgument,
			nil,
		)
	}

	// Get the cloud node info
	l.Info(fmt.Sprintf("Getting node info for node %q", args.Node))
	cn, err := bcma.invokeGetCloudNodeRPC(ctx, args.Node)
	if err != nil {
		return nil, fmt.Errorf("failed to get cloud node info: %v", err)
	}

	return &getOciCloudNodeResult{Node: cn}, nil
}

type (
	getNodeForCloudComputeInstanceArgs struct {
		InstanceID string
	}
	getNodeForCloudComputeInstanceResult struct {
		Node *Node
	}
)

func (bcma *bcmActivities) getNodeForCloudComputeInstance(ctx context.Context, args getNodeForCloudComputeInstanceArgs) (*getNodeForCloudComputeInstanceResult, error) {
	if args.InstanceID == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"instanceID is required",
			errorInvalidArgument,
			nil,
		)
	}

	nodes, err := bcma.invokeGetComputeNodesRPC(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get compute nodes: %w", err)
	}

	for _, node := range nodes {
		if node.CloudSettings.InstanceID == args.InstanceID {
			return &getNodeForCloudComputeInstanceResult{Node: &node.Node}, nil
		}
	}

	return nil, temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("no node found for instanceID: %s", args.InstanceID),
		errorBcmResponse,
		nil,
	)
}

type (
	getOciGpuMemoryClusterArgs struct {
		Provider         string
		GpuMemoryCluster string
	}
	getOciGpuMemoryClusterResult struct {
		Cluster *OCIGPUMemoryCluster
	}
)

func (bcma *bcmActivities) getOciGpuMemoryCluster(ctx context.Context, args getOciGpuMemoryClusterArgs) (*getOciGpuMemoryClusterResult, error) {
	var l Logger
	if bcma.logger == nil {
		l = activity.GetLogger(ctx)
	} else {
		l = bcma.logger
	}

	if args.Provider == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"provider is required",
			errorInvalidArgument,
			nil,
		)
	}
	if args.GpuMemoryCluster == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"gpuMemoryCluster is required",
			errorInvalidArgument,
			nil,
		)
	}

	// fetch the GPU memory cluster info
	l.Info(fmt.Sprintf("Getting GPU memory cluster info for provider %q and gpuMemoryCluster %q",
		args.Provider,
		args.GpuMemoryCluster))
	gmc, err := bcma.invokeGetOciGpuMemoryClusterRPC(ctx, args.Provider, args.GpuMemoryCluster)
	if err != nil {
		return nil, fmt.Errorf("failed to get GPU memory cluster info: %v", err)
	}

	return &getOciGpuMemoryClusterResult{Cluster: gmc}, nil
}

type (
	getCategoriesArgs   struct{}
	getCategoriesResult struct {
		Categories []Category
	}
)

func (bcma *bcmActivities) getCategories(ctx context.Context, _ getCategoriesArgs) (*getCategoriesResult, error) {
	var l Logger
	if bcma.logger == nil {
		l = activity.GetLogger(ctx)
	} else {
		l = bcma.logger
	}

	l.Info("Getting categories...")
	categories, err := bcma.invokeGetCategoriesRPC(ctx)
	if err != nil {
		l.Error("Error returned when attempting to call getCategories RPC")
		return nil, err
	}
	return &getCategoriesResult{Categories: categories}, nil
}

// invokeGetCategoriesRPC calls CMDevice.getCategories and returns the list of categories.
func (bcma *bcmActivities) invokeGetCategoriesRPC(ctx context.Context) ([]Category, error) {
	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServiceGetCategoriesCall, []interface{}{})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, temporal.NewApplicationError(
			"could not read getCategories RPC response body",
			errorBcmResponse,
			err,
		)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("getCategories RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var categories []Category
	if err = json.NewDecoder(bytes.NewReader(bodyBytes)).Decode(&categories); err != nil {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not decode getCategories RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	return categories, nil
}

// invokeGetNodeRPC is a helper that contains the logic to call CMDevice.getNode
func (bcma *bcmActivities) invokeGetNodeRPC(ctx context.Context, node string) (*Node, error) {
	argsSlice := []interface{}{node}

	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServiceGetNodeCall, argsSlice)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				fmt.Sprintf("getNode RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		return nil, temporal.NewApplicationError(
			fmt.Sprintf("getNode RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var n Node
	if err = json.NewDecoder(resp.Body).Decode(&n); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				"failed to read getNode RPC response",
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("failed to decode getNode RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	return &n, nil
}

// invokeGetNodeWithCloudSettingsRPC is a helper that contains the logic to call CMDevice.getNode
// and decode the response as NodeWithCloudSettings
func (bcma *bcmActivities) invokeGetNodeWithCloudSettingsRPC(ctx context.Context, node string) (*NodeWithCloudSettings, error) {
	argsSlice := []interface{}{node}

	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServiceGetNodeCall, argsSlice)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				fmt.Sprintf("getNodeWithCloudSettings RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		return nil, temporal.NewApplicationError(
			fmt.Sprintf("getNodeWithCloudSettings RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var n NodeWithCloudSettings
	if err = json.NewDecoder(resp.Body).Decode(&n); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				"failed to read getNodeWithCloudSettings RPC response",
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("failed to decode getNodeWithCloudSettings RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	return &n, nil
}

// invokeGetNodesRPC is a helper that contains the logic to call CMDevice.getNodes
func (bcma *bcmActivities) invokeGetNodesRPC(ctx context.Context) (*[]Node, error) {
	argsSlice := []interface{}{}
	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServiceGetNodesCall, argsSlice)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				fmt.Sprintf("getNodes RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("getNodes RPC call failed with status code: %d, response body: %s", resp.StatusCode, string(bodyBytes)),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var resNodes []Node
	if err = json.NewDecoder(resp.Body).Decode(&resNodes); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				"could not read getNodes RPC response body",
				errorBcmResponse,
				err2,
			)
		}
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("could not decode getNodes RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}
	return &resNodes, nil
}

// invokeGetSysInfoCollectorsRPC is a helper that contains the logic to call CMDevice.getSysInfoCollectors
func (bcma *bcmActivities) invokeGetSysInfoCollectorsRPC(ctx context.Context, nodeUUIDS []string) ([]SysInfoCollector, error) {
	argsSlice := []interface{}{
		nodeUUIDS,
	}
	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServiceGetSysInfoCollectorsCall, argsSlice)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var sysInfoCollectors []SysInfoCollector
	if err = json.NewDecoder(resp.Body).Decode(&sysInfoCollectors); err != nil {
		bodyBytes, errDecode := io.ReadAll(resp.Body)
		if errDecode != nil {
			return nil, temporal.NewApplicationError(
				"could not read getSysInfoCollectors RPC response body",
				errorBcmResponse,
				errDecode,
			)
		}
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not decode getSysInfoCollectors RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	return sysInfoCollectors, nil
}

// invokeGetNodeStatusRPC is a helper that contains the logic to call CMGui.getNodeStatus
func (bcma *bcmActivities) invokeGetNodeStatusRPC(ctx context.Context, nodeUUIDs []string) ([]GuiNodeStatus, error) {
	argsSlice := []interface{}{
		nodeUUIDs,
	}

	resp, err := bcma.invokeRPC(ctx, BcmGuiService, BcmGuiServiceGetNodeStatusCall, argsSlice)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				fmt.Sprintf("getNodeStatus RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		return nil, temporal.NewApplicationError(
			fmt.Sprintf("getNodeStatus RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var statuses []GuiNodeStatus
	if err = json.NewDecoder(resp.Body).Decode(&statuses); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				"could not read getNodeStatus RPC response body",
				errorBcmResponse,
				err2,
			)
		}

		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not decode getNodeStatus RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	return statuses, nil
}

// invokePRebootRPC is a helper that contains the logic to call CMDevice.preboot, with the twiddly JSON formatting required.
// It returns true iff all nodes scheduled to reboot reported successfully scheduling the reboot.  Whether or not the nodes
// come back are out of scope.
func (bcma *bcmActivities) invokePRebootRPC(ctx context.Context, logger Logger, nodeUUIDs []string) (bool, error) {
	argsSlice := []interface{}{
		false,     // run_pre_halt_operations
		0,         // pre_halt_operation_timeout
		nodeUUIDs, // pnodes
	}

	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServicePrebootCall, argsSlice)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return false, temporal.NewApplicationError(
				fmt.Sprintf("preboot RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		// An explicitly-determined BadRequest is not likely retryable.
		if resp.StatusCode == http.StatusBadRequest {
			return false, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("preboot RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("error response body contents: %s", string(bodyBytes)),
			)
		} else {
			return false, temporal.NewApplicationError(
				fmt.Sprintf("preboot RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("error response body contents: %s", string(bodyBytes)),
			)
		}
	}

	var response PRebootResponse
	if err = json.NewDecoder(resp.Body).Decode(&response); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return false, temporal.NewApplicationError(
				"could not read preboot RPC response body",
				errorBcmResponse,
				err2,
			)
		}

		return false, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not decode preboot RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	if response.Success == nil {
		logger.Error("received nil success result values from preboot API")
		return false, nil
	} else if len(response.Success) != len(nodeUUIDs) {
		logger.Error("received fewer success result values than the number of nodes we requested to preboot", "nodes", nodeUUIDs, "success", response.Success)
		return false, nil
	}

	all_succeeded := true
	for i, value := range response.Success {
		if !value {
			logger.Error("preboot operation failed for node", "node", nodeUUIDs[i], "success", value, "operation", response.Operations[i])
			all_succeeded = false
		}
	}
	return all_succeeded, nil
}

// invokeTerminateRPC is a helper that contains the logic to call CMCloud.terminate(), with the twiddly JSON formatting required.
// It currently does not return false, but may in the future in the event that a valid BCM response definitively means that
// the terminate request on the node is presently impossible and cannot succeed through retries.
func (bcma *bcmActivities) invokeTerminateRPC(ctx context.Context, logger Logger, nodeUUIDs []string) (bool, error) {
	resp, err := bcma.invokeRPC(ctx, BcmCloudService, BcmCloudServiceTerminateCall, []interface{}{nodeUUIDs})
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return false, temporal.NewApplicationError(
				fmt.Sprintf("terminate RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		// An explicitly-determined BadRequest is not likely retryable.
		if resp.StatusCode == http.StatusBadRequest {
			return false, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("terminate RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("error response body contents: %s", string(bodyBytes)),
			)
		} else {
			return false, temporal.NewApplicationError(
				fmt.Sprintf("terminate RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("error response body contents: %s", string(bodyBytes)),
			)
		}
	}

	var statuses []string
	if err = json.NewDecoder(resp.Body).Decode(&statuses); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return false, temporal.NewApplicationError(
				"could not read terminate RPC response body",
				errorBcmResponse,
				err2,
			)
		}

		return false, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not decode terminate RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	// TODO: we are currently getting an empty slice. Check with the BCM team if this is expected.
	logger.Info(fmt.Sprintf("terminate RPC call returned statuses: %v", statuses))

	// We don't currently check the returned statuses, presuming that a successful call triggered the termination.
	return true, nil
}

func (bcma *bcmActivities) invokeCloseRPC(ctx context.Context, nodeUUID, userMessage string, updateMessage bool) (bool, error) {
	resp, err := bcma.invokeRPC(
		ctx,
		BcmStatusService,
		BcmStatusServiceCloseCall,
		[]interface{}{[]string{nodeUUID}, userMessage, updateMessage},
	)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return false, temporal.NewApplicationError(
				fmt.Sprintf("close RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", readErr),
			)
		}

		responseErr := fmt.Errorf("error response body contents: %s", string(bodyBytes))
		if resp.StatusCode >= http.StatusBadRequest && resp.StatusCode < http.StatusInternalServerError {
			return false, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("close RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				responseErr,
			)
		}
		return false, temporal.NewApplicationError(
			fmt.Sprintf("close RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			responseErr,
		)
	}

	var success []bool
	if err := json.NewDecoder(resp.Body).Decode(&success); err != nil {
		return false, temporal.NewNonRetryableApplicationError(
			"could not decode close RPC response",
			errorBcmResponse,
			err,
		)
	}
	if len(success) != 1 {
		return false, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("close RPC returned %d success values for one device", len(success)),
			errorBcmResponse,
			nil,
		)
	}

	return success[0], nil
}

// invokeRemoveDeviceRPC calls CMDevice.removeDevice to permanently remove a device from BCM.
func (bcma *bcmActivities) invokeRemoveDeviceRPC(ctx context.Context, nodeUUID string) (bool, error) {
	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServiceRemoveDeviceCall, []interface{}{nodeUUID, 0})
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return false, temporal.NewApplicationError(
				fmt.Sprintf("removeDevice RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		// Client errors are not retryable
		if resp.StatusCode >= http.StatusBadRequest && resp.StatusCode < http.StatusInternalServerError {
			return false, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("removeDevice RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("error response body contents: %s", string(bodyBytes)),
			)
		}

		return false, temporal.NewApplicationError(
			fmt.Sprintf("removeDevice RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var response RemoveDeviceResponse
	if err = json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return false, temporal.NewApplicationError(
			"could not read removeDevice RPC response body",
			errorBcmResponse,
			err,
		)
	}

	return response.Success, nil
}

// invokePowerOperationRPC() is a helper that contains the logic to call CMDevice.poweroperation(), with the twiddly JSON formatting required.
// It currently does not return false, but may in the future in the event that a valid BCM response definitively means that
// the power request on the node is presently impossible and cannot succeed through retries.
func (bcma *bcmActivities) invokePowerOperationRPC(ctx context.Context, nodeUUID string, powerOperationArg string) (bool, error) {
	sessionID := uuid.New().String()
	powerOperation := PowerOperation{
		BaseType:    "PowerOperation",
		Devices:     []string{nodeUUID},
		PDUs:        []string{},
		PDUPorts:    []string{},
		Shelves:     []string{},
		ShelfPSUs:   []string{},
		DeviceDelay: []uint64{},
		Operation:   powerOperationArg,
		SessionUUID: sessionID,
	}

	argsSlice := []interface{}{
		powerOperation,
	}

	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServicePowerOperationCall, argsSlice)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var bodyBytes []byte
		bodyBytes, err = io.ReadAll(resp.Body)
		if err != nil {
			if resp.StatusCode == http.StatusBadRequest {
				return false, temporal.NewNonRetryableApplicationError(
					fmt.Sprintf("poweroperation RPC call failed with status code: %d", resp.StatusCode),
					errorBcmResponse,
					fmt.Errorf("failed to read response body: %w", err),
				)
			}

			return false, temporal.NewApplicationError(
				fmt.Sprintf("poweroperation RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err),
			)
		}

		if resp.StatusCode == http.StatusBadRequest {
			return false, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("poweroperation RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("error response body contents: %s", string(bodyBytes)),
			)
		}

		return false, temporal.NewApplicationError(
			fmt.Sprintf("poweroperation RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var response PowerOperationResponse
	if err = json.NewDecoder(resp.Body).Decode(&response); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return false, temporal.NewApplicationError(
				"could not read poweroperation RPC response body",
				errorBcmResponse,
				err2,
			)
		}

		return false, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not decode poweroperation RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	// The API returns information we can use to query the status of the power operation, but we don't currently use that.
	if response.Count != 1 {
		return false, fmt.Errorf("poweroperation RPC call returned count %d, expected 1", response.Count)
	}
	return true, nil
}

// invokePPowerOperationRPC() is a helper that contains the logic to call CMDevice.ppoweroperation(), with the twiddly JSON formatting required.
// It currently does not return false, but may in the future in the event that a valid BCM response definitively means that
// the power request on the node is presently impossible and cannot succeed through retries.
func (bcma *bcmActivities) invokePPowerOperationRPC(ctx context.Context, nodeUUIDs []string, powerOperationArg string) (bool, error) {
	powerOperation := map[string]string{
		"baseType":  "PowerOperation",
		"operation": powerOperationArg,
	}

	argsSlice := []interface{}{
		powerOperation,
		nodeUUIDs,
	}

	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServicePpoweroperationCall, argsSlice)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return false, temporal.NewApplicationError(
				fmt.Sprintf("ppoweroperation RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		return false, temporal.NewApplicationError(
			fmt.Sprintf("ppoweroperation RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var response PPowerOperationResponse
	if err = json.NewDecoder(resp.Body).Decode(&response); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return false, temporal.NewApplicationError(
				"could not read ppoweroperation RPC response body",
				errorBcmResponse,
				err2,
			)
		}

		return false, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not decode ppoweroperation RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	// The API returns information we can use to query the status of the power operation, but we don't currently use that.
	return true, nil
}

// invokeGetCloudNodeRPC is a helper that contains the logic to call CMDevice.getCloudNode
func (bcma *bcmActivities) invokeGetCloudNodeRPC(ctx context.Context, node string) (*OCICloudNode, error) {
	s := []interface{}{
		node,
	}

	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServiceGetCloudNodeCall, s)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				fmt.Sprintf("getCloudNode RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		return nil, temporal.NewApplicationError(
			fmt.Sprintf("getCloudNode RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var cn OCICloudNode
	if err = json.NewDecoder(resp.Body).Decode(&cn); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				"could not read getCloudNode RPC response body",
				errorBcmResponse,
				err2,
			)
		}

		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not decode getCloudNode RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	return &cn, nil
}

func (bcma *bcmActivities) invokeGetComputeNodesRPC(ctx context.Context) ([]OCICloudNode, error) {
	resp, err := bcma.invokeRPC(ctx, BcmDeviceService, BcmDeviceServiceGetComputeNodesCall, []interface{}{})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("got response code %d: %s", resp.StatusCode, string(body))
	}

	nodes := make([]OCICloudNode, 0)
	if err = json.NewDecoder(resp.Body).Decode(&nodes); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return nodes, nil
}

// invokeGetOciGpuMemoryClusterRPC is a helper that contains the logic to call CMCloud.getOCIGPUMemoryCluster
func (bcma *bcmActivities) invokeGetOciGpuMemoryClusterRPC(ctx context.Context, provider, gpuMemoryCluster string) (*OCIGPUMemoryCluster, error) {
	s2 := []interface{}{
		provider,
		gpuMemoryCluster,
	}

	resp, err := bcma.invokeRPC(ctx, BcmCloudService, BcmCloudServiceGetOCIGpuMemoryClusterCall, s2)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				fmt.Sprintf("getOCIGpuMemoryCluster RPC call failed with status code: %d", resp.StatusCode),
				errorBcmResponse,
				fmt.Errorf("failed to read response body: %w", err2),
			)
		}

		return nil, temporal.NewApplicationError(
			fmt.Sprintf("getOCIGpuMemoryCluster RPC call failed with status code: %d", resp.StatusCode),
			errorBcmResponse,
			fmt.Errorf("error response body contents: %s", string(bodyBytes)),
		)
	}

	var gmc OCIGPUMemoryCluster
	if err = json.NewDecoder(resp.Body).Decode(&gmc); err != nil {
		bodyBytes, err2 := io.ReadAll(resp.Body)
		if err2 != nil {
			return nil, temporal.NewApplicationError(
				"could not read getOCIGpuMemoryCluster RPC response body",
				errorBcmResponse,
				err2,
			)
		}

		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not decode getOCIGpuMemoryCluster RPC response. Error response body contents: %s", string(bodyBytes)),
			errorBcmResponse,
			err,
		)
	}

	return &gmc, nil
}

type (
	isAvailableArgs struct {
		Service string
	}
	availableResult struct {
		Available bool
	}
	getServerStatusArgs struct {
		// No arguments needed for getServerStatus
	}
	getServerStatusResult struct {
		CMDaemonStatus
	}
)

// isAvailable checks if a BCM service is available and responsive.
// This activity throws retryable errors when BCM is unavailable, allowing Temporal
// to automatically retry with exponential backoff.
func (bcma *bcmActivities) isAvailable(ctx context.Context, args isAvailableArgs) (*availableResult, error) {
	var l Logger
	if bcma.logger == nil {
		l = activity.GetLogger(ctx)
	} else {
		l = bcma.logger
	}

	if args.Service == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"service name is required",
			errorInvalidArgument,
			fmt.Errorf("service cannot be empty"),
		)
	}

	resp, err := bcma.invokeRPC(ctx, args.Service, "available", []interface{}{})
	if err != nil {
		// RPC call failed - this is retryable as it might be a transient network issue
		l.Warn("BCM RPC call failed", "service", args.Service, "error", err)
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("BCM RPC call failed for service %s", args.Service),
			"bcm_rpc_failed",
			err,
		)
	}
	defer resp.Body.Close()

	// Read the response body
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		l.Warn("Failed to read BCM response body", "service", args.Service, "error", err)
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("Failed to read BCM response body for service %s", args.Service),
			errorHttpResponseRead,
			err,
		)
	}

	if resp.StatusCode != http.StatusOK {
		// Non-200 status code - BCM service might be temporarily unavailable
		l.Warn("BCM service returned non-200 status",
			"service", args.Service,
			"status_code", resp.StatusCode,
			"body", string(bodyBytes))
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("BCM service %s returned status code %d", args.Service, resp.StatusCode),
			"bcm_service_unavailable",
			fmt.Errorf("response body: %s", string(bodyBytes)),
		)
	}

	// Decode as a boolean (BCM returns just true/false)
	var good bool
	if err := json.Unmarshal(bodyBytes, &good); err != nil {
		// JSON decode error - this could be a transient issue or malformed response
		l.Warn("Failed to decode BCM response", "service", args.Service, "error", err, "body", string(bodyBytes))
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("Failed to decode BCM response for service %s", args.Service),
			"bcm_decode_error",
			err,
		)
	}

	if !good {
		// BCM explicitly reported as not available - return false, not an error
		l.Info("BCM service reported as not available", "service", args.Service)
		return &availableResult{Available: false}, nil
	}

	// BCM is available and healthy
	l.Info("BCM service is available", "service", args.Service)
	return &availableResult{Available: true}, nil
}

// getServerStatus retrieves the status of the BCM daemon server.
// This activity calls the cmmain.getServerStatus RPC endpoint to get information about
// the BCM server health, version, uptime, and running state.
func (bcma *bcmActivities) getServerStatus(ctx context.Context, args getServerStatusArgs) (*getServerStatusResult, error) {
	var l Logger
	if bcma.logger == nil {
		l = activity.GetLogger(ctx)
	} else {
		l = bcma.logger
	}

	resp, err := bcma.invokeRPC(ctx, BcmMainService, BcmMainServiceGetServerStatusCall, []interface{}{})
	if err != nil {
		l.Warn("BCM getServerStatus RPC call failed", "error", err)
		return nil, temporal.NewApplicationError(
			"BCM getServerStatus RPC call failed",
			"bcm_rpc_failed",
			err,
		)
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		l.Warn("BCM getServerStatus failed to read response body", "error", readErr)
		return nil, temporal.NewApplicationError(
			"BCM getServerStatus failed to read response body",
			"bcm_read_body_error",
			readErr,
		)
	}

	if resp.StatusCode != http.StatusOK {
		l.Warn("BCM getServerStatus returned non-200 status",
			"status_code", resp.StatusCode,
			"body", string(bodyBytes))
		return nil, temporal.NewApplicationError(
			fmt.Sprintf("BCM getServerStatus returned status code %d", resp.StatusCode),
			"bcm_service_unavailable",
			fmt.Errorf("response body: %s", string(bodyBytes)),
		)
	}

	var result getServerStatusResult
	if err := json.Unmarshal(bodyBytes, &result); err != nil {
		l.Warn("Failed to decode BCM getServerStatus response", "error", err, "body", string(bodyBytes))
		return nil, temporal.NewApplicationError(
			"Failed to decode BCM getServerStatus response",
			"bcm_decode_error",
			err,
		)
	}

	return &result, nil
}

// invokeRPC is a helper that calls BCM RPCs and returns the response.
func (bcma *bcmActivities) invokeRPC(ctx context.Context, serviceName string, rpcName string, args []interface{}) (*http.Response, error) {
	reqMap := map[string]interface{}{
		"service": serviceName,
		"call":    rpcName,
		"args":    args,
	}

	jsonValue, err := json.Marshal(reqMap)
	if err != nil {
		return nil, temporal.NewApplicationError(
			"failed to marshal request",
			errorHttpRequestBodyMarshal,
			err,
		)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bcma.baseURL+"/json", bytes.NewBuffer(jsonValue))
	if err != nil {
		return nil, temporal.NewApplicationError(
			"failed to create HTTP request",
			errorHttpRequestCreate,
			err,
		)
	}
	req.Header.Set("Content-Type", "application/json")

	httpClient, err := bcma.client(ctx)
	if err != nil {
		return nil, bcmHTTPClientCreateApplicationError(err)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		bcma.closeCachedClient(httpClient)
		return nil, temporal.NewApplicationError(
			"failed to send HTTP request",
			errorHttpRequestSend,
			err,
		)
	}

	return resp, nil
}
