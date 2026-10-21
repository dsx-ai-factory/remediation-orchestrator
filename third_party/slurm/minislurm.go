// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// These variables will be set by x_defs during build
var (
	minislurmOciTarball string
	minislurmOciDigest  string
)

// imageLoadMutex serializes Docker image loading operations to prevent concurrent load conflicts
var imageLoadMutex sync.Mutex

// getDefaultImageDigest returns the digest of the OCI image
func getDefaultImageDigest() (string, error) {
	if minislurmOciDigest == "" {
		return "", fmt.Errorf("no embedded OCI digest available")
	}

	digestPath, err := runfiles.Rlocation(minislurmOciDigest)
	if err != nil {
		return "", fmt.Errorf("failed to resolve digest path: %v", err)
	}

	digestContent, err := os.ReadFile(digestPath)
	if err != nil {
		return "", fmt.Errorf("failed to read digest file: %v", err)
	}

	return strings.TrimSpace(string(digestContent)), nil
}

// loadOCIImage loads the embedded OCI tarball into Docker
func loadOCIImage(ctx context.Context, dockerClient *client.Client) (string, error) {
	if minislurmOciTarball == "" {
		return "", fmt.Errorf("no embedded OCI tarball available")
	}

	tarballPath, err := runfiles.Rlocation(minislurmOciTarball)
	if err != nil {
		return "", fmt.Errorf("failed to resolve tarball path: %v", err)
	}

	tarFile, err := os.Open(tarballPath)
	if err != nil {
		return "", fmt.Errorf("failed to open tarball: %v", err)
	}
	defer tarFile.Close()

	log.Printf("[loadOCIImage] calling ImageLoad for tarball: %s", tarballPath)
	loadResp, err := dockerClient.ImageLoad(ctx, tarFile)
	if err != nil {
		return "", fmt.Errorf("failed to load image: %v", err)
	}
	defer loadResp.Close()

	respBody, err := io.ReadAll(loadResp)
	if err != nil {
		return "", fmt.Errorf("failed to read load response: %v", err)
	}

	log.Printf("[loadOCIImage] ImageLoad response (%d bytes): %q", len(respBody), string(respBody))

	// Docker returns JSON lines with load progress
	// Look for lines containing "stream" with "Loaded image:" prefix
	loadedImage := ""
	for _, line := range strings.Split(string(respBody), "\n") {
		if line == "" {
			continue
		}

		var resp struct {
			Stream string `json:"stream"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			continue
		}

		if strings.HasPrefix(resp.Stream, "Loaded image:") {
			loadedImage = strings.TrimSpace(strings.TrimPrefix(resp.Stream, "Loaded image:"))
			break
		} else {
			log.Printf("[loadOCIImage] no 'Loaded image:' in response, falling back to digest lookup, response: %q", resp.Stream)
		}
	}

	if loadedImage == "" {
		log.Printf("[loadOCIImage] no 'Loaded image:' in response, falling back to digest lookup")
		digest, err := getDefaultImageDigest()
		if err != nil {
			return "", fmt.Errorf("failed to determine loaded image name and couldn't get digest: %v", err)
		}
		log.Printf("[loadOCIImage] looking for digest: %s", digest)

		imageList, err := dockerClient.ImageList(ctx, client.ImageListOptions{})
		if err != nil {
			return "", fmt.Errorf("failed to list images: %v", err)
		}
		images := imageList.Items
		log.Printf("[loadOCIImage] ImageList returned %d images", len(images))

		for _, img := range images {
			for _, repoDigest := range img.RepoDigests {
				if strings.Contains(repoDigest, digest) {
					log.Printf("[loadOCIImage] found matching digest, RepoTags=%v", img.RepoTags)
					if len(img.RepoTags) > 0 {
						loadedImage = img.RepoTags[0]
						break
					}
				}
			}
			if loadedImage != "" {
				break
			}
		}

		if loadedImage == "" {
			return "", fmt.Errorf("failed to determine loaded image name (digest=%s, checked %d images)", digest, len(images))
		}
	}

	return loadedImage, nil
}

// ensureImage ensures the image is available, either by using existing or loading embedded
func ensureImage(ctx context.Context, dockerClient *client.Client, requestedImage string) (string, error) {
	if err := ValidateImage(requestedImage); err != nil {
		return "", err
	}
	// Serialize image loading to prevent concurrent load conflicts in parallel tests.
	lockStarted := time.Now()
	log.Printf("MiniSlurm image %q: waiting for image load lock", requestedImage)
	imageLoadMutex.Lock()
	log.Printf("MiniSlurm image %q: acquired image load lock after %s", requestedImage, time.Since(lockStarted))
	defer imageLoadMutex.Unlock()

	// If a specific image is requested, try to use it
	if requestedImage != "" && requestedImage != "default" {
		_, err := dockerClient.ImageInspect(ctx, requestedImage)
		if err == nil {
			return requestedImage, nil
		}
		if !cerrdefs.IsNotFound(err) {
			return "", fmt.Errorf("failed to inspect image %s: %v", requestedImage, err)
		}
		return "", fmt.Errorf("requested image %s not found", requestedImage)
	}

	digest, err := getDefaultImageDigest()
	if err != nil {
		log.Printf("Loading embedded OCI image...")
		loadedImage, loadErr := loadOCIImage(ctx, dockerClient)
		if loadErr != nil {
			return "", fmt.Errorf("failed to load embedded image: %v", loadErr)
		}
		log.Printf("Successfully loaded image: %s", loadedImage)
		return loadedImage, nil
	}

	imageList, err := dockerClient.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to list images: %v", err)
	}
	images := imageList.Items

	for _, img := range images {
		for _, repoDigest := range img.RepoDigests {
			if strings.Contains(repoDigest, digest) {
				if len(img.RepoTags) > 0 {
					log.Printf("Using existing image with matching digest: %s", img.RepoTags[0])
					return img.RepoTags[0], nil
				}
			}
		}

		if strings.HasPrefix(digest, "sha256:") && img.ID == digest {
			if len(img.RepoTags) > 0 {
				log.Printf("Using existing image with matching digest: %s", img.RepoTags[0])
				return img.RepoTags[0], nil
			}
		}
	}

	log.Printf("Loading OCI image...")
	loadedImage, err := loadOCIImage(ctx, dockerClient)
	if err != nil {
		return "", fmt.Errorf("failed to load image: %v", err)
	}

	log.Printf("Successfully loaded image: %s", loadedImage)
	return loadedImage, nil
}

// ValidateImage rejects an implicit image when the launcher was built without
// an embedded image. Explicit images must already exist in the Docker daemon.
func ValidateImage(image string) error {
	if (image == "" || image == "default") && minislurmOciTarball == "" {
		return fmt.Errorf("no embedded image: build the development image and pass -image=minislurm:local")
	}
	return nil
}

// MiniSlurm represents a minimal Slurm cluster running in Docker containers
type MiniSlurm struct {
	Name         string
	Workers      int
	HostSSHPort  int
	HostHTTPPort int
	Network      string
	Image        string
	Privileged   bool
	// LoopbackOnly limits published ports to the local machine. The CLI enables
	// this; library callers retain their existing Docker networking behavior.
	LoopbackOnly bool
	// Volumes are Docker-style specs (host:container or host:container:ro) applied to all nodes.
	Volumes      []string
	events       []string
	uniqueSuffix string
	containerIDs []string
	dockerClient *client.Client
	mu           sync.Mutex
	started      bool
	ctx          context.Context
	cancel       context.CancelFunc
}

// recordEventLocked requires the caller to hold ms.mu.
func (ms *MiniSlurm) recordEventLocked(event string) {
	ms.events = append(ms.events, event)
}

func (ms *MiniSlurm) recordEvent(event string) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	ms.events = append(ms.events, event)
}

func (ms *MiniSlurm) Events() []string {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.events
}

// generateUniqueSuffix generates a unique suffix for test isolation
// https://bazel.build/reference/test-encyclopedia#initial-conditions
func generateUniqueSuffix() string {
	// Use Bazel test environment variables if available
	testTarget := os.Getenv("TEST_TARGET")
	testShard := os.Getenv("TEST_SHARD_INDEX")
	testTotal := os.Getenv("TEST_TOTAL_SHARDS")

	parts := []string{}

	if testTarget != "" {
		// Convert test target //foo/bar:test to foo-bar-test for docker
		sanitized := strings.ReplaceAll(testTarget, "//", "")
		sanitized = strings.ReplaceAll(sanitized, "/", "-")
		sanitized = strings.ReplaceAll(sanitized, ":", "-")
		parts = append(parts, sanitized)
	}

	if testShard != "" && testTotal != "" {
		parts = append(parts, fmt.Sprintf("shard%s-%s", testShard, testTotal))
	}

	// Add random component for extra safety
	randomBytes := make([]byte, 4)
	rand.Read(randomBytes)
	parts = append(parts, hex.EncodeToString(randomBytes))

	return strings.Join(parts, "-")
}

// NewMiniSlurm creates a new MiniSlurm instance.
// If hostSSHPort is 0, Docker will assign a random available port (recommended for tests).
// The actual assigned port can be retrieved from ms.HostSSHPort after Start() completes.
func NewMiniSlurm(name string, workers int, image string, hostSSHPort int) *MiniSlurm {
	ms := &MiniSlurm{
		Name:         name,
		Workers:      workers,
		HostSSHPort:  hostSSHPort,
		HostHTTPPort: 0, // Will be set to find available port
		Image:        image,
		events:       []string{},
	}

	// Auto-generate unique suffix when running under test
	if os.Getenv("TEST_TMPDIR") != "" {
		ms.uniqueSuffix = generateUniqueSuffix()
		ms.Network = fmt.Sprintf("%s-%s-network", name, ms.uniqueSuffix)
	} else {
		ms.Network = fmt.Sprintf("%s-network", name)
	}

	return ms
}

func (ms *MiniSlurm) logStartupStep(step string) func(error) {
	started := time.Now()
	log.Printf("MiniSlurm %s: %s started", ms.Name, step)
	return func(err error) {
		if err != nil {
			log.Printf("MiniSlurm %s: %s failed after %s: %v", ms.Name, step, time.Since(started), err)
			return
		}
		log.Printf("MiniSlurm %s: %s completed in %s", ms.Name, step, time.Since(started))
	}
}

// Start starts the MiniSlurm cluster
func (ms *MiniSlurm) Start(ctx context.Context) error {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.started {
		return fmt.Errorf("cluster already started")
	}
	ms.recordEventLocked("starting")

	ms.ctx, ms.cancel = context.WithCancel(ctx)

	var err error
	finish := ms.logStartupStep("create Docker client")
	ms.dockerClient, err = client.New(client.FromEnv)
	finish(err)
	if err != nil {
		return fmt.Errorf("failed to create Docker client: %v", err)
	}

	finish = ms.logStartupStep("ensure image")
	imageRef, err := ensureImage(ctx, ms.dockerClient, ms.Image)
	finish(err)
	if err != nil {
		return fmt.Errorf("failed to ensure image: %v", err)
	}
	ms.Image = imageRef

	finish = ms.logStartupStep("create network")
	err = ms.createNetwork()
	finish(err)
	if err != nil {
		return fmt.Errorf("failed to create network: %v", err)
	}
	ms.recordEventLocked("network created")

	finish = ms.logStartupStep("start controller")
	controllerID, err := ms.startController()
	finish(err)
	if err != nil {
		ms.logStartupFailure(ms.controllerName())
		ms.cleanup()
		return fmt.Errorf("failed to start controller: %v", err)
	}
	ms.containerIDs = append(ms.containerIDs, controllerID)
	ms.recordEventLocked("controller started")

	// Wait for controller to be ready before starting workers.
	finish = ms.logStartupStep("wait for controller readiness")
	err = ms.waitForControllerReady(300 * time.Second)
	finish(err)
	if err != nil {
		ms.logStartupFailure(ms.controllerName())
		ms.cleanup()
		return fmt.Errorf("controller failed to become ready: %v", err)
	}
	ms.recordEventLocked("controller ready")

	// Start workers in parallel
	type workerResult struct {
		id  string
		num int
		err error
	}
	workerChan := make(chan workerResult, ms.Workers)

	for i := 1; i <= ms.Workers; i++ {
		go func(num int) {
			finishWorker := ms.logStartupStep(fmt.Sprintf("start worker %d", num))
			workerID, err := ms.startWorker(num)
			finishWorker(err)
			workerChan <- workerResult{id: workerID, num: num, err: err}
		}(i)
	}

	// Collect results
	var workerErr error
	var failedWorker int
	for i := 0; i < ms.Workers; i++ {
		result := <-workerChan
		if result.err != nil {
			if workerErr == nil {
				failedWorker = result.num
				workerErr = fmt.Errorf("failed to start worker %d: %v", result.num, result.err)
			}
			continue
		}
		ms.recordEventLocked(fmt.Sprintf("started %d/%d workers", i+1, ms.Workers))
		ms.containerIDs = append(ms.containerIDs, result.id)
	}
	if workerErr != nil {
		// Drain all results before cleanup closes the shared Docker client.
		ms.logStartupFailure(ms.workerName(failedWorker))
		ms.cleanup()
		return workerErr
	}

	ms.started = true
	ms.recordEventLocked("started")
	return nil
}

// Stop stops the MiniSlurm cluster and cleans up resources
func (ms *MiniSlurm) Stop() {
	ms.mu.Lock()
	defer ms.mu.Unlock()

	log.Printf("Stop() called for cluster %s", ms.Name)

	if ms.cancel != nil {
		ms.cancel()
	}

	log.Printf("Starting cleanup for cluster %s", ms.Name)
	ms.cleanup()
	ms.started = false
	log.Printf("Stop() completed for cluster %s", ms.Name)
}

// IsRunning returns whether the cluster is running
func (ms *MiniSlurm) IsRunning() bool {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.started
}

// StartProxy starts the HTTP proxy server. The listener is opened before
// returning so callers can immediately connect.
func (ms *MiniSlurm) StartProxy() error {
	if !ms.IsRunning() {
		return fmt.Errorf("cluster not started")
	}

	listener, err := net.Listen("tcp", net.JoinHostPort(ms.hostIP().String(), strconv.Itoa(ms.HostHTTPPort)))
	if err != nil {
		return fmt.Errorf("failed to listen for HTTP proxy: %w", err)
	}

	ms.mu.Lock()
	ms.HostHTTPPort = listener.Addr().(*net.TCPAddr).Port
	ms.mu.Unlock()

	go ms.serveHTTPProxy(listener)

	return nil
}

// checkClusterReady requires all workers to be registered and idle, since
// any other state during startup means the cluster isn't usable yet.
func (ms *MiniSlurm) checkClusterReady() (bool, string) {
	output, err := ms.Exec(ms.controllerName(), "sinfo", "-h", "-N", "-o", "%N %T")
	if err != nil {
		return false, fmt.Sprintf("sinfo failed: %v", err)
	}

	return workersReady(output, ms.Workers)
}

func workersReady(output string, workers int) (bool, string) {
	uniqueNodes := make(map[string]string) // node -> state
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		nodeName := fields[0]
		state := strings.ToLower(fields[1])
		uniqueNodes[nodeName] = state
	}

	// slurm.conf may describe more nodes than this fixture started. Only the
	// requested workers must be idle, but every requested worker must exist.
	for i := 1; i <= workers; i++ {
		node := fmt.Sprintf("worker-%d", i)
		state, ok := uniqueNodes[node]
		if !ok {
			return false, fmt.Sprintf("node %s not registered", node)
		}
		if state != "idle" {
			return false, fmt.Sprintf("node %s not idle: %s", node, state)
		}
	}

	return true, fmt.Sprintf("%d nodes idle", workers)
}

func (ms *MiniSlurm) hostIP() netip.Addr {
	if ms.LoopbackOnly {
		return netip.MustParseAddr("127.0.0.1")
	}
	return netip.IPv4Unspecified()
}

// WaitForReady waits for the cluster to be ready with exponential backoff.
func (ms *MiniSlurm) WaitForReady(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	backoff := 1 * time.Second

	for time.Now().Before(deadline) {
		if err := ms.ctx.Err(); err != nil {
			return err
		}
		ready, msg := ms.checkClusterReady()
		if ready {
			ms.recordEvent("cluster ready")
			return nil
		}
		ms.recordEvent(fmt.Sprintf("not ready: %s", msg))

		if time.Now().Add(backoff).After(deadline) {
			break
		}
		select {
		case <-ms.ctx.Done():
			return ms.ctx.Err()
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > 10*time.Second {
			backoff = 10 * time.Second
		}
	}

	return fmt.Errorf("cluster failed to become ready within %v", timeout)
}

// waitForControllerReady waits for just the controller to be ready
func (ms *MiniSlurm) waitForControllerReady(timeout time.Duration) error {
	started := time.Now()
	deadline := started.Add(timeout)
	nextReport := started.Add(30 * time.Second)
	lastObservation := "controller has not been inspected"
	report := func() {
		if time.Now().Before(nextReport) {
			return
		}
		log.Printf("MiniSlurm %s: controller not ready after %s: %s", ms.Name, time.Since(started), lastObservation)
		nextReport = time.Now().Add(30 * time.Second)
	}

	// First, wait for the container to be running.
	running := false
	for time.Now().Before(deadline) {
		if err := ms.ctx.Err(); err != nil {
			return err
		}
		inspect, err := ms.dockerClient.ContainerInspect(ms.ctx, ms.controllerName(), client.ContainerInspectOptions{})
		if err != nil {
			lastObservation = fmt.Sprintf("inspect controller: %v", err)
		} else if inspect.Container.State.Running {
			running = true
			break
		} else {
			state := inspect.Container.State
			lastObservation = fmt.Sprintf("controller status=%s exit=%d error=%q", state.Status, state.ExitCode, state.Error)
		}
		report()
		time.Sleep(100 * time.Millisecond)
	}
	if !running {
		return fmt.Errorf("controller failed to become ready within %v (last observation: %s)", timeout, lastObservation)
	}

	// Wait for munge and slurmctld to be ready.
	// Note: slurmdbd is not checked here because the entrypoint guarantees it
	// starts before slurmctld, and older images may not have slurmdbd at all.
	for time.Now().Before(deadline) {
		if err := ms.ctx.Err(); err != nil {
			return err
		}
		allReady := true
		for _, proc := range []string{"munged", "slurmctld"} {
			execResp, err := ms.dockerClient.ExecCreate(ms.ctx, ms.controllerName(), client.ExecCreateOptions{
				Cmd:          []string{"pgrep", "-x", proc},
				AttachStderr: true,
				AttachStdout: true,
			})
			if err != nil {
				lastObservation = fmt.Sprintf("create process check for %s: %v", proc, err)
				allReady = false
				break
			}
			if _, err = ms.dockerClient.ExecStart(ms.ctx, execResp.ID, client.ExecStartOptions{}); err != nil {
				lastObservation = fmt.Sprintf("start process check for %s: %v", proc, err)
				allReady = false
				break
			}
			inspect, err := ms.dockerClient.ExecInspect(ms.ctx, execResp.ID, client.ExecInspectOptions{})
			if err != nil {
				lastObservation = fmt.Sprintf("inspect process check for %s: %v", proc, err)
				allReady = false
				break
			}
			if inspect.ExitCode != 0 {
				lastObservation = fmt.Sprintf("%s not running (pgrep exit %d)", proc, inspect.ExitCode)
				allReady = false
				break
			}
		}
		if allReady {
			return nil
		}
		report()
		time.Sleep(500 * time.Millisecond)
	}

	return fmt.Errorf("controller failed to become ready within %v (last observation: %s)", timeout, lastObservation)
}

// logStartupFailure captures container evidence before cleanup removes it.
func (ms *MiniSlurm) logStartupFailure(containerName string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	inspect, err := ms.dockerClient.ContainerInspect(ctx, containerName, client.ContainerInspectOptions{})
	if err != nil {
		log.Printf("MiniSlurm %s: inspect %s after startup failure: %v", ms.Name, containerName, err)
		return
	}
	state := inspect.Container.State
	log.Printf("MiniSlurm %s: %s state: status=%s running=%t restarting=%t oomKilled=%t pid=%d exit=%d error=%q started=%s finished=%s",
		ms.Name, containerName, state.Status, state.Running, state.Restarting, state.OOMKilled,
		state.Pid, state.ExitCode, state.Error, state.StartedAt, state.FinishedAt)

	if state.Running {
		var top client.ContainerTopResult
		top, err = ms.dockerClient.ContainerTop(ctx, containerName, client.ContainerTopOptions{
			Arguments: []string{"-eo", "pid,ppid,stat,wchan:24,args"},
		})
		if err != nil {
			log.Printf("MiniSlurm %s: process snapshot for %s failed: %v", ms.Name, containerName, err)
		} else {
			log.Printf("MiniSlurm %s: %s processes: %s", ms.Name, containerName, strings.Join(top.Titles, " | "))
			for i, process := range top.Processes {
				if i >= 30 {
					log.Printf("MiniSlurm %s: %s process snapshot truncated after 30 rows", ms.Name, containerName)
					break
				}
				log.Printf("MiniSlurm %s: %s process: %s", ms.Name, containerName, strings.Join(process, " | "))
			}
		}
	}

	logs, err := ms.dockerClient.ContainerLogs(ctx, containerName, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: "100",
	})
	if err != nil {
		log.Printf("MiniSlurm %s: retrieve %s logs after startup failure: %v", ms.Name, containerName, err)
		return
	}
	defer logs.Close()
	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, logs); err != nil {
		log.Printf("MiniSlurm %s: read %s logs after startup failure: %v", ms.Name, containerName, err)
	}
	log.Printf("MiniSlurm %s: %s last 100 stdout lines:\n%s", ms.Name, containerName, stdout.String())
	log.Printf("MiniSlurm %s: %s last 100 stderr lines:\n%s", ms.Name, containerName, stderr.String())
}

// Exec executes a command in the specified container
func (ms *MiniSlurm) Exec(containerName string, args ...string) (string, error) {
	if !ms.IsRunning() {
		return "", fmt.Errorf("cluster not started")
	}

	execResp, err := ms.dockerClient.ExecCreate(ms.ctx, containerName, client.ExecCreateOptions{
		Cmd:          args,
		AttachStderr: true,
		AttachStdout: true,
		TTY:          false,
	})
	if err != nil {
		return "", fmt.Errorf("failed to create exec: %v", err)
	}

	attachResp, err := ms.dockerClient.ExecAttach(ms.ctx, execResp.ID, client.ExecAttachOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to attach to exec: %v", err)
	}
	defer attachResp.Close()

	var stdout, stderr bytes.Buffer
	_, err = stdcopy.StdCopy(&stdout, &stderr, attachResp.Reader)
	if err != nil {
		return "", fmt.Errorf("failed to read exec output: %v", err)
	}

	inspect, err := ms.dockerClient.ExecInspect(ms.ctx, execResp.ID, client.ExecInspectOptions{})
	if err != nil {
		return stdout.String() + stderr.String(), fmt.Errorf("failed to inspect exec: %v", err)
	}

	if inspect.ExitCode != 0 {
		return stdout.String() + stderr.String(), fmt.Errorf("command exited with code %d", inspect.ExitCode)
	}

	return stdout.String() + stderr.String(), nil
}

// ExecController executes a command in the controller container
func (ms *MiniSlurm) ExecController(args ...string) (string, error) {
	return ms.Exec(ms.controllerName(), args...)
}

// ExecWorker executes a command in a worker container
func (ms *MiniSlurm) ExecWorker(workerNum int, args ...string) (string, error) {
	return ms.Exec(ms.workerName(workerNum), args...)
}

// GetInfo returns information about the running cluster
func (ms *MiniSlurm) GetInfo() map[string]interface{} {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return map[string]interface{}{
		"name":             ms.Name,
		"workers":          ms.Workers,
		"host_ssh_port":    ms.HostSSHPort,
		"host_http_port":   ms.HostHTTPPort,
		"network":          ms.Network,
		"controller":       ms.controllerName(),
		"worker_nodes":     ms.getWorkerNames(),
		"worker_hostnames": ms.getWorkerHostnames(),
		"running":          ms.started,
	}
}

func (ms *MiniSlurm) controllerName() string {
	if ms.uniqueSuffix != "" {
		return fmt.Sprintf("%s-%s-controller", ms.Name, ms.uniqueSuffix)
	}
	return fmt.Sprintf("%s-controller", ms.Name)
}

func (ms *MiniSlurm) workerName(num int) string {
	if ms.uniqueSuffix != "" {
		return fmt.Sprintf("%s-%s-worker-%d", ms.Name, ms.uniqueSuffix, num)
	}
	return fmt.Sprintf("%s-worker-%d", ms.Name, num)
}

// workerHostname returns the hostname of a worker node as seen by slurm
func (ms *MiniSlurm) workerHostname(num int) string {
	return fmt.Sprintf("worker-%d", num)
}

func (ms *MiniSlurm) getWorkerNames() []string {
	names := make([]string, ms.Workers)
	for i := 1; i <= ms.Workers; i++ {
		names[i-1] = ms.workerName(i)
	}
	return names
}

// getWorkerHostnames returns the hostnames of worker nodes as seen by slurm
func (ms *MiniSlurm) getWorkerHostnames() []string {
	hostnames := make([]string, ms.Workers)
	for i := 1; i <= ms.Workers; i++ {
		hostnames[i-1] = ms.workerHostname(i)
	}
	return hostnames
}

func (ms *MiniSlurm) createNetwork() error {
	_, err := ms.dockerClient.NetworkCreate(ms.ctx, ms.Network, client.NetworkCreateOptions{
		Driver: "bridge",
	})
	return err
}

// parseVolumeSpec parses a Docker-style volume spec (host:container or host:container:ro) into a mount.Mount.
// See https://docs.docker.com/storage/volumes/ and https://docs.docker.com/storage/bind-mounts/
func parseVolumeSpec(spec string) (mount.Mount, error) {
	parts := strings.Split(spec, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return mount.Mount{}, fmt.Errorf("volume spec must be host:container or host:container:ro, got %q", spec)
	}
	source := parts[0]
	target := parts[1]
	readOnly := false
	if len(parts) == 3 {
		if parts[2] == "ro" {
			readOnly = true
		} else {
			return mount.Mount{}, fmt.Errorf("volume option must be 'ro', got %q", parts[2])
		}
	}
	// Path-like source -> bind mount; otherwise named volume (Docker convention)
	isBind := strings.HasPrefix(source, "/") || strings.HasPrefix(source, ".") || strings.Contains(source, "/")
	if isBind {
		return mount.Mount{Type: mount.TypeBind, Source: source, Target: target, ReadOnly: readOnly}, nil
	}
	return mount.Mount{Type: mount.TypeVolume, Source: source, Target: target, ReadOnly: readOnly}, nil
}

func (ms *MiniSlurm) userMounts() ([]mount.Mount, error) {
	var out []mount.Mount
	for _, spec := range ms.Volumes {
		m, err := parseVolumeSpec(spec)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (ms *MiniSlurm) volumeName(suffix string) string {
	if ms.uniqueSuffix != "" {
		return fmt.Sprintf("%s-%s-%s", ms.Name, ms.uniqueSuffix, suffix)
	}
	return fmt.Sprintf("%s-%s", ms.Name, suffix)
}

// slurmBaseMounts returns munge + slurm volume mounts (slurm read-only on workers).
func (ms *MiniSlurm) slurmBaseMounts(slurmReadOnly bool) []mount.Mount {
	mungeVol := ms.volumeName("munge")
	slurmVol := ms.volumeName("slurm")
	return []mount.Mount{
		{Type: mount.TypeVolume, Source: mungeVol, Target: "/etc/munge"},
		{Type: mount.TypeVolume, Source: slurmVol, Target: "/etc/slurm", ReadOnly: slurmReadOnly},
	}
}

// startNodeOpts configures a single controller or worker container.
type startNodeOpts struct {
	containerName string
	hostname      string
	baseMounts    []mount.Mount
	tmpVolSuffix  string // if non-empty and Privileged, create volume "<name>-<suffix>-tmp" for /tmp
	portBindings  network.PortMap
	exposePorts   network.PortSet
}

// startNode creates and starts one container (controller or worker).
func (ms *MiniSlurm) startNode(opts startNodeOpts) (string, error) {
	mounts := append([]mount.Mount{}, opts.baseMounts...)
	if opts.tmpVolSuffix != "" && ms.Privileged {
		tmpVolName := fmt.Sprintf("%s-%s-tmp", ms.Name, opts.tmpVolSuffix)
		finish := ms.logStartupStep(fmt.Sprintf("create volume %s", tmpVolName))
		_, err := ms.dockerClient.VolumeCreate(ms.ctx, client.VolumeCreateOptions{Name: tmpVolName})
		finish(err)
		if err != nil {
			return "", fmt.Errorf("failed to create tmp volume: %v", err)
		}
		mounts = append(mounts, mount.Mount{Type: mount.TypeVolume, Source: tmpVolName, Target: "/tmp"})
	}
	userMounts, err := ms.userMounts()
	if err != nil {
		return "", err
	}
	mounts = append(mounts, userMounts...)

	hostConfig := &container.HostConfig{
		ExtraHosts:   []string{"host.docker.internal:host-gateway"},
		NetworkMode:  container.NetworkMode(ms.Network),
		Privileged:   ms.Privileged,
		Mounts:       mounts,
		PortBindings: opts.portBindings,
	}
	containerConfig := &container.Config{
		Image:        ms.Image,
		Hostname:     opts.hostname,
		ExposedPorts: opts.exposePorts,
	}

	finish := ms.logStartupStep(fmt.Sprintf("create container %s", opts.containerName))
	resp, err := ms.dockerClient.ContainerCreate(ms.ctx, client.ContainerCreateOptions{
		Config:     containerConfig,
		HostConfig: hostConfig,
		NetworkingConfig: &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{
				ms.Network: {Aliases: []string{opts.hostname}},
			},
		},
		Name: opts.containerName,
	})
	finish(err)
	if err != nil {
		return "", err
	}
	finish = ms.logStartupStep(fmt.Sprintf("start container %s", opts.containerName))
	_, err = ms.dockerClient.ContainerStart(ms.ctx, resp.ID, client.ContainerStartOptions{})
	finish(err)
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (ms *MiniSlurm) startController() (string, error) {
	for _, name := range []string{ms.volumeName("munge"), ms.volumeName("slurm")} {
		finish := ms.logStartupStep(fmt.Sprintf("create volume %s", name))
		_, err := ms.dockerClient.VolumeCreate(ms.ctx, client.VolumeCreateOptions{Name: name})
		finish(err)
		if err != nil {
			return "", fmt.Errorf("failed to create volume %s: %v", name, err)
		}
	}
	sshPort := network.MustParsePort("22/tcp")
	id, err := ms.startNode(startNodeOpts{
		containerName: ms.controllerName(),
		hostname:      "controller",
		baseMounts:    ms.slurmBaseMounts(false),
		tmpVolSuffix:  "controller",
		portBindings:  network.PortMap{sshPort: {{HostIP: ms.hostIP(), HostPort: fmt.Sprintf("%d", ms.HostSSHPort)}}},
		exposePorts:   network.PortSet{sshPort: {}},
	})
	if err != nil {
		return "", fmt.Errorf("failed to create controller container: %v", err)
	}

	if ms.HostSSHPort == 0 {
		inspect, err := ms.dockerClient.ContainerInspect(ms.ctx, id, client.ContainerInspectOptions{})
		if err != nil {
			return "", fmt.Errorf("failed to inspect controller container: %v", err)
		}
		if bindings, ok := inspect.Container.NetworkSettings.Ports[sshPort]; ok && len(bindings) > 0 {
			var parseErr error
			ms.HostSSHPort, parseErr = strconv.Atoi(bindings[0].HostPort)
			if parseErr != nil {
				return "", fmt.Errorf("failed to parse host SSH port %s: %v", bindings[0].HostPort, parseErr)
			}
			log.Printf("Docker assigned SSH port %d to controller", ms.HostSSHPort)
		} else {
			return "", fmt.Errorf("no SSH port binding found for controller")
		}
	}
	return id, nil
}

func (ms *MiniSlurm) startWorker(num int) (string, error) {
	id, err := ms.startNode(startNodeOpts{
		containerName: ms.workerName(num),
		hostname:      ms.workerHostname(num),
		baseMounts:    ms.slurmBaseMounts(true),
		tmpVolSuffix:  fmt.Sprintf("worker-%d", num),
	})
	if err != nil {
		return "", fmt.Errorf("failed to create worker container: %v", err)
	}
	return id, nil
}

func (ms *MiniSlurm) cleanup() {
	if ms.dockerClient == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	names := []string{ms.controllerName()}
	for i := 1; i <= ms.Workers; i++ {
		names = append(names, ms.workerName(i))
	}

	for _, name := range names {
		_, _ = ms.dockerClient.ContainerRemove(ctx, name, client.ContainerRemoveOptions{
			Force:         true,
			RemoveVolumes: true,
		})
	}

	// Wait for containers to actually be gone
	for _, name := range names {
		for i := 0; i < 10; i++ {
			_, err := ms.dockerClient.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
			if cerrdefs.IsNotFound(err) {
				break // Container is gone
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	_, _ = ms.dockerClient.NetworkRemove(ctx, ms.Network, client.NetworkRemoveOptions{})

	_, _ = ms.dockerClient.VolumeRemove(ctx, ms.volumeName("munge"), client.VolumeRemoveOptions{Force: true})
	_, _ = ms.dockerClient.VolumeRemove(ctx, ms.volumeName("slurm"), client.VolumeRemoveOptions{Force: true})

	ms.dockerClient.Close()
	ms.dockerClient = nil
	ms.containerIDs = nil
}

func (ms *MiniSlurm) serveHTTPProxy(listener net.Listener) {
	controllerName := ms.controllerName()
	target, _ := url.Parse(fmt.Sprintf("http://%s:80", controllerName))
	proxy := httputil.NewSingleHostReverseProxy(target)

	// Custom director to handle Docker networking
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.URL.Host = controllerName + ":80"
		req.Host = controllerName + ":80"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/info", ms.handleInfo)
	mux.Handle("/", proxy)

	log.Printf("HTTP proxy listening on %s", listener.Addr())
	server := &http.Server{
		Handler: mux,
	}

	go func() {
		<-ms.ctx.Done()
		server.Shutdown(context.Background())
	}()

	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		log.Printf("HTTP proxy error: %v", err)
	}
}

func (ms *MiniSlurm) handleInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	info := ms.GetInfo()
	fmt.Fprintf(w, `{
  "name": "%s",
  "workers": %d,
  "host_ssh_port": %d,
  "host_http_port": %d,
  "network": "%s",
  "controller": "%s",
  "worker_nodes": [%s],
  "running": %v
}`,
		info["name"],
		info["workers"],
		info["host_ssh_port"],
		info["host_http_port"],
		info["network"],
		info["controller"],
		strings.Join(func() []string {
			nodes := info["worker_nodes"].([]string)
			quoted := make([]string, len(nodes))
			for i, n := range nodes {
				quoted[i] = fmt.Sprintf(`"%s"`, n)
			}
			return quoted
		}(), ", "),
		info["running"])
}
