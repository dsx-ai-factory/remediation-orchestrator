<a id="maestro-local-development-guide"></a>

# Remediation Orchestrator Local Development Guide

This guide provides comprehensive instructions for setting up and running Remediation Orchestrator in various local development environments.

To run the full stack on Kubernetes instead, including a local kind cluster, follow the [Helm deployment guide](https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/helm/README.md). This guide covers source development.

## Prerequisites

The requirements listed below may be in addition to software you already have.

Linux users (including WSL2) may also find it convenient to use (brew)[https://brew.sh/] for managing software. Package names will often be the same on both platforms.

### Required Tools
- **Bazelisk**: Bazelisk ensures the Bazel version remains consistent for all. 
  - Install via [official instructions](https://github.com/bazelbuild/bazelisk)
  - Mac: `brew install bazelisk`
  - Linux: Download from GitHub releases
- **Docker and plugins/addons**: There are multiple options for getting a Docker runtime:
  - [Docker Desktop](https://www.docker.com/products/docker-desktop) is the full kit with a GUI. Check whether your organization needs a license. 
  - [Docker Engine](https://docs.docker.com/engine/install/) is a lighter option for Linux that is all CLI based. Follow direction on the link provided.
  - [colima](https://colima.run/) works on both Mac or Linux. Has benefits particularly on M series (arm64) Macs which allow for amd64 emulation. If you choose colima note that you will need to install compose and buildx manually with `brew install colima docker docker-compose docker-buildx`. Buildx requires additional steps, see below.
- **Go**: Basic understanding of Go for module development
- **Git**: For cloning the repository
 - **Node.js is required** for frontend tooling. We recommend using [nvm (Node Version Manager)](https://github.com/nvm-sh/nvm) to manage Node.js versions. The required version is specified in the `.nvmrc` file at the repository root—run `nvm install` to install it. There are various zsh (and I'm sure other shell) plugins that allow your shell to automatically set the current version in the repo root to what's in .nvmrc.

#### Additional/optional steps for colima

**buildx**

If you use brew to install docker-buildx there are additional steps required:

```bash
docker-buildx is a Docker plugin. For Docker to find the plugin, add "cliPluginsExtraDirs" to ~/.docker/config.json:
  "cliPluginsExtraDirs": [
      "/opt/homebrew/lib/docker/cli-plugins"
  ]
```

**Docker socket**

Some routines need to know where the Docker socket is. Under colima, this location is different from the default. To ensure a smooth experience, set a `DOCKER_HOST` environment variable pointing at the correct socket. How you do this depends on how you create your colima Docker instance. Generally you can issue `colima status` and get the required information:

```shell
colima status
INFO[0000] colima is running using macOS Virtualization.Framework
INFO[0000] arch: aarch64
INFO[0000] runtime: docker
INFO[0000] mountType: virtiofs
INFO[0000] docker socket: unix:///Users/<you>/.colima/default/docker.sock
INFO[0000] containerd socket: unix:///Users/<you>/.colima/default/containerd.sock
```

The Docker socket is `unix:///Users/<you>/.colima/default/docker.sock`.

```shell
export DOCKER_HOST=unix:///Users/<you>/.colima/default/docker.sock
```

### Claude Code Setup

Configure the Go language server (gopls) to enable code intelligence features like autocomplete, go-to-definition, and inline documentation in Claude Code.

1. Install gopls:
```bash
   go install golang.org/x/tools/gopls@latest
```

2. Add to `~/.bashrc` or `~/.zshrc`:
```bash
   export PATH="$PATH:$(go env GOPATH)/bin"
```

3. Reload shell:
```bash
   source ~/.bashrc  # or ~/.zshrc
```

4. Verify:
```bash
   gopls version
```

5. Restart Claude Code

6. Install the gopls plugin in Claude Code:
```bash
   /plugin install gopls-lsp@claude-plugins-official
```

### Repository Setup

Clone the repository and run the commands in this guide from its root.

## Development Environment Setup

In order of preference for development, we recommend

1) Local Linux
2) Local Mac
3) Remote Linux
4) Devcontainer (environment of your choice)

### Local Linux Development

See required tools above and then verify:

```bash
# Install Bazelisk following the instructions here
# https://bazel.build/install/bazelisk
# you may need to alias bazel=bazelisk in your shell rc

# Verify installations
bazel version
docker --version
docker compose version
docker buildx version
   ```

### Local Mac Development

See required tools above and then verify:

```bash
# Install Bazelisk
brew install bazelisk

# you may need to alias bazel=bazelisk in your shell rc

# Verify installations
bazel version
docker --version
docker compose version
docker buildx version
```

**Additional Mac-specific Setup**:

Docker on a Mac, regardless of install method, will run a Linux VM in the background. You must ensure sufficient resources are granted to the VM. 
  * Ensure Docker Desktop is allocated sufficient resources (recommended: 4GB+ RAM). See [Official Docs](https://docs.docker.com/desktop/settings-and-maintenance/settings/#resources)
  * Colima: start your instance with approciate `-c` and `-m` values. See `colima start --help` for more information.

### Remote Linux Development

For development on remote Linux servers (e.g., VMs):

1. **SSH Configuration**:
   ```bash
   # Configure SSH with port forwarding for web interfaces
   ssh -L 3000:localhost:3000 -L 6787:localhost:6787 -L 8080:localhost:8080 user@remote-host
   ```

2. **VS Code/Cursor Remote Development**:
   - Install Remote-SSH extension
   - Connect to remote host
   - Clone repository on remote machine
   - Follow Linux development setup above

3. **Port Forwarding Requirements**:
   - Port 3000: Grafana UI
   - Port 6787: Remediation Orchestrator UI
   - Port 8080: Temporal UI

### DevContainer on a Remote Host

If Remediation Orchestrator is running inside a devcontainer on a remote Linux machine, you need an SSH tunnel to reach the orchestrator and Vite from your local browser.

**Step 1 — Confirm Remediation Orchestrator is reachable inside the devcontainer**

```bash
curl -s -o /dev/null -w "%{http_code}" http://localhost:6787/
# expect: 307
```

**Step 2 — Find the devcontainer's IP on the remote host**

The devcontainer does not publish ports by default. From the remote host, find its internal IP:

```bash
docker ps --format "table {{.Names}}\t{{.Ports}}"
# note the container name, then:
docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' <container-name>
# e.g. 172.17.0.2
```

Confirm reachability from the remote host:

```bash
curl -s -o /dev/null -w "%{http_code}" http://<container-ip>:6787/
# expect: 307
```

**Step 3 — Start the Vite dev server bound to all interfaces**

Inside the devcontainer, start Vite with `MAESTRO_FRONTEND_DEV_SERVER_HOST=0.0.0.0` so it binds to all interfaces (not just loopback):

```bash
MAESTRO_FRONTEND_DEV_SERVER_HOST=0.0.0.0 bazel run //sdk/staticfiles:dev
```

**Step 4 — SSH tunnel from your local machine to the remote host**

Open a tunnel forwarding both Remediation Orchestrator and Vite through the container IP:

```bash
ssh -L 6787:<container-ip>:6787 -L 5173:<container-ip>:5173 <remote-host>
```

Confirm locally:

```bash
curl -s -o /dev/null -w "%{http_code}" http://localhost:6787/
# expect: 307
```

**Step 5 — Open in browser**

Open `http://localhost:6787` in your browser.

---

### DevContainer Development

We provide a devcontainer configuration for consistent development environments.

1. **Prerequisites**:
   - Visual Studio Code or Cursor with Remote-Containers extension
   - Docker Desktop

2. **Setup**:
   ```bash
   # Open the repository in VS Code/Cursor
   code .

   # When prompted, reopen in container
   # Or use Command Palette: "Remote-Containers: Reopen in Container"
   ```

3. **Benefits**:
   - Pre-configured development environment
   - All dependencies pre-installed
   - Consistent across team members


## Configuration

The following sections explain how to configure Remediation Orchestrator for local development. The configuration depends on your needs, so follow the best practices below.

### Configuration Best Practices

- **Only include necessary modules**: Including unused modules can cause startup failures/introduce difficulty running Remediation Orchestrator.
- **Use environment variables, especially for secrets**: Use `{env:VAR_NAME}` syntax.

### Creating Local Configuration

Create `config_files/local_config.toml`. [config/README.md](config/README.md) describes the file format. For example:

```toml
csp = "local"
datacenter = "local"

# IMPORTANT: Only include modules used by your script/testing to keep things simple for now
# most modules will work if you replace `{env:}` with random characters.

[modules.jira.connections.example]
url = "https://jira.example.com"
authentication.basic.username = "jira-user@example.com"
authentication.basic.password = "{env:JIRA_TOKEN}"

[modules.command]
execution_method = "ssh"
default_timeout = "2m"

[modules.ssh]
user = "your-ssh-user"
allow_insecure_host_key = true
```

<a id="running-maestro-locally"></a>

## Running Remediation Orchestrator Locally

### Step 1: Start Dependencies

Remediation Orchestrator depends on several services which have their own dependencies. Below is a listing of dependencies:

* Remediation Orchestrator
  * PostgreSQL
  * Temporal server
    * PostgreSQL
    * Temporal UI
    * Temporal Admin Tools
  * OTLP/Grafana
  * RustFS

These dependencies are controlled by Docker Compose:

```bash
# From the repository root
docker compose -f ./docker-compose.yml up
```

The MQTT broker is optional and only needed when testing the `mqtt` module locally. To start Mosquitto with the other dependencies:

```bash
docker compose -f ./docker-compose.yml --profile mqtt up
```

This starts:
- Temporal server at http://localhost:8080
- Grafana for observability http://localhost:3000
- PostgreSQL database for Remediation Orchestrator at tcp://localhost:5432
- PostgreSQL database for Temporal at tcp://localhost:5433

<a id="step-2-initialize-maestro"></a>

### Step 2: Initialize Remediation Orchestrator

Start Remediation Orchestrator at least once to build and initialize it. Local development runs without an authentication provider, so turn authorization off for the shell that runs it; with the default `rbac`, startup stops and says so.

```bash
export MAESTRO_AUTHORIZATION_PROVIDER=none

# Using bazel run (recommended)
bazel run //cmd/maestro

# Start the Vite dev server for frontend work
bazel run //sdk/staticfiles:dev
```

Ensure Remediation Orchestrator starts with no errors and debug before moving on.

### Step 2 (Optional): Configure Script Loading

If you need to work with scripts either ensure you do the following each time or add the following to your shell rc file:

```bash
export MAESTRO_LOAD_SCRIPTS_FROM_FOLDER=scripts
```

**NOTE:** only do this after initializing Remediation Orchestrator once as previously defined.

<a id="step-4-start-maestro"></a>

### Step 3: Start Remediation Orchestrator

```bash
bazel run //cmd/maestro

# Start the Vite dev server for frontend work
bazel run //sdk/staticfiles:dev
```

Remediation Orchestrator will be available at http://localhost:6787.

### Step 4: Verify Installation

```bash
# Check if Remediation Orchestrator is running
curl http://localhost:6787/healthz

# View loaded scripts
curl http://localhost:6787/api/v1/scripts
```


## Slurm

To use a static Slurm database run (with `MAESTRO_AUTHORIZATION_PROVIDER=none` exported, as in step 2):

```bash
bazel run //cmd/maestro -- -populate-slurm-db
```

This populates the Slurm database with H100-style nodes (default). For NVL72 rack-style nodes (e.g. for the Slurm racks page), add `-populate-seed-type nvl72`. See [Populate your local databases](#populate-your-local-databases) for full options.

The nodes will be part of "cluster1" and a few reservations. Visit the slurm -> nodes page to see the nodes and reservations.

To run against MiniSlurm instead, follow the breakfix example in `examples/starlark/breakfix/README.md`. It starts MiniSlurm and configures Remediation Orchestrator to reach it.

## Connecting to a BCM Instance Through a Jump Host

Use these steps when testing against a BCM (Base Command Manager) head node that is reachable through an SSH jump host.

### Prerequisites

- Obtain access to the SSH jump host and BCM head node
- Retrieve the BCM client certificate and key from `/root/.cm` on the head node
- The `featureflags` module must be enabled (BCM depends on it)

### Step 1: Set Up SSH Tunnel

BCM runs on port **8081** (HTTPS) on the head node. Create a two-hop tunnel through a jump host.

**Option A: Use the BCM tunnel Bazel tool (recommended)**  
The tool copies `/root/.cm/admin.pem` and `/root/.cm/admin.key` from the specified head node, then starts the tunnel. The jump host and BCM head node must both be supplied explicitly.

Set the destination paths for the BCM client certs before running:

```bash
export BCM_CERT_PATH=/path/to/admin.pem
export BCM_KEY_PATH=/path/to/admin.key
bazel run //cmd/bcm_tunnel:bcm_tunnel -- \
  --jump-host jumpbox.example.com \
  --bcm-host bcm-head.example.com
```

Options: `--jump-user USER` (default: `$USER`), `--jump-host HOST`, `--bcm-host HOST`, `--port PORT` (default: `8090`), and `--no-tunnel` (copy certificates without starting the tunnel).

**Option B: Manual tunnel**  
You can also create the same tunnel manually:

```bash
ssh -L 8090:localhost:8090 -t <your-user>@jumpbox.example.com \
  "ssh -L 8090:localhost:8081 -N root@bcm-head.example.com"
```

### Step 2: Configure local_config.toml

```toml
# featureflags is required for BCM
[modules.featureflags]

# BCM module - note the bcm_* naming pattern
[modules.bcm_local]
url = "https://localhost:8090"
disable_ssl_verification = true
cert_file = "/path/to/admin.pem"
cert_key_file = "/path/to/admin.key"
```

For deployed environments where Remediation Orchestrator cannot reach BCM directly but an SSH tunnel host can, configure `url` as the BCM URL reachable from that tunnel host, enable `use_ssh_tunnel`, and configure the BCM tunnel host. If `ssh_tunnel_host` is omitted, BCM falls back to `[modules.ssh].jumpbox` for compatibility. Remediation Orchestrator keeps the request URL unchanged and routes only the TCP connection through SSH.

```toml
[modules.ssh]
user = "ssh-user"

[modules.bcm_primary]
url = "https://bcm-head.example.com:8081"
use_ssh_tunnel = true
ssh_tunnel_host = "jumpbox.example.com"
ssh_tunnel_host_cluster_id = "cluster-1"
cert_file = "/path/to/admin.pem"
cert_key_file = "/path/to/admin.key"
```

### Step 3: Verify the Tunnel

Test the connection with curl (using your client certs):
```bash
curl -k --cert /path/to/admin.pem --key /path/to/admin.key \
  https://localhost:8090/json -X POST \
  -H "Content-Type: application/json" \
  -d '{"service":"cmdevice","call":"getNodes","args":[]}'
```

If successful, you should see JSON data about BCM nodes.

<a id="local-maestro-tips-and-tricks"></a>

## Local Remediation Orchestrator tips and tricks

### Populate your local databases

**Advanced seeding via Remediation Orchestrator flags:**

Use **`-populate-seed-type`** to choose topology and **`-populate-node-count`** to set node count for both Slurm and History in one go. These commands assume `MAESTRO_AUTHORIZATION_PROVIDER=none` is exported, as in step 2:

**H100 / standard cluster** (gpu-x100 and mixed CPU/GPU node names):

```bash
bazel run //cmd/maestro -- -populate-slurm-db -populate-history-db -populate-seed-type h100
```

With a specific node count (e.g. 500):

```bash
bazel run //cmd/maestro -- -populate-slurm-db -populate-history-db -populate-seed-type h100 -populate-node-count 500
```

**NVL72 rack-style** (hostnames like `nvl72001-T01`, …) for the Slurm racks page and rack-groupable data:

```bash
bazel run //cmd/maestro -- -populate-slurm-db -populate-history-db -populate-seed-type nvl72
```

With more nodes (18 per rack; e.g. 500 → ~28 racks):

```bash
bazel run //cmd/maestro -- -populate-slurm-db -populate-history-db -populate-seed-type nvl72 -populate-node-count 500
```

Each populate run **replaces** existing test data, so you get only one topology per run. For NVL72, add this block to `local_config.toml` so `/slurm/racks` can parse rack names:

```toml
[modules.slurm.rack_naming_pattern]
node_id_pattern = "(nvl72\\d+)-T(\\d+)"
rack_name_match_group = 1
node_index_match_group = 2
nodes_per_rack = 18
```

### Configure LSP for Bazel

Install [`starpls`](https://github.com/withered-magic/starpls) and configure it to get LSP tools in your editor/IDE. It makes understanding bazel files much easier!

This is automatically installed in this repo's devcontainer.

### Run multiple servers locally

Set env var `MAESTRO_LISTEN_PORT=6788` and set `maestro_hostname = localhost:6788` in your local_config.toml to change the port Remediation Orchestrator listens on. You can use this to check out multiple versions of the repository to run multiple Remediation Orchestrator instances simultaneously for faster iteration. Do note that running multiple local servers can sometimes put your data stores in inconsistent states if (for example) local environment A processes something meant for changes in local environment B.

## Script Development

### Quick Start

1. **Create a script** in `scripts/`:
   ```starlark
   # scripts/hello_world.star
   def hello_world(name):
       """Say hello to someone

       Args:
           name: string, the name to greet

       Returns:
           dict: greeting message
       """
       return {"message": "Hello, " + name + "!"}

   register_workflow(hello_world)
   ```

2. **load the script with curl**:

    ```bash
    cd scripts
    curl -vvv -L -XPOST http://localhost:6787/api/v1/script/hello_world.star --data-binary "@hello_world.star"
    ```

3. **Run the script**:

   ```bash
   curl -vvv -X POST localhost:6787/api/v1/script/hello_world.star/hello_world \
     -d '{"name": "Developer"}'
   ```

### Script Development Tips

- Keep scripts focused on business logic
- Use docstrings with type annotations for workflow functions (required)
- Scripts can be automatically loaded with `MAESTRO_LOAD_SCRIPTS_FROM_FOLDER`
- For detailed script development, see [SCRIPT_DEVELOPMENT.md](./SCRIPT_DEVELOPMENT.md)

## Module Development

### Quick Overview

Modules expose external service integrations to Starlark scripts:

1. **Create module directory**: `modules/mymodule/`
2. **Implement module interface**: Define config, activities, and Starlark bindings
3. **Register in modules.go**: Add initialization in `modules/modules.go`

For detailed module development, see [MODULE_DEVELOPMENT.md](./MODULE_DEVELOPMENT.md)

## Available Web Interfaces

When running locally with proper port forwarding:

<a id="maestro-ui---httplocalhost6787"></a>

### Remediation Orchestrator UI - http://localhost:6787

- View loaded scripts and versions
- Monitor workflow executions
- Access API documentation

### Temporal UI - http://localhost:8080
- Detailed workflow execution history
- Step-by-step execution details
- Error messages and stack traces

### Grafana UI - http://localhost:3000
- Traces and metrics visualization
- Performance monitoring
- Request flow analysis

## Frontend Development

See [`sdk/staticfiles/README.md`](sdk/staticfiles/README.md) for frontend architecture, the Vite dev server, production builds, and UI tests.

## Troubleshooting

<a id="troubleshooting-guide-for-running-maestro-and-screentest-locally-on-mac"></a>

## Troubleshooting Guide for running Remediation Orchestrator locally on Mac:
1. If you are facing the below error:

ERR error patching cluster_id datacenter=local csp=local error="failed to connect to `user=maestro database=maestro`:\n\t127.0.0.1:5432 (127.0.0.1): tls error: server refused TLS connection\n\t127.0.0.1:5432 (127.0.0.1): server error: FATAL: role \"maestro\" does not exist (SQLSTATE 28000)" cluster=192.0.2.65

You may have run into one of these two scenarios:

1. You do not have a user named `maestro` inside the psql docker container
Open a shell in the PostgreSQL container used by Remediation Orchestrator and run the following checks:
```
root@bdde32fa4f63:/# psql maestro -U maestro
psql (16.4 (Debian 16.4-1.pgdg120+2))
Type "help" for help.
```
2. You have another instance of psql running locally on your mac outside the docker container. Verify it with the below:
```
lsof -i :5432
ps aux | grep postgres
nc -zv localhost 5432
```

Uninstall the local PostgreSQL server so Remediation Orchestrator can use the containerized database and start successfully.





FAQs:
<a id="1-error-while-starting-maestro"></a>

## 1. Error While Starting Remediation Orchestrator

### Error Message

```text
ERR error patching cluster_id datacenter=local csp=local error="failed to connect to `user=maestro database=maestro`:\n\t127.0.0.1:5432 (127.0.0.1): tls error: server refused TLS connection\n\t127.0.0.1:5432 (127.0.0.1): server error: FATAL: role \"maestro\" does not exist (SQLSTATE 28000)" cluster=192.0.2.65
```

### Possible Causes

This issue usually occurs due to **one of the following reasons**:

---

### 1.1 `maestro` User Does Not Exist in the PostgreSQL Docker Container

Ensure that the `maestro` user exists inside the PostgreSQL container used by Remediation Orchestrator.

#### Verification Steps

1. Exec into the PostgreSQL container.
2. Verify login using the `maestro` user:

```bash
psql maestro -U maestro
```

Expected output:

```text
psql (16.4 (Debian 16.4-1.pgdg120+2))
Type "help" for help.
```

---

### 1.2 Another PostgreSQL Instance Running Locally on macOS

A locally running PostgreSQL instance on your Mac (outside Docker) may be occupying port `5432`, preventing Remediation Orchestrator from using the containerized PostgreSQL instance.

#### Verification Commands

```bash
lsof -i :5432
ps aux | grep postgres
nc -zv localhost 5432
```

#### Resolution

* Stop or uninstall the locally running PostgreSQL instance.
* Restart Remediation Orchestrator.

Once resolved, Remediation Orchestrator should successfully connect to the PostgreSQL container and start normally.

---

## 2. Bazel Build Failure – Dependency Download Errors (502 Bad Gateway, Timeouts)

### Error Messages

```text
ERROR: Error downloading [https://github.com/bazel-contrib/bazel_features/releases/download/v1.33.0/bazel_features-v1.33.0.tar.gz]: 
GET returned 502 Bad Gateway or Proxy Error
```

Or similar errors for other dependencies:
```text
GET returned 403
Connect timed out
DEADLINE_EXCEEDED
```

### Root Cause

These are **infrastructure/network issues**, not code problems. Common causes include:

1. **Network/Proxy Issues**: The CI proxy server or gateway is experiencing problems
2. **External Service Availability**: GitHub or other dependency sources may be temporarily unavailable
3. **Transient Infrastructure Problems**: Common in CI environments, especially during high load
4. **Rate Limiting**: GitHub may be rate-limiting requests (429 errors)

### Resolution Steps

1. **Retry the Build**: Most of these errors are transient. Simply retry the CI job or local build:
   ```bash
   bazel clean --expunge  # Optional: clear cache if issues persist
   bazel build //cmd/maestro
   ```

2. **Check Network Connectivity**: Verify you can reach the dependency sources:
   ```bash
   curl -I https://github.com/bazel-contrib/bazel_features/releases/download/v1.33.0/bazel_features-v1.33.0.tar.gz
   ```

3. **Clear Bazel Cache**: If retrying doesn't work, clear the Bazel cache:
   ```bash
   bazel clean --expunge
   ```

4. **Check CI Infrastructure Status**: If the issue persists in CI, it may be an infrastructure problem. Contact the infrastructure team or check internal status pages.

5. **Use Cached Dependencies**: If available, use cached dependencies to avoid network issues.

### Important Notes

- **These errors are NOT related to your code changes** - they occur during dependency fetching, before your code is even built
- **502 Bad Gateway** specifically indicates a proxy/gateway issue, not a problem with your code
- **If the error persists**, it's likely an infrastructure issue that needs to be reported to the infrastructure team
