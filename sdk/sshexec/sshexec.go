// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package sshexec runs a command idempotently in Bash over an established SSH
// connection. Given the same Config, ExecuteIdempotently can be called any
// number of times, ensuring that the command is executed only once, and
// returning quickly with either the result of the command, or an
// ErrCommandStillRunning to signal to the caller that the command is still
// running.
//
// Each command invocation is identified by its management directory, which is a
// file directory path on the host that is specified by the caller. It is their
// responsibility to ensure that this path is unique per invocation on the host,
// and that no directory exists at that path prior to the invocation.
//
// Over the course of the command invocation, its management directory will be
// created, and it will create the following files with these semantics:
//   - cmd.pid:
//     The process ID of the command. This will be used to check if the command
//     is still running.
//   - cmd.exit:
//     The exit code of the command. This file should initially be nonexistent,
//     with the expectation that the exit code of the command will be written to
//     it. As such, we will use the existence of this file to signal that the
//     command has completed executing cleanly.
//   - cmd.out:
//     The stdout of the command.
//   - cmd.err:
//     The stderr of the command.
//
// The package knows nothing about how its *ssh.Client was dialed, so callers
// reaching a host over different transports share one execution contract.
//
// Log-level overrides match on package path: a "modules/ssh"
// override covered this code before the extraction, this path covers it now.
package sshexec

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"go.temporal.io/sdk/log"
	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/shellquote"
)

type (
	// Config describes one idempotent command invocation.
	Config struct {
		ManagementDirectory string
		// GroupName wraps the detached command in "sg <group> -c" so another
		// login in that group can reattach to the run. Empty skips the group
		// membership check and the wrapper; file ownership then already matches
		// because every connection is the same login.
		GroupName          string
		Command            string
		Env                map[string]string
		InitialWaitSeconds int
	}

	// Result is the outcome of a command, whether it was launched by this call
	// or an earlier one.
	Result struct {
		ExitCode int
		Stdout   string
		Stderr   string
	}

	// Executor runs commands over a caller-supplied SSH connection. Logger and
	// Client are required; both Execute methods refuse to run without them,
	// because the dereferences sit in goroutines outside Temporal's panic
	// recovery, where a nil would kill the worker process. RetryWait paces the
	// attempts ExecuteIdempotently makes against a transient SSH failure; the
	// zero value retries immediately.
	Executor struct {
		Logger    log.Logger
		Client    *ssh.Client
		RetryWait time.Duration
	}
)

func (e *Executor) validate() error {
	if e.Client == nil {
		return fmt.Errorf("client is required: %w", ErrInvalidConfiguration)
	}
	if e.Logger == nil {
		return fmt.Errorf("logger is required: %w", ErrInvalidConfiguration)
	}
	return nil
}

const commandBodyDelimiter = "INLINED_COMMAND_BODY"

var (
	// This template generates the Bash script that launches the command
	// idempotently, as well as checking the command's status. Nominally, this
	// script will finish in one of two ways:
	// 1. If the command hasn't completed yet, it exits with
	//    exitCodeCommandStillRunning.
	// 2. If the command has completed, it writes the command's exit code to the
	//    cmd.exit file, and then exits with exitCodeOkay.
	//
	// Here's the breakdown of the big `nohup setsid ... &` statement:
	//     nohup                                                                Allow the command to continue running after we disconnect.
	//     setsid                                                               Create a new session so the command has its own process group (PGID == leader PID).
	//         {{.GroupWrapper}}                                                "sg <group> -c" when a group is configured, setting the primary group so another login in that group can reattach to the run; "bash -c" when no group is configured, because a single SSH identity already owns every file.
	//             'echo $(ps -o pgid= -p $$ | tr -d " ") > "{{.ManagementDirectory}}/cmd.pid";  Write PGID so kill -- -PGID kills the whole tree (sg may run -c in a child, so $$ != PGID).
	//              bash -s;                                           Run the user-given command, from stdin
	//              echo $? > "{{.ManagementDirectory}}/cmd.exit"'     Write the exit code to the cmd.exit file.
	//         > "{{.ManagementDirectory}}/cmd.out"                             Pipe the stdout to the cmd.out file.
	//         2> "{{.ManagementDirectory}}/cmd.err"                            Pipe the stderr to the cmd.err file.
	//         <<'INLINED_COMMAND_BODY'                                         Pipe the 'INLINED_COMMAND_BODY' heredoc as stdin to `bash -s`. It's quoted to suppress variable and command substitution.
	//     &                                                                    Background the command.
	//
	// We write the -c shell's PGID to cmd.pid (not $$), because sg may run -c in a child process whose PID differs from the session leader; the child's PGID is what kill -- -PGID must use. See integration_ssh_docker_test TestSSHModule_SetsidProcessIsolation and TestSSHModule_ProcessGroupKill. The order "setsid nohup" is equivalent to "nohup setsid" for this contract; see setsid_nohup_test.go.
	//
	// The 'INLINED_COMMAND_BODY' heredoc comprises of the user-given command,
	// with environment values encoded while rendering so a value cannot
	// terminate the fixed heredoc delimiter. The inner Bash decodes each value
	// before exporting its complete NAME=value argument.
	//
	// There are two reasons why this 'INLINED_COMMAND_BODY' heredoc is used to
	// pass the command as stdin into Bash (via `-s`), rather than simply as the
	// `-c` argument:
	// 1. To worry less about escaping quotes and other special characters.
	// 2. To avoid exposing secret values.
	//
	// When a command is run on Linux, it's possible for others to view the full
	// command statement using something like `pgrep` or `ps auxww`. Since we
	// construct our command by `export`ing the user-given environment variable
	// values in cleartext, and some of those values may contain secrets,
	// running the command directly could technically expose the secret values.
	//
	// On the other hand, data passed into stdin is not visible to others. So by
	// invoking `bash -s` as the actual command, and passing our constructed
	// command (which may contain secret values in cleartext) through stdin, the
	// only thing a malicious observer can glean from process introspection like
	// `pgrep` or `ps auxww` would merely be `bash -s`.
	launchCommandIdempotentlyPrefixTemplate = template.Must(template.New("launch-command-idempotently-prefix").Funcs(template.FuncMap{
		"shellQuote": shellquote.Quote,
	}).Parse(`
# Set the umask to allow group members to read and write any folders and files
# created by the command.
umask 0002

# A cancellation cleanup can create the management directory and tombstone
# before this activity attempt starts. Never launch through that handle again.
if [[ -f "{{.ManagementDirectory}}/cancel.requested" ]]; then
	exit {{.ExitCode.CommandProcessAborted}}
fi

# If the cmd.pid file doesn't exist, then the command hasn't been launched yet.
if [[ ! -f "{{.ManagementDirectory}}/cmd.pid" ]]; then
{{- if .GroupName}}
	# Check that the user is in the user-given group.
	for (( group_check_attempt = 1; group_check_attempt <= {{.GroupCheckAttempts}}; group_check_attempt++ )); do
		if sg {{shellQuote .GroupName}} -c 'true'; then
			break
		fi
		if (( group_check_attempt == {{.GroupCheckAttempts}} )); then
			exit {{.ExitCode.UserNotInGroup}}
		fi
		sleep {{.GroupCheckRetryIntervalSeconds}}
	done
{{- end}}

	# The execution management directory should not exist yet.
	if [[ -e "{{.ManagementDirectory}}" ]]; then
		exit {{.ExitCode.ManagementDirectoryAlreadyExists}}
	fi

	# Walk up to the nearest existing ancestor of the management directory and
	# verify it is writable. If a parent exists but is not writable (e.g. it was
	# created by a previous service account), mkdir -p would fail with permission
	# denied. Detecting this upfront gives operators a clear, actionable error.
	_dir="{{.ManagementDirectory}}"
	while [[ ! -d "$_dir" ]]; do
		_dir=$(dirname "$_dir")
	done
	if [[ ! -w "$_dir" ]]; then
		exit {{.ExitCode.ParentDirectoryNotWritable}}
	fi

	# Create the execution management directory.
	if ! mkdir -p "{{.ManagementDirectory}}"; then
		exit {{.ExitCode.ManagementDirectoryCreationFailed}}
	fi

	# Close the race between directory creation and detached process launch.
	if [[ -f "{{.ManagementDirectory}}/cancel.requested" ]]; then
		exit {{.ExitCode.CommandProcessAborted}}
	fi

	# Launch the command in its own process group (via setsid) so that the entire
	# process tree can be cleanly terminated using process-group kill if needed.
	# The detached wrapper publishes an atomic PID plus start/session identity and
	# checks the tombstone once more before the caller command can execute.
	nohup setsid {{.GroupWrapper}} 'pid=$(ps -o pgid= -p $$ | tr -d " "); session=$(ps -o sess= -p "$pid" | tr -d " "); if [ -r "/proc/$pid/stat" ]; then stat=$(cat "/proc/$pid/stat"); stat=${stat##*) }; set -- $stat; started="proc:${20}"; else started="ps:$(ps -o lstart= -p "$pid")"; fi; printf "%s|%s|%s\n" "$pid" "$session" "$started" > "{{.ManagementDirectory}}/cmd.identity.tmp.$$"; printf "%s\n" "$pid" > "{{.ManagementDirectory}}/cmd.pid.tmp.$$"; mv -f "{{.ManagementDirectory}}/cmd.identity.tmp.$$" "{{.ManagementDirectory}}/cmd.identity"; mv -f "{{.ManagementDirectory}}/cmd.pid.tmp.$$" "{{.ManagementDirectory}}/cmd.pid"; if [ -f "{{.ManagementDirectory}}/cancel.requested" ]; then printf "130\n" > "{{.ManagementDirectory}}/cmd.exit"; exit 130; fi; bash -s; echo $? > "{{.ManagementDirectory}}/cmd.exit"' > "{{.ManagementDirectory}}/cmd.out" 2> "{{.ManagementDirectory}}/cmd.err" <<'` + commandBodyDelimiter + `' &
set --
`))
	launchCommandIdempotentlySuffixTemplate = template.Must(template.New("launch-command-idempotently-suffix").Parse(`set --
{{.Command}}
` + commandBodyDelimiter + `

	# To avoid doing an unnecessary round trip for when the command is
	# short, we poll for the cmd.exit file, whose existence would indicate that
	# the command has completed, for up to {{.InitialWaitSeconds}} seconds.
	for poll_count in {1..{{.InitialWaitSeconds}}0}; do
		if [[ -s "{{.ManagementDirectory}}/cmd.exit" ]]; then
			# The command has completed, so break out of the loop and fall
			# through to the command status logic below.
			break
		fi
		sleep 0.1
	done
fi

# First check if the command is still running.
if ps --pid "$(cat {{.ManagementDirectory}}/cmd.pid)" > /dev/null; then
	exit {{.ExitCode.CommandStillRunning}}
fi

# If the command is not running, then we expect the cmd.exit file to exist,
# because $? is supposed to have been written to it when the command completed.
# If found, we print the exit code to stdout, and exit with success.
if [[ -s "{{.ManagementDirectory}}/cmd.exit" ]]; then
	cat "{{.ManagementDirectory}}/cmd.exit"
	exit 0
fi

# If the command is not running and the cmd.exit file does not exist, then we
# think it died ungracefully.
exit {{.ExitCode.CommandProcessAborted}}
`))
	// This template generates the Bash script to extract the stdout and stderr
	// that the user-given command produced. It simply prints them to stdout
	// and stderr, and should only ever exit successfully.
	extractCommandOutputTemplate = template.Must(template.New("extract-command-output").Parse(`
# Print the stdout and stderr.
cat "{{.ManagementDirectory}}/cmd.out"
cat "{{.ManagementDirectory}}/cmd.err" >&2
`))
)

const (
	// Designated exit codes for known states of command execution. Please avoid
	// MODIFYING any of these values, since any in-progress command executions
	// have been launched with these values and semantics.
	exitCodeOkay                              = 0
	exitCodeCommandStillRunning               = 10
	exitCodeUserNotInGroup                    = 20
	exitCodeManagementDirectoryAlreadyExists  = 21
	exitCodeManagementDirectoryCreationFailed = 22 // Fallback for mkdir -p failures not caught by the writability pre-check (e.g., disk full, read-only filesystem).
	exitCodeCommandProcessAborted             = 23
	exitCodeParentDirectoryNotWritable        = 24
)

// Sentinel errors for the terminal states the launch script reports. Callers
// map these onto their own retry policy.
var (
	ErrCommandStillRunning               = errors.New("command is still running")
	ErrInvalidConfiguration              = errors.New("invalid configuration")
	ErrUserNotInGroup                    = errors.New("user not in group")
	ErrManagementDirectoryAlreadyExists  = errors.New("management directory already exists")
	ErrManagementDirectoryCreationFailed = errors.New("management directory creation failed")
	ErrCommandProcessAborted             = errors.New("command process aborted")
	ErrParentDirectoryNotWritable        = errors.New("parent directory not writable by current user")
)

const (
	maxBashExecutorAttempts = 3
	groupCheckAttempts      = 3
	groupCheckRetryInterval = 5 * time.Second
)

var exitCodeToError = map[int]func(config Config) error{
	// For normal retrying.
	exitCodeCommandStillRunning: func(config Config) error {
		return ErrCommandStillRunning
	},
	// Terminal failure states that likely shouldn't be retried.
	exitCodeUserNotInGroup: func(config Config) error {
		return fmt.Errorf("user not in %s group: %w", config.GroupName, ErrUserNotInGroup)
	},
	exitCodeManagementDirectoryAlreadyExists: func(config Config) error {
		return fmt.Errorf("management directory %s already exists: %w", config.ManagementDirectory, ErrManagementDirectoryAlreadyExists)
	},
	exitCodeManagementDirectoryCreationFailed: func(config Config) error {
		return fmt.Errorf("failed to create management directory %s: %w", config.ManagementDirectory, ErrManagementDirectoryCreationFailed)
	},
	exitCodeCommandProcessAborted: func(config Config) error {
		return ErrCommandProcessAborted
	},
	exitCodeParentDirectoryNotWritable: func(config Config) error {
		return fmt.Errorf("a parent directory of %s exists but is not writable by the current user (may be owned by a previous service account) — remove it or update ExecutionManagementDirectory config: %w", config.ManagementDirectory, ErrParentDirectoryNotWritable)
	},
}

// ExecuteIdempotently launches the command if its management directory holds no
// launch yet, and otherwise reports on the launch already there. It returns
// ErrCommandStillRunning while the command has not exited.
func (e *Executor) ExecuteIdempotently(ctx context.Context, config Config) (*Result, error) {
	if config.ManagementDirectory == "" {
		return nil, fmt.Errorf("management directory is required: %w", ErrInvalidConfiguration)
	}
	if config.Command == "" {
		return nil, fmt.Errorf("command is required: %w", ErrInvalidConfiguration)
	}
	if err := validateCommandBody(config.Command); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfiguration, err)
	}
	env, err := prepareBashEnvironment(config.Env)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfiguration, err)
	}
	if validateErr := e.validate(); validateErr != nil {
		return nil, validateErr
	}

	templateData := bashTemplateData{
		ManagementDirectory:            config.ManagementDirectory,
		GroupName:                      config.GroupName,
		Command:                        config.Command,
		Env:                            env,
		GroupCheckAttempts:             groupCheckAttempts,
		GroupCheckRetryIntervalSeconds: int(groupCheckRetryInterval / time.Second),
		ExitCode: map[string]int{
			"CommandStillRunning":               exitCodeCommandStillRunning,
			"UserNotInGroup":                    exitCodeUserNotInGroup,
			"ManagementDirectoryAlreadyExists":  exitCodeManagementDirectoryAlreadyExists,
			"ManagementDirectoryCreationFailed": exitCodeManagementDirectoryCreationFailed,
			"CommandProcessAborted":             exitCodeCommandProcessAborted,
			"ParentDirectoryNotWritable":        exitCodeParentDirectoryNotWritable,
		},
		InitialWaitSeconds: max(config.InitialWaitSeconds, 1), // Don't wait for less than 1 second.
	}
	var result *Result

	// Launch the command idempotently.
	for range maxBashExecutorAttempts {
		launchData := templateData
		result, err = e.executeCommandThroughStdin(ctx, func(writer io.Writer) error {
			return writeLaunchCommand(writer, launchData)
		})
		if err == nil || ctx.Err() != nil {
			break
		}
		if waitErr := waitForContext(ctx, e.RetryWait); waitErr != nil {
			break
		}
	}
	templateData.Env = nil
	if err != nil {
		return nil, fmt.Errorf("failed to launch command idempotently after %d attempts: %w", maxBashExecutorAttempts, err)
	}

	if result.ExitCode != exitCodeOkay {
		wrapErrFn, ok := exitCodeToError[result.ExitCode]
		if !ok {
			stderr := strings.TrimSpace(result.Stderr)
			if stderr == "" {
				stderr = "(no stderr output)"
			}
			msg := fmt.Sprintf(
				"command to launch idempotently failed with unknown exit code %d (stderr: %s)",
				result.ExitCode, stderr,
			)
			if result.ExitCode == 255 {
				msg += " — verify that the service account has SSH access to this host"
			}
			return nil, errors.New(msg)
		}
		return nil, wrapErrFn(config)
	}
	cmdExitCode, err := strconv.Atoi(strings.TrimSpace(result.Stdout))
	if err != nil {
		return nil, fmt.Errorf("failed to parse command exit code from stdout %s: %w", result.Stdout, err)
	}

	// Extract the stdout and stderr from the execution management directory.
	for range maxBashExecutorAttempts {
		result, err = e.executeCommandThroughStdin(ctx, func(writer io.Writer) error {
			return extractCommandOutputTemplate.Execute(writer, templateData)
		})
		if err == nil || ctx.Err() != nil {
			break
		}
		if waitErr := waitForContext(ctx, e.RetryWait); waitErr != nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to extract command output after %d attempts: %w", maxBashExecutorAttempts, err)
	}
	if result.ExitCode != exitCodeOkay {
		return nil, fmt.Errorf("command to extract output exited with non-zero exit code %d", result.ExitCode)
	}

	return &Result{
		ExitCode: cmdExitCode,
		Stdout:   result.Stdout,
		Stderr:   result.Stderr,
	}, nil
}

func waitForContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()

	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type bashTemplateData struct {
	ManagementDirectory string
	GroupName           string
	// GroupWrapper is the shell prefix that takes the detached script as its
	// single quoted argument. With a service group it is "sg <group> -c", which
	// sets the primary group so another login in that group can reattach to the
	// run. Deployments with a single SSH identity leave the group empty and get
	// "bash -c", because file ownership already matches. writeLaunchCommand
	// derives it from GroupName so the two cannot disagree.
	GroupWrapper                   string
	Command                        string
	Env                            []bashEnvironment
	ExitCode                       map[string]int
	InitialWaitSeconds             int
	GroupCheckAttempts             int
	GroupCheckRetryIntervalSeconds int
}

type bashEnvironment struct {
	Name  string
	Value string
}

var environmentVariableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func prepareBashEnvironment(environment map[string]string) ([]bashEnvironment, error) {
	names := make([]string, 0, len(environment))
	for name := range environment {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		if !environmentVariableName.MatchString(name) {
			return nil, fmt.Errorf("invalid environment variable name %q", name)
		}
	}
	for _, name := range names {
		if strings.IndexByte(environment[name], 0) >= 0 {
			return nil, fmt.Errorf("environment variable %q contains NUL", name)
		}
	}

	prepared := make([]bashEnvironment, 0, len(names))
	for _, name := range names {
		prepared = append(prepared, bashEnvironment{Name: name, Value: environment[name]})
	}
	return prepared, nil
}

func groupWrapper(groupName string) string {
	if groupName == "" {
		return "bash -c"
	}
	return "sg " + shellquote.Quote(groupName) + " -c"
}

func validateCommandBody(command string) error {
	// Bash discards NUL bytes while reading scripts, which can create a delimiter
	// line that was not present in the original input.
	if strings.IndexByte(command, 0) >= 0 {
		return errors.New("command contains NUL")
	}
	// Argument quoting is interpreted only after the outer shell reads the heredoc.
	for line := range strings.SplitSeq(command, "\n") {
		if line == commandBodyDelimiter {
			return errors.New("command contains SSH heredoc delimiter")
		}
	}
	return nil
}

func writeLaunchCommand(writer io.Writer, data bashTemplateData) error {
	data.GroupWrapper = groupWrapper(data.GroupName)
	if err := launchCommandIdempotentlyPrefixTemplate.Execute(writer, data); err != nil {
		return fmt.Errorf("rendering command prefix: %w", err)
	}

	buffer := make([]byte, 32*1024)
	for _, variable := range data.Env {
		if _, err := io.WriteString(writer, `
if ! _maestro_environment_decoded="$(printf '%s' '`); err != nil {
			return fmt.Errorf("rendering environment decoder: %w", err)
		}
		encoder := base64.NewEncoder(base64.StdEncoding, writer)
		value := variable.Value
		for len(value) > 0 {
			count := copy(buffer, value)
			if _, err := encoder.Write(buffer[:count]); err != nil {
				return fmt.Errorf("encoding environment variable %q: %w", variable.Name, err)
			}
			value = value[count:]
		}
		if err := encoder.Close(); err != nil {
			return fmt.Errorf("finishing environment variable %q: %w", variable.Name, err)
		}
		if _, err := io.WriteString(writer, `' | base64 -d && printf x)"; then
	unset _maestro_environment_decoded
	set --
	printf '%s\n' 'failed to decode command environment' >&2
	exit 1
fi
set -- "$@" "${_maestro_environment_decoded%x}"
`); err != nil {
			return fmt.Errorf("rendering environment decoder: %w", err)
		}
	}

	if _, err := io.WriteString(writer, `unset _maestro_environment_decoded
# Export only after every decode succeeds so caller-controlled variables cannot
# change decoder lookup or process behavior.
`); err != nil {
		return fmt.Errorf("rendering environment exports: %w", err)
	}
	for index, variable := range data.Env {
		if _, err := fmt.Fprintf(writer, "\nexport -- \"%s=${%d}\"\n", variable.Name, index+1); err != nil {
			return fmt.Errorf("rendering environment export: %w", err)
		}
	}

	if err := launchCommandIdempotentlySuffixTemplate.Execute(writer, data); err != nil {
		return fmt.Errorf("rendering command suffix: %w", err)
	}
	return nil
}

func (e *Executor) executeCommandThroughStdin(ctx context.Context, writeCommand func(io.Writer) error) (*Result, error) {
	session, err := e.Client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("failed to create SSH session: %w", err)
	}
	defer session.Close()

	// Handle stdin using an explicit pipe for better EOF control
	stdinPipe, err := session.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create stdin pipe: %w", err)
	}

	// Render the templated command into the stdin pipe.
	go func() {
		defer func() {
			if closeErr := stdinPipe.Close(); closeErr != nil {
				e.Logger.Error("Failed to close stdin pipe", "error", closeErr)
			}
		}()

		e.Logger.Debug("Starting stdin pipe copy")
		if execErr := writeCommand(stdinPipe); execErr != nil {
			e.Logger.Error("Error writing command into stdin pipe", "error", execErr)
		}
		e.Logger.Debug("Finished stdin pipe copy")
	}()

	stdoutBuf := &strings.Builder{}
	session.Stdout = stdoutBuf
	stderrBuf := &strings.Builder{}
	session.Stderr = stderrBuf

	// Run in a goroutine so we can return immediately on context cancellation.
	// session.Close() alone doesn't reliably unblock session.Run() because the
	// remote process may continue running until it exits naturally.
	type runResult struct{ err error }
	resultCh := make(chan runResult, 1)
	go func() {
		resultCh <- runResult{err: session.Run("bash -s")}
	}()

	select {
	case r := <-resultCh:
		exitCode := 0
		if r.err != nil {
			if exitErr, ok := r.err.(*ssh.ExitError); ok {
				exitCode = exitErr.ExitStatus()
			} else {
				return nil, fmt.Errorf("failed to run 'bash -s' over SSH: %w", r.err)
			}
		}
		return &Result{
			ExitCode: exitCode,
			Stdout:   stdoutBuf.String(),
			Stderr:   stderrBuf.String(),
		}, nil
	case <-ctx.Done():
		session.Close()
		return nil, fmt.Errorf("SSH session timed out while running 'bash -s': %w", ctx.Err())
	}
}

// ExecuteDirectly runs command over a single SSH session and returns its
// output. It performs no launch bookkeeping, so callers use it for short
// probes such as the cancellation cleanup.
func (e *Executor) ExecuteDirectly(ctx context.Context, command string) (*Result, error) {
	if err := e.validate(); err != nil {
		return nil, err
	}
	session, err := e.Client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("failed to create SSH session: %w", err)
	}
	defer session.Close()

	stdoutBuf := &strings.Builder{}
	session.Stdout = stdoutBuf
	stderrBuf := &strings.Builder{}
	session.Stderr = stderrBuf

	// Run in a goroutine so we can return immediately on context cancellation.
	// session.Close() alone doesn't reliably unblock session.Run() because the
	// remote process may continue running until it exits naturally.
	type runResult struct{ err error }
	resultCh := make(chan runResult, 1)
	go func() {
		resultCh <- runResult{err: session.Run(command)}
	}()

	select {
	case r := <-resultCh:
		exitCode := 0
		if r.err != nil {
			if exitErr, ok := r.err.(*ssh.ExitError); ok {
				exitCode = exitErr.ExitStatus()
			} else {
				return nil, fmt.Errorf("failed to run command '%s' over SSH: %w", command, r.err)
			}
		}
		return &Result{
			ExitCode: exitCode,
			Stdout:   stdoutBuf.String(),
			Stderr:   stderrBuf.String(),
		}, nil
	case <-ctx.Done():
		session.Close()
		return nil, fmt.Errorf("SSH session timed out while running command '%s': %w", command, ctx.Err())
	}
}
