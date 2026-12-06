// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// The simulator runs every command the way bash -c would, with
// mvdan.cc/sh/v3/interp. Each simple command bash would run reaches the
// cluster as its own event, by the argv bash would pass, except:
//
//   - a filter from hostFilters that names no file runs as the host program,
//     so pipelines into it print what they print on a node
//   - bash or sh with -c or -s, behind any of shellWrappers, runs its script
//     in a child runner
//   - tee copies its input to its output and writes no file
//
// Nothing reaches the host disk but the FIFOs of process substitutions:
// redirects that write are discarded, a redirect that reads is answered by the
// cluster as `cat PATH`, file tests in [[ ]] see no file, and globs match
// nothing and stay as written.

// shellPath is the PATH of a login shell on a node.
const shellPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// renamedBuiltin prefixes a builtin's name so interp runs it as a command that
// reaches the cluster instead of as the builtin. No shell word holds a NUL.
const renamedBuiltin = "\x00"

// shellEnvironment is the environment a node gives user's login shell, with
// exports from the caller set on top, as NAME=VALUE pairs.
func shellEnvironment(user string, exports []string) []string {
	home := "/home/" + user
	return append([]string{
		"HOME=" + home,
		"USER=" + user,
		"LOGNAME=" + user,
		"SHELL=/bin/bash",
		"PATH=" + shellPath,
	}, exports...)
}

// shellRun is one SSH command: every runner it starts shares its node,
// renderer selector and process substitutions.
type shellRun struct {
	handler  *ClusterCommandHandler
	nodeID   string
	selector RendererSelector
	home     string

	mu sync.Mutex
	// fifos are the process substitution paths the command's words named
	fifos []string
}

// runShell runs command on nodeID with env, a list of NAME=VALUE pairs that
// sets HOME.
func (h *ClusterCommandHandler) runShell(nodeID, command string, env []string, selector RendererSelector) *CommandResult {
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "bash")
	if err != nil {
		return &CommandResult{Stderr: "mcs: syntax error: " + err.Error() + "\n", ExitCode: 2}
	}
	environ := expand.ListEnviron(env...)
	run := &shellRun{handler: h, nodeID: nodeID, selector: selector, home: environ.Get("HOME").String()}
	var stdout, stderr lockedBuffer
	code := run.run(context.Background(), file, environ, nil, &stdout, &stderr, nil)
	run.releaseFIFOs()
	return &CommandResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: code}
}

// run runs file in a new runner and returns its exit status. options are set
// flags such as -e or -o pipefail; params are the positional parameters.
func (s *shellRun) run(ctx context.Context, file *syntax.File, env expand.Environ, stdin io.Reader, stdout, stderr io.Writer, args []string) int {
	runner, err := interp.New(
		interp.Env(env),
		interp.StdIO(stdin, stdout, stderr),
		interp.Params(args...),
		interp.CallHandler(s.call),
		interp.ExecHandlers(func(interp.ExecHandlerFunc) interp.ExecHandlerFunc { return s.exec }),
		interp.OpenHandler(s.open),
		interp.ReadDirHandler2(func(context.Context, string) ([]fs.DirEntry, error) { return nil, nil }),
		interp.StatHandler(func(_ context.Context, name string, _ bool) (fs.FileInfo, error) {
			return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
		}),
		interp.AccessHandler(func(_ context.Context, name string, _ interp.AccessMode) error {
			return &fs.PathError{Op: "access", Path: name, Err: fs.ErrNotExist}
		}),
	)
	if err != nil {
		fmt.Fprintf(stderr, "mcs: %v\n", err)
		return 2
	}
	// Set directly: the Dir option would stat the path on the host
	runner.Dir = s.home
	return exitCode(runner.Run(ctx, file), stderr)
}

// exitCode is the status of err, a runner's or an exec handler's result.
func exitCode(err error, stderr io.Writer) int {
	if err == nil {
		return 0
	}
	if status, ok := errors.AsType[interp.ExitStatus](err); ok {
		return int(status)
	}
	fmt.Fprintf(stderr, "mcs: %v\n", err)
	return 1
}

// call renames the builtins whose answer depends on the node, so they reach
// the cluster: cd, type, command -v and -V, and test or [ with a file test.
// Every other builtin runs in interp, trap with only the signals it handles.
func (s *shellRun) call(_ context.Context, args []string) ([]string, error) {
	s.noteFIFOs(args)
	rename := false
	switch args[0] {
	case "trap":
		return trapArgs(args), nil
	case "cd", "type":
		rename = true
	case "command":
		rename = len(args) > 1 && (args[1] == "-v" || args[1] == "-V")
	case "test":
		rename = usesFileTest(args[1:])
	case "[":
		rename = len(args) > 1 && args[len(args)-1] == "]" && usesFileTest(args[1:len(args)-1])
	}
	if !rename {
		return args, nil
	}
	renamed := slices.Clone(args)
	renamed[0] = renamedBuiltin + renamed[0]
	return renamed, nil
}

func (s *shellRun) exec(ctx context.Context, args []string) error {
	hc := interp.HandlerCtx(ctx)
	if name, ok := strings.CutPrefix(args[0], renamedBuiltin); ok {
		return s.command(hc, append([]string{name}, args[1:]...))
	}
	inner, assigns := unwrap(args)
	if len(inner) > 0 {
		if shell, ok := parseShell(inner); ok {
			return s.shell(ctx, hc, shell, assigns)
		}
		if path.Base(inner[0]) == "tee" {
			if hc.Stdin != nil {
				if _, err := io.Copy(hc.Stdout, hc.Stdin); err != nil {
					return interp.ExitStatus(1)
				}
			}
			return nil
		}
	}
	if hostFilter(args) {
		return s.filter(ctx, hc, args)
	}
	return s.command(hc, args)
}

// command runs args on the node as one cluster event.
func (s *shellRun) command(hc interp.HandlerContext, args []string) error {
	result := s.handler.handleSingle(s.nodeID, commandText(args), s.selector)
	io.WriteString(hc.Stdout, result.Stdout)
	io.WriteString(hc.Stderr, result.Stderr)
	if result.ExitCode != 0 {
		return interp.ExitStatus(uint8(result.ExitCode))
	}
	return nil
}

// filter runs a host filter with the command's standard streams.
func (s *shellRun) filter(ctx context.Context, hc interp.HandlerContext, args []string) error {
	program, err := exec.LookPath(args[0])
	if err != nil {
		fmt.Fprintf(hc.Stderr, "%s: command not found\n", args[0])
		return interp.ExitStatus(127)
	}
	cmd := exec.CommandContext(ctx, program, args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = hc.Stdin, hc.Stdout, hc.Stderr
	cmd.Env = exported(hc.Env)
	err = cmd.Run()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return interp.ExitStatus(uint8(exitErr.ExitCode()))
	}
	if err != nil {
		fmt.Fprintf(hc.Stderr, "%s: %v\n", args[0], err)
		return interp.ExitStatus(126)
	}
	return nil
}

// shell runs a bash or sh -c or -s script in a child runner that gets the
// exported environment, as a child process would.
func (s *shellRun) shell(ctx context.Context, hc interp.HandlerContext, shell shellInvocation, assigns []string) error {
	script := shell.script
	if shell.stdin {
		if hc.Stdin == nil {
			return nil
		}
		input, err := io.ReadAll(hc.Stdin)
		if err != nil {
			return interp.ExitStatus(1)
		}
		script = string(input)
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(script), shell.name)
	if err != nil {
		fmt.Fprintf(hc.Stderr, "%s: syntax error: %v\n", shell.name, err)
		return interp.ExitStatus(2)
	}
	env := expand.ListEnviron(append(exported(hc.Env), assigns...)...)
	args := append(slices.Clone(shell.options), "--")
	args = append(args, shell.params...)
	code := s.run(ctx, file, env, hc.Stdin, hc.Stdout, hc.Stderr, args)
	if code != 0 {
		return interp.ExitStatus(uint8(code))
	}
	return nil
}

// open discards writes and answers a read with what `cat PATH` prints on the
// node. The FIFOs of process substitutions never reach it.
func (s *shellRun) open(_ context.Context, name string, flag int, _ os.FileMode) (io.ReadWriteCloser, error) {
	if flag&(os.O_WRONLY|os.O_RDWR) != 0 || name == os.DevNull {
		return discardFile{Reader: strings.NewReader("")}, nil
	}
	result := s.handler.handleSingle(s.nodeID, commandText([]string{"cat", name}), s.selector)
	if result.ExitCode != 0 {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return discardFile{Reader: strings.NewReader(result.Stdout)}, nil
}

// quotedWordChars are the characters the cluster's readers of a command's
// text take to end a bare word.
const quotedWordChars = " \t\n\f\r\v\"'"

// wordEscaper escapes the characters that keep their meaning in a bash double
// quoted string, which the cluster's reason reader undoes.
var wordEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")

// commandText is the text the cluster reads for args: the words joined by
// spaces, each bare unless it holds whitespace or a quote. Such a word is
// double quoted, after its name= when it has one, the way the Slurm module
// writes a reason.
func commandText(args []string) string {
	words := make([]string, len(args))
	for i, word := range args {
		quoteAt := strings.IndexAny(word, quotedWordChars)
		if quoteAt < 0 {
			words[i] = word
			continue
		}
		name := ""
		if equals := strings.IndexByte(word, '='); equals > 0 && equals < quoteAt {
			name, word = word[:equals+1], word[equals+1:]
		}
		words[i] = name + `"` + wordEscaper.Replace(word) + `"`
	}
	return strings.Join(words, " ")
}

// trapArgs keeps only the EXIT and ERR signals of a trap that sets or resets
// them, the signals interp handles. No other signal reaches a simulated shell,
// so a trap on them does nothing, where interp would reject them.
func trapArgs(args []string) []string {
	words := args[1:]
	if len(words) > 0 && words[0] == "--" {
		words = words[1:]
	}
	if len(words) == 0 || len(words[0]) > 1 && strings.HasPrefix(words[0], "-") {
		return args
	}
	kept := []string{"trap"}
	signals := words
	if len(words) > 1 {
		kept = append(kept, words[0])
		signals = words[1:]
	}
	handled := false
	for _, signal := range signals {
		switch strings.TrimPrefix(strings.ToUpper(signal), "SIG") {
		case "EXIT", "0":
			kept, handled = append(kept, "EXIT"), true
		case "ERR":
			kept, handled = append(kept, "ERR"), true
		}
	}
	if !handled {
		return []string{":"}
	}
	return kept
}

// noteFIFOs records the process substitution paths among args. Only a word
// can name one, and every word passes the call handler.
func (s *shellRun) noteFIFOs(args []string) {
	for _, arg := range args {
		dir, name := filepath.Split(arg)
		if strings.HasPrefix(name, "sh-interp-") && filepath.IsAbs(dir) {
			s.mu.Lock()
			s.fifos = append(s.fifos, arg)
			s.mu.Unlock()
		}
	}
}

// releaseFIFOs runs each process substitution that no command opened to its
// end, as bash would. interp waits for none, and each blocks opening its end
// of the FIFO until the other end opens, then removes the FIFO when it is
// done. A held read end lets a <(...) open, and is drained of what it writes.
// A write end held across each pause lets a waiting >(...) open, and closing
// it ends that input.
func (s *shellRun) releaseFIFOs() {
	s.mu.Lock()
	fifos := s.fifos
	s.mu.Unlock()
	readEnds := make(map[string]int)
	for _, fifo := range fifos {
		info, err := os.Lstat(fifo)
		if err != nil || info.Mode()&fs.ModeNamedPipe == 0 {
			continue
		}
		// Without O_NONBLOCK, opening a read end waits for a writer
		if fd, err := syscall.Open(fifo, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0); err == nil {
			readEnds[fifo] = fd
		}
	}
	buf := make([]byte, 32<<10)
	for len(readEnds) > 0 {
		var writeEnds []int
		for fifo, fd := range readEnds {
			if w, err := syscall.Open(fifo, syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0); err == nil {
				writeEnds = append(writeEnds, w)
			}
			for {
				if n, err := syscall.Read(fd, buf); n <= 0 || err != nil {
					break
				}
			}
		}
		time.Sleep(time.Millisecond)
		for _, w := range writeEnds {
			syscall.Close(w)
		}
		for fifo, fd := range readEnds {
			if _, err := os.Lstat(fifo); err != nil {
				syscall.Close(fd)
				delete(readEnds, fifo)
			}
		}
	}
}

// exported is env's exported variables as NAME=VALUE pairs.
func exported(env expand.Environ) []string {
	var pairs []string
	for name, variable := range env.Each {
		if variable.Exported && variable.IsSet() {
			pairs = append(pairs, name+"="+variable.String())
		}
	}
	return pairs
}

// shellWrappers run their command in the same session, so a shell behind them
// still runs its script here.
var shellWrappers = map[string]struct {
	// valued are the short options that take the next word as their value
	valued string
	// operands are the words that precede the command, such as a duration
	operands int
}{
	"sudo":    {valued: "CDghpRrTtUu"},
	"timeout": {valued: "ks", operands: 1},
	"setsid":  {},
	"nohup":   {},
	"env":     {valued: "CSu"},
}

// unwrap skips shellWrappers and returns the command they run, with the
// NAME=VALUE pairs env or sudo set for it.
func unwrap(args []string) ([]string, []string) {
	var assigns []string
	for len(args) > 0 {
		wrapper, ok := shellWrappers[path.Base(args[0])]
		if !ok {
			return args, assigns
		}
		i := 1
		for i < len(args) {
			word := args[i]
			if word == "--" {
				i++
				break
			}
			if !strings.HasPrefix(word, "-") || word == "-" {
				break
			}
			i++
			if strings.HasPrefix(word, "--") {
				continue
			}
			if takesNextWord(word, wrapper.valued) {
				i++
			}
		}
		for i < len(args) && strings.Contains(args[i], "=") && !strings.HasPrefix(args[i], "=") {
			assigns = append(assigns, args[i])
			i++
		}
		i += wrapper.operands
		if i > len(args) {
			i = len(args)
		}
		args = args[i:]
	}
	return args, assigns
}

// takesNextWord reports whether the short option cluster word ends in an
// option from valued, whose value is then the next word. A valued option
// earlier in the cluster takes the rest of the word as its value.
func takesNextWord(word, valued string) bool {
	for j := 1; j < len(word); j++ {
		if strings.IndexByte(valued, word[j]) >= 0 {
			return j == len(word)-1
		}
	}
	return false
}

type shellInvocation struct {
	name string
	// script is the -c script; stdin reads it from standard input instead
	script string
	stdin  bool
	// options are the set flags the shell was given
	options []string
	params  []string
}

// parseShell reads a bash or sh invocation that runs a script from -c or
// -s. Any other invocation, such as running a script file, is not a shell
// the simulator runs.
func parseShell(args []string) (shellInvocation, bool) {
	name := path.Base(args[0])
	if name != "bash" && name != "sh" {
		return shellInvocation{}, false
	}
	shell := shellInvocation{name: name}
	command := false
	i := 1
	for ; i < len(args); i++ {
		word := args[i]
		if word == "--" || word == "-" {
			i++
			break
		}
		if strings.HasPrefix(word, "--") {
			continue
		}
		if !strings.HasPrefix(word, "-") && !strings.HasPrefix(word, "+") {
			break
		}
		named := false
		for _, flag := range word[1:] {
			switch {
			case flag == 'c':
				command = true
			case flag == 's':
				shell.stdin = true
			case flag == 'o':
				named = true
			case strings.ContainsRune("aefnuvx", flag):
				shell.options = append(shell.options, word[:1]+string(flag))
			}
		}
		// -o takes the option name from the next word
		if named && i+1 < len(args) {
			i++
			if posixOption(args[i]) {
				shell.options = append(shell.options, word[:1]+"o", args[i])
			}
		}
	}
	rest := args[i:]
	switch {
	case command:
		if len(rest) == 0 {
			return shellInvocation{}, false
		}
		shell.script, shell.stdin = rest[0], false
		rest = rest[1:]
		if len(rest) > 0 {
			shell.name, rest = rest[0], rest[1:]
		}
	case !shell.stdin:
		return shellInvocation{}, false
	}
	shell.params = rest
	return shell, true
}

func posixOption(name string) bool {
	switch name {
	case "allexport", "errexit", "noexec", "noglob", "nounset", "pipefail", "xtrace":
		return true
	}
	return false
}

// hostFilters are the text filters that run as host programs when they name
// no file.
var hostFilters = map[string]bool{
	"grep": true, "head": true, "tail": true, "awk": true, "sed": true, "tr": true,
	"cut": true, "wc": true, "sort": true, "base64": true, "gzip": true,
}

// filterOptionValues are the short options that take the next word as their
// value. fileOptions name a file with that value, so the filter reads or
// writes one.
var (
	filterOptionValues = map[string]string{
		"grep": "ABCDdefmX", "head": "cn", "tail": "cns", "awk": "Ffv", "sed": "efl",
		"cut": "bcdf", "sort": "kSoTt", "base64": "w", "gzip": "S",
	}
	fileOptions = map[string]string{"grep": "f", "awk": "f", "sed": "f", "sort": "oT"}
)

// hostFilter reports whether args is a filter from hostFilters that names no
// file: grep, sed and awk take their first operand as the pattern or program
// unless -e or -f gives it, tr takes no file, and the other filters read every
// operand as a file. A recursive grep reads the directory.
func hostFilter(args []string) bool {
	name := args[0]
	if !hostFilters[name] {
		return false
	}
	valued := filterOptionValues[name]
	var operands []string
	patternGiven := false
	for i := 1; i < len(args); i++ {
		word := args[i]
		if word == "--" {
			operands = append(operands, args[i+1:]...)
			break
		}
		if isNumberOption(name, word) {
			continue
		}
		if !strings.HasPrefix(word, "-") || word == "-" {
			operands = append(operands, word)
			continue
		}
		if strings.HasPrefix(word, "--") {
			long, _, _ := strings.Cut(word, "=")
			switch long {
			case "--file", "--files0-from", "--output", "--temporary-directory", "--recursive", "--dereference-recursive", "--in-place":
				return false
			case "--regexp", "--expression":
				patternGiven = true
			}
			continue
		}
		for j := 1; j < len(word); j++ {
			flag := word[j]
			if name == "grep" && (flag == 'r' || flag == 'R') || name == "sed" && flag == 'i' {
				return false
			}
			if strings.IndexByte(valued, flag) < 0 {
				continue
			}
			if strings.IndexByte(fileOptions[name], flag) >= 0 {
				return false
			}
			if flag == 'e' && (name == "grep" || name == "sed") {
				patternGiven = true
			}
			if j == len(word)-1 {
				i++
			}
			break
		}
	}
	switch name {
	case "tr":
		return true
	case "grep", "sed", "awk":
		if !patternGiven && len(operands) > 0 {
			operands = operands[1:]
		}
	}
	for _, operand := range operands {
		if operand != "-" {
			return false
		}
	}
	return true
}

// isNumberOption is head or tail's -N count, such as head -1.
func isNumberOption(name, word string) bool {
	if name != "head" && name != "tail" || len(word) < 2 {
		return false
	}
	return strings.Trim(word[1:], "0123456789") == ""
}

// usesFileTest reports whether a test builtin's expression uses a file test,
// reading the arguments the way the test builtin does.
func usesFileTest(args []string) bool {
	parser := testScan{rest: args}
	parser.next()
	parser.classic(false)
	return parser.file
}

// testScan follows the grammar of interp's classic test parser and records
// whether any operator it reads tests a file.
type testScan struct {
	rest []string
	val  string
	eof  bool
	file bool
}

func (p *testScan) next() {
	if p.eof || len(p.rest) == 0 {
		p.eof, p.val = true, ""
		return
	}
	p.val, p.rest = p.rest[0], p.rest[1:]
}

func (p *testScan) classic(pastAndOr bool) bool {
	var left bool
	if pastAndOr {
		left = p.base()
	} else {
		left = p.classic(true)
	}
	if !left || p.eof || p.val == ")" {
		return left
	}
	op := p.val
	if !testBinaryOperators[op] {
		p.eof = true
		return false
	}
	p.next()
	switch op {
	case "-a", "-o":
		p.classic(false)
	case "-nt", "-ot", "-ef":
		p.file = true
		p.next()
	default:
		p.next()
	}
	return true
}

func (p *testScan) base() bool {
	if p.eof || p.val == ")" {
		return false
	}
	switch op := p.val; {
	case op == "!":
		p.next()
		return p.classic(false)
	case op == "(":
		p.next()
		p.classic(false)
		p.next()
		return true
	case testUnaryOperators[op]:
		p.next()
		if p.eof {
			// [ -e ] tests the word -e
			return true
		}
		p.file = p.file || testFileOperators[op]
		p.next()
		return true
	default:
		p.next()
		return true
	}
}

var (
	testFileOperators  = setOf("-e", "-a", "-f", "-d", "-c", "-b", "-p", "-S", "-L", "-h", "-k", "-g", "-u", "-G", "-O", "-N", "-r", "-w", "-x", "-s")
	testUnaryOperators = setOf("-e", "-a", "-f", "-d", "-c", "-b", "-p", "-S", "-L", "-h", "-k", "-g", "-u", "-G", "-O", "-N", "-r", "-w", "-x", "-s",
		"-t", "-z", "-n", "-o", "-v", "-R")
	testBinaryOperators = setOf("-a", "-o", "==", "=", "!=", "-nt", "-ot", "-ef", "-eq", "-ne", "-le", "-ge", "-lt", "-gt")
)

func setOf(values ...string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

// discardFile reads from Reader and discards writes.
type discardFile struct{ io.Reader }

func (discardFile) Write(p []byte) (int, error) { return len(p), nil }
func (discardFile) Close() error                { return nil }

// lockedBuffer is written by a process substitution that may outlive the run.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
