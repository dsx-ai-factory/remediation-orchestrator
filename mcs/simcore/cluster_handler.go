// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

// ControlNode is the target the Slurm control node's commands arrive under.
const ControlNode = mcs.ControlNodeName

// ClusterCommandHandler resolves bridge commands against an MCS cluster.
type ClusterCommandHandler struct {
	cluster *mcs.ClusterState
}

// RendererSelector limits snapshot copying to the renderer needed by an executed
// primitive. The command retains its original quoting. A nil renderer uses the
// normal Go path without a snapshot; nil node IDs include all nodes, while an
// empty slice includes only the command node through RenderContext.Node.
type RendererSelector func(command string) (mcs.RendererFunc, []string)

// NewClusterCommandHandler returns a handler that runs commands on cluster.
func NewClusterCommandHandler(cluster *mcs.ClusterState) *ClusterCommandHandler {
	return &ClusterCommandHandler{cluster: cluster}
}

// HandleCommand runs command on the node whose ID or serial is nodeID. The
// bridge's default targets and the Slurm control node run on the first node as
// control commands. A script of grouped steps runs step by step through the same
// path; see runScript
func (h *ClusterCommandHandler) HandleCommand(nodeID, command string) *CommandResult {
	return h.HandleCommandWithRendererSelector(nodeID, command, nil)
}

// HandleCommandWithRendererSelector chooses a snapshot scope before each
// primitive's effects so unrelated commands cannot expand its snapshot. Custom
// renderers see completed effects; declining one never repeats them. Grouped
// scripts preserve shell control flow and select only primitives they execute.
// The selector sees the command as sent; the classifier, renderers and
// callbacks see its canonical text. Text that does not parse fails with exit 2
// and runs nothing, as bash fails it.
func (h *ClusterCommandHandler) HandleCommandWithRendererSelector(nodeID, command string, selector RendererSelector) *CommandResult {
	parsed, err := parseCommand(command)
	if err != nil {
		return &CommandResult{Stderr: "mcs: unsupported script: " + err.Error() + "\n", ExitCode: 2}
	}
	if parsed.isGroupScript() {
		return h.runScript(nodeID, parsed, selector)
	}
	canonical := command
	if text, err := parsed.canonical(); err == nil {
		canonical = text
	}
	var renderer mcs.RendererFunc
	var snapshotNodeIDs []string
	if selector != nil {
		renderer, snapshotNodeIDs = selector(command)
	}
	return h.handleSingleWithRenderer(nodeID, canonical, renderer, snapshotNodeIDs...)
}

func (h *ClusterCommandHandler) handleSingleWithRenderer(nodeID, command string, renderer mcs.RendererFunc, snapshotNodeIDs ...string) *CommandResult {
	control := isDefaultBridgeNode(nodeID)
	if control {
		if fallbackNodeID, ok := h.cluster.FirstNodeID(); ok {
			nodeID = fallbackNodeID
		}
	} else if resolvedNodeID, ok := h.cluster.ResolveNodeID(nodeID); ok {
		nodeID = resolvedNodeID
	}
	event := mcs.ClassifySSHCommand(nodeID, command)
	event.Control = control
	response, err := h.cluster.ResolveEventWithRenderer(event, renderer, snapshotNodeIDs...)
	if err != nil {
		return &CommandResult{Stderr: err.Error() + "\n", ExitCode: 1}
	}
	return &CommandResult{
		Stdout:   response.Stdout,
		Stderr:   response.Stderr,
		ExitCode: response.ExitCode,
	}
}

func isDefaultBridgeNode(nodeID string) bool {
	return nodeID == "" || nodeID == defaultTargetNode || nodeID == unknownTargetNode || nodeID == ControlNode
}

// The script executor runs exactly the grammar a composed set of scontrol updates
// uses, because classifying a whole script as one event would apply only its first
// step:
//
//	CMD >/dev/null || { A; exit N; } a gate before the first group; `exit N` ends the script
//	(                          a group; its `exit N` ends only the group
//	  CMD || { A; B; exit N; } run the braces when CMD fails
//	  CMD || echo "..."
//	)
//	echo "group ... exit=$?"   $? is the last group's exit
//	shift N                    drops the first N args; a group's shifts end with it
//
// The script is read from the same parse as the canonical text, and each command
// runs as its canonical text with the args left after the shifts so far, so a
// value is never read as part of the script. Every other command goes through
// the single-command path. Anything outside the grammar fails closed instead of
// being classified as something it is not.

// isGroupScript is true for a body with a group at its top level; any other
// command keeps the single-command path
func (c *parsedCommand) isGroupScript() bool {
	return slices.ContainsFunc(c.body, func(stmt *syntax.Stmt) bool {
		_, group := stmt.Cmd.(*syntax.Subshell)
		return group
	})
}

func (h *ClusterCommandHandler) runScript(nodeID string, script *parsedCommand, selector RendererSelector) *CommandResult {
	run := &scriptRun{handler: h, nodeID: nodeID, selector: selector, script: script, args: script.args}
	switch {
	case script.prefix != "":
		run.failure = "a script defines no functions but run"
	default:
		if err := checkStmts(script.body); err != nil {
			run.failure = err.Error()
		} else {
			run.stmts(script.body)
		}
	}
	if run.failure != "" {
		return &CommandResult{Stdout: run.stdout.String(), Stderr: run.stderr.String() + "mcs: unsupported script: " + run.failure + "\n", ExitCode: 2}
	}
	return &CommandResult{Stdout: run.stdout.String(), Stderr: run.stderr.String(), ExitCode: run.status}
}

// checkStmts refuses anything outside the grammar before any of the script runs;
// only a value the args do not hold is found while it runs
func checkStmts(stmts []*syntax.Stmt) error {
	for _, stmt := range stmts {
		if err := checkStmt(stmt); err != nil {
			return err
		}
	}
	return nil
}

func checkStmt(stmt *syntax.Stmt) error {
	call, isCall := stmt.Cmd.(*syntax.CallExpr)
	switch {
	case !plainStmt(stmt):
		return fmt.Errorf("a statement is negated or backgrounded")
	case len(stmt.Redirs) > 1 || len(stmt.Redirs) == 1 && (!isCall || !isDevNull(stmt.Redirs[0])):
		return fmt.Errorf("only a command's stdout goes to /dev/null")
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.Subshell:
		return checkStmts(cmd.Stmts)
	case *syntax.Block:
		return checkStmts(cmd.Stmts)
	case *syntax.BinaryCmd:
		if cmd.Op != syntax.OrStmt {
			return fmt.Errorf("commands are joined with %s; only || is supported", cmd.Op)
		}
		if err := checkStmt(cmd.X); err != nil {
			return err
		}
		return checkStmt(cmd.Y)
	case *syntax.CallExpr:
	default:
		return fmt.Errorf("a %T is outside the script grammar", cmd)
	}
	if len(call.Assigns) > 0 {
		return fmt.Errorf("a command sets variables")
	}
	switch call.Args[0].Lit() {
	case "exit", "shift":
		if _, err := strconv.Atoi(literalArg(call)); err != nil {
			return fmt.Errorf("%s is written `%s N`", call.Args[0].Lit(), call.Args[0].Lit())
		}
		return nil
	case "echo":
		if len(call.Args) != 2 || !echoable(call.Args[1].Parts, false) {
			return fmt.Errorf("echo takes one word that expands only $? and $n")
		}
		return nil
	}
	var err error
	syntax.Walk(call, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.CallExpr:
			if len(n.Args) > 0 && n.Args[0].Lit() == "shift" {
				err = fmt.Errorf("shift inside a command")
			}
		case *syntax.Word:
			if _, _, wordErr := wordRefs(n); wordErr != nil {
				err = wordErr
			}
		}
		return err == nil
	})
	return err
}

// echoable is true for parts that expand only $? and $n
func echoable(parts []syntax.WordPart, inDouble bool) bool {
	for _, part := range parts {
		switch part := part.(type) {
		case *syntax.Lit:
		case *syntax.SglQuoted:
			if part.Dollar {
				return false
			}
		case *syntax.DblQuoted:
			if part.Dollar || inDouble || !echoable(part.Parts, true) {
				return false
			}
		case *syntax.ParamExp:
			if part.Short && part.Param != nil && part.Param.Value == "?" {
				continue
			}
			if _, rest, ok, err := positional(part); err != nil || !ok || rest {
				return false
			}
		default:
			return false
		}
	}
	return true
}

type scriptRun struct {
	handler  *ClusterCommandHandler
	nodeID   string
	selector RendererSelector
	script   *parsedCommand
	stdout   strings.Builder
	stderr   strings.Builder
	status   int
	failure  string
	// args are the positional parameters left after the shifts so far
	args []string
}

// stmts runs stmts in order and reports whether an `exit` ended the enclosing
// group or script
func (r *scriptRun) stmts(stmts []*syntax.Stmt) bool {
	for _, stmt := range stmts {
		if r.stmt(stmt) {
			return true
		}
	}
	return false
}

func (r *scriptRun) fail(format string, args ...any) bool {
	r.failure = fmt.Sprintf(format, args...)
	return true
}

// stmt runs one statement checkStmt let through
func (r *scriptRun) stmt(stmt *syntax.Stmt) bool {
	if r.failure != "" {
		return true
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.Subshell:
		// a group is a subshell, so its shifts and its exit end with it
		args := r.args
		r.stmts(cmd.Stmts)
		r.args = args
		return r.failure != ""
	case *syntax.Block:
		return r.stmts(cmd.Stmts)
	case *syntax.BinaryCmd:
		if r.stmt(cmd.X) {
			return true
		}
		if r.status == 0 {
			return false
		}
		return r.stmt(cmd.Y)
	}
	return r.call(stmt.Cmd.(*syntax.CallExpr), len(stmt.Redirs) == 1)
}

func (r *scriptRun) call(call *syntax.CallExpr, quiet bool) bool {
	switch call.Args[0].Lit() {
	case "exit":
		r.status, _ = strconv.Atoi(literalArg(call))
		return true
	case "shift":
		count, _ := strconv.Atoi(literalArg(call))
		if count > len(r.args) {
			return r.fail("shift %d is past the %d args", count, len(r.args))
		}
		r.args = r.args[count:]
		r.status = 0
		return false
	case "echo":
		text, err := r.echoed(call.Args[1])
		if err != nil {
			return r.fail("%s", err)
		}
		if !quiet {
			r.stdout.WriteString(text + "\n")
		}
		r.status = 0
		return false
	}
	// the command runs as the script's canonical form shows it, which routes match
	var edits []edit
	if err := r.script.wordEdits(call, r.args, &edits); err != nil {
		return r.fail("%q: %s", r.script.src[offset(call.Pos()):offset(call.End())], err)
	}
	command := r.script.splice(offset(call.Pos()), offset(call.End()), edits)
	var renderer mcs.RendererFunc
	var snapshotNodeIDs []string
	if r.selector != nil {
		renderer, snapshotNodeIDs = r.selector(command)
	}
	result := r.handler.handleSingleWithRenderer(r.nodeID, command, renderer, snapshotNodeIDs...)
	if !quiet {
		r.stdout.WriteString(result.Stdout)
	}
	r.stderr.WriteString(result.Stderr)
	r.status = result.ExitCode
	return false
}

// echoed is the text of an echo's one word, with $? and each positional
// parameter read as is; checkStmt let through no other expansion
func (r *scriptRun) echoed(word *syntax.Word) (string, error) {
	var out strings.Builder
	var echo func(parts []syntax.WordPart, inDouble bool) error
	echo = func(parts []syntax.WordPart, inDouble bool) error {
		for _, part := range parts {
			switch part := part.(type) {
			case *syntax.Lit:
				out.WriteString(unescape(part.Value, inDouble))
			case *syntax.SglQuoted:
				out.WriteString(part.Value)
			case *syntax.DblQuoted:
				if err := echo(part.Parts, true); err != nil {
					return err
				}
			case *syntax.ParamExp:
				if part.Param.Value == "?" {
					out.WriteString(strconv.Itoa(r.status))
					continue
				}
				n, _, _, _ := positional(part)
				if n > len(r.args) {
					return fmt.Errorf("$%d is past the %d args", n, len(r.args))
				}
				out.WriteString(r.args[n-1])
			}
		}
		return nil
	}
	if err := echo(word.Parts, false); err != nil {
		return "", err
	}
	return out.String(), nil
}

// literalArg is the one fixed arg of a builtin, or "" when there is not exactly one
func literalArg(call *syntax.CallExpr) string {
	if len(call.Args) != 2 {
		return ""
	}
	return call.Args[1].Lit()
}

func isDevNull(redirect *syntax.Redirect) bool {
	return redirect.Op == syntax.RdrOut && redirect.N == nil && redirect.Word.Lit() == "/dev/null"
}
