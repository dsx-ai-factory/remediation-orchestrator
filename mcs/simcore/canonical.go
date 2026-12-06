// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/shellquote"
)

// A command reaches the node as fixed text plus args sent as quoted words, in one
// of three shapes: `CMD 'a' 'b'`, where the args are words of the command; `PREFIX
// run() { BODY }; run 'a' 'b'`; or a script whose first line is `set -- 'a' 'b'`.
// The simulator parses the command as bash once, reads the args as values, and
// writes each value into the text at the word that reads it, so a value is never
// read as shell.

// CanonicalCommand is a command in the form the simulator reads: the fixed text as
// sent, with each value word written as valueText writes it. A command that does
// not parse, or that reads a value it was not sent, comes back as sent.
func CanonicalCommand(command string) string {
	parsed, err := parseCommand(command)
	if err != nil {
		return command
	}
	text, err := parsed.canonical()
	if err != nil {
		return command
	}
	return text
}

// parsedCommand is a command split into the statements read as the command and
// the args sent with it
type parsedCommand struct {
	src string
	// prefix is fixed text before the run function, such as a function its body
	// calls
	prefix string
	// start and end bound the body in src
	start, end int
	body       []*syntax.Stmt
	// args are "$1" onward
	args []string
}

func parseCommand(command string) (*parsedCommand, error) {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return nil, err
	}
	stmts := file.Stmts
	// set -- 'a' 'b'\nBODY
	if len(stmts) > 0 {
		if args, ok := callArgs(stmts[0], "set", "--"); ok {
			if end := offset(stmts[0].End()); end < len(command) && command[end] == '\n' {
				return &parsedCommand{src: command, start: end + 1, end: len(command), body: stmts[1:], args: args}, nil
			}
		}
	}
	// PREFIX run() { BODY }; run 'a' 'b'
	if n := len(stmts); n >= 2 {
		if args, ok := callArgs(stmts[n-1], "run"); ok {
			if block, ok := runBody(stmts[n-2]); ok {
				start, end := offset(block.Lbrace)+1, offset(block.Rbrace)
				for start < end && strings.IndexByte(" \t\r\n", command[start]) >= 0 {
					start++
				}
				for end > start && strings.IndexByte(" \t\r\n", command[end-1]) >= 0 {
					end--
				}
				if last := len(block.Stmts) - 1; last >= 0 && block.Stmts[last].Semicolon.IsValid() && offset(block.Stmts[last].Semicolon) == end-1 {
					end--
				}
				return &parsedCommand{src: command, prefix: command[:offset(stmts[n-2].Pos())], start: start, end: end, body: block.Stmts, args: args}, nil
			}
		}
	}
	return &parsedCommand{src: command, end: len(command), body: stmts}, nil
}

// callArgs are the values of a plain call to name whose every arg after name is
// fixed text
func callArgs(stmt *syntax.Stmt, name ...string) ([]string, bool) {
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || !plainStmt(stmt) || len(stmt.Redirs) > 0 || len(call.Assigns) > 0 || len(call.Args) < len(name) {
		return nil, false
	}
	for i, word := range name {
		if call.Args[i].Lit() != word {
			return nil, false
		}
	}
	var args []string
	for _, word := range call.Args[len(name):] {
		value, ok := fixedValue(word)
		if !ok {
			return nil, false
		}
		args = append(args, value)
	}
	return args, true
}

// runBody is the body of `run() { BODY }`
func runBody(stmt *syntax.Stmt) (*syntax.Block, bool) {
	decl, ok := stmt.Cmd.(*syntax.FuncDecl)
	if !ok || !plainStmt(stmt) || len(stmt.Redirs) > 0 || decl.RsrvWord || !decl.Parens || decl.Name == nil || decl.Name.Value != "run" {
		return nil, false
	}
	block, ok := decl.Body.Cmd.(*syntax.Block)
	return block, ok && len(decl.Body.Redirs) == 0
}

func plainStmt(stmt *syntax.Stmt) bool {
	return !stmt.Negated && !stmt.Background && !stmt.Coprocess && !stmt.Disown
}

func offset(pos syntax.Pos) int {
	return int(pos.Offset())
}

// canonical is the body with each value word written in, after the prefix
func (c *parsedCommand) canonical() (string, error) {
	var edits []edit
	if _, err := c.stmtEdits(c.body, c.args, &edits); err != nil {
		return "", err
	}
	return c.prefix + c.splice(c.start, c.end, edits), nil
}

// an edit replaces src[start:end] with text
type edit struct {
	start, end int
	text       string
}

// splice is src[start:end] with edits applied
func (c *parsedCommand) splice(start, end int, edits []edit) string {
	slices.SortFunc(edits, func(a, b edit) int { return a.start - b.start })
	var out strings.Builder
	at := start
	for _, e := range edits {
		out.WriteString(c.src[at:max(at, e.start)])
		out.WriteString(e.text)
		at = max(at, e.end)
	}
	out.WriteString(c.src[at:end])
	return out.String()
}

// stmtEdits adds the edits for stmts reading args and returns the args left after
// their shifts. A subshell or a side of a pipe runs apart, so its shifts end with
// it.
func (c *parsedCommand) stmtEdits(stmts []*syntax.Stmt, args []string, edits *[]edit) ([]string, error) {
	for _, stmt := range stmts {
		var err error
		// a compound statement's own redirects are not under its body
		redirects := stmt.Redirs
		switch cmd := stmt.Cmd.(type) {
		case *syntax.Subshell:
			_, err = c.stmtEdits(cmd.Stmts, args, edits)
		case *syntax.Block:
			args, err = c.stmtEdits(cmd.Stmts, args, edits)
		case *syntax.BinaryCmd:
			if cmd.Op == syntax.AndStmt || cmd.Op == syntax.OrStmt {
				// either side may not run, so a shift beside && or || would hold only
				// on some paths
				if hasShift(cmd.X) || hasShift(cmd.Y) {
					return nil, fmt.Errorf("a shift beside %s runs only on some paths", cmd.Op)
				}
				_, err = c.stmtEdits([]*syntax.Stmt{cmd.X, cmd.Y}, args, edits)
			} else {
				for _, side := range []*syntax.Stmt{cmd.X, cmd.Y} {
					if _, err = c.stmtEdits([]*syntax.Stmt{side}, args, edits); err != nil {
						break
					}
				}
			}
		default:
			if count, ok, shiftErr := shiftCount(stmt); ok || shiftErr != nil {
				if shiftErr != nil {
					return nil, shiftErr
				}
				if count > len(args) {
					return nil, fmt.Errorf("shift %d is past the %d args", count, len(args))
				}
				args = args[count:]
				continue
			}
			err = c.wordEdits(stmt, args, edits)
			redirects = nil
		}
		for _, redirect := range redirects {
			if err == nil {
				err = c.wordEdits(redirect, args, edits)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return args, nil
}

// shiftCount reads `shift N`; ok is false for any other statement
func shiftCount(stmt *syntax.Stmt) (count int, ok bool, err error) {
	call, isCall := stmt.Cmd.(*syntax.CallExpr)
	if !isCall || len(call.Args) == 0 || call.Args[0].Lit() != "shift" {
		return 0, false, nil
	}
	if len(call.Args) != 2 || len(call.Assigns) > 0 || len(stmt.Redirs) > 0 || !plainStmt(stmt) {
		return 0, true, fmt.Errorf("shift is written `shift N`")
	}
	count, err = strconv.Atoi(call.Args[1].Lit())
	if err != nil || count < 0 {
		return 0, true, fmt.Errorf("shift count %q is not a number of args", call.Args[1].Lit())
	}
	return count, true, nil
}

// hasShift is true when a shift runs anywhere under node
func hasShift(node syntax.Node) bool {
	found := false
	syntax.Walk(node, func(n syntax.Node) bool {
		if call, ok := n.(*syntax.CallExpr); ok && len(call.Args) > 0 && call.Args[0].Lit() == "shift" {
			found = true
		}
		return !found
	})
	return found
}

// wordEdits adds the edits for the words under node reading args. A shift under
// node is refused: it would run only on some paths.
func (c *parsedCommand) wordEdits(node syntax.Node, args []string, edits *[]edit) error {
	var err error
	syntax.Walk(node, func(n syntax.Node) bool {
		if err != nil {
			return false
		}
		switch n := n.(type) {
		case *syntax.CallExpr:
			if len(n.Args) > 0 && n.Args[0].Lit() == "shift" {
				err = fmt.Errorf("shift inside a compound command")
				return false
			}
		case *syntax.Word:
			var descend bool
			descend, err = c.wordEdit(n, args, edits)
			return descend
		}
		return true
	})
	return err
}

// a ref is a positional parameter a word reads
type ref struct {
	exp *syntax.ParamExp
	// n is the parameter number
	n int
	// rest is ${@:n} or $@: parameter n and every one after it, each its own word
	rest bool
	// quoted is a ref inside double quotes
	quoted bool
}

// wordEdit adds the edit for one word and reports whether its parts hold words to
// visit. A value word is written as valueText writes its value: a word that reads
// positional parameters and has no other expansion, or a word of single-quoted
// strings joined by \' as shellquote.Quote writes one. In a word with other
// expansions each value goes in its place, escaped for double quotes inside them
// and single-quoted outside.
func (c *parsedCommand) wordEdit(word *syntax.Word, args []string, edits *[]edit) (bool, error) {
	refs, cookable, err := wordRefs(word)
	if err != nil {
		return false, err
	}
	start, end := offset(word.Pos()), offset(word.End())
	value := func(n int) (string, error) {
		if n > len(args) {
			return "", fmt.Errorf("$%d is past the %d args", n, len(args))
		}
		return args[n-1], nil
	}
	// bash splits an unquoted reference's value into words, which one value word
	// cannot show
	for _, r := range refs {
		if r.quoted {
			continue
		}
		v, err := value(r.n)
		if err != nil {
			return false, err
		}
		if strings.ContainsAny(v, " \t\n") {
			return false, fmt.Errorf("unquoted $%d splits its value %q into words", r.n, v)
		}
	}
	switch {
	case len(refs) == 0:
		if cooked, ok := quotedValue(word); ok {
			*edits = append(*edits, edit{start, end, valueText(cooked)})
			return false, nil
		}
		if cooked, ok := keyedValue(word); ok {
			*edits = append(*edits, edit{start, end, valueText(cooked)})
			return false, nil
		}
		return true, nil
	case refs[0].rest:
		// wordRefs let a rest ref through only as a word of its own
		n := refs[0].n
		if n > len(args)+1 {
			return false, fmt.Errorf("${@:%d} is past the %d args", n, len(args))
		}
		words := make([]string, 0, len(args)-n+1)
		for _, v := range args[n-1:] {
			words = append(words, valueText(v))
		}
		if len(words) == 0 {
			// no words: drop the blanks before it too
			for start > 0 && (c.src[start-1] == ' ' || c.src[start-1] == '\t') {
				start--
			}
		}
		*edits = append(*edits, edit{start, end, strings.Join(words, " ")})
		return false, nil
	case cookable:
		var cooked strings.Builder
		for _, part := range word.Parts {
			if err := cookPart(&cooked, part, false, value); err != nil {
				return false, err
			}
		}
		*edits = append(*edits, edit{start, end, valueText(cooked.String())})
		return false, nil
	}
	for _, r := range refs {
		v, err := value(r.n)
		if err != nil {
			return false, err
		}
		text := shellquote.Quote(v)
		if r.quoted {
			text = valueEscaper.Replace(v)
		}
		*edits = append(*edits, edit{offset(r.exp.Pos()), offset(r.exp.End()), text})
	}
	return true, nil
}

// wordRefs are the positional parameters word reads outside any nested command,
// and whether word has no other expansion. A rest ref must be the whole word.
func wordRefs(word *syntax.Word) (refs []ref, cookable bool, err error) {
	cookable = true
	add := func(exp *syntax.ParamExp, quoted bool) error {
		n, rest, ok, err := positional(exp)
		if err != nil {
			return err
		}
		if !ok {
			cookable = false
			return nil
		}
		refs = append(refs, ref{exp: exp, n: n, rest: rest, quoted: quoted})
		return nil
	}
	for _, part := range word.Parts {
		switch part := part.(type) {
		case *syntax.Lit:
		case *syntax.SglQuoted:
			cookable = cookable && !part.Dollar
		case *syntax.ParamExp:
			if err := add(part, false); err != nil {
				return nil, false, err
			}
		case *syntax.DblQuoted:
			cookable = cookable && !part.Dollar
			for _, inner := range part.Parts {
				switch inner := inner.(type) {
				case *syntax.Lit:
				case *syntax.ParamExp:
					if err := add(inner, true); err != nil {
						return nil, false, err
					}
				default:
					cookable = false
				}
			}
		default:
			cookable = false
		}
	}
	for _, r := range refs {
		alone := r.quoted && len(refs) == 1 && len(word.Parts) == 1 && len(word.Parts[0].(*syntax.DblQuoted).Parts) == 1
		if r.rest && !alone {
			return nil, false, fmt.Errorf("\"${@:%d}\" is not a word of its own", r.n)
		}
	}
	return refs, cookable, nil
}

// positional reads $n, ${n}, $@ and ${@:n}; ok is false for any other parameter
func positional(exp *syntax.ParamExp) (n int, rest, ok bool, err error) {
	if exp.Param == nil {
		return 0, false, false, nil
	}
	name := exp.Param.Value
	plain := exp.Flags == nil && !exp.Excl && !exp.Length && !exp.Width && !exp.IsSet &&
		exp.Split == syntax.OptUnset && exp.GlobSubst == syntax.OptUnset && exp.RcExpand == syntax.OptUnset &&
		exp.NestedParam == nil && exp.Index == nil && len(exp.Modifiers) == 0 &&
		exp.Repl == nil && exp.Names == 0 && exp.Exp == nil
	switch {
	case name != "0" && strings.Trim(name, "0123456789") == "":
		if !plain || exp.Slice != nil {
			return 0, false, false, fmt.Errorf("unsupported expansion of $%s", name)
		}
		n, err := strconv.Atoi(name)
		if err != nil {
			return 0, false, false, fmt.Errorf("$%s is past any args", name)
		}
		if n < 1 {
			// ${00} names $0, which is no arg
			return 0, false, false, fmt.Errorf("unsupported expansion of $%s", name)
		}
		return n, false, true, nil
	case name == "@":
		if !plain {
			return 0, false, false, fmt.Errorf("unsupported expansion of $@")
		}
		if exp.Slice == nil {
			return 1, true, true, nil
		}
		from, isWord := exp.Slice.Offset.(*syntax.Word)
		if !isWord || exp.Slice.Length != nil {
			return 0, false, false, fmt.Errorf("unsupported expansion of $@")
		}
		n, err := strconv.Atoi(from.Lit())
		if err != nil || n < 1 {
			return 0, false, false, fmt.Errorf("unsupported expansion of $@")
		}
		return n, true, true, nil
	}
	return 0, false, false, nil
}

// cookPart writes the text bash makes of a part with no expansion but positional
// parameters, each read with value
func cookPart(out *strings.Builder, part syntax.WordPart, inDouble bool, value func(int) (string, error)) error {
	switch part := part.(type) {
	case *syntax.Lit:
		out.WriteString(unescape(part.Value, inDouble))
	case *syntax.SglQuoted:
		out.WriteString(part.Value)
	case *syntax.ParamExp:
		n, _, _, _ := positional(part)
		v, err := value(n)
		if err != nil {
			return err
		}
		out.WriteString(v)
	case *syntax.DblQuoted:
		for _, inner := range part.Parts {
			if err := cookPart(out, inner, true, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// unescape removes the backslashes bash removes from literal text: before any
// char outside quotes, and before $ ` " \ inside double quotes. The parser has
// already dropped line continuations.
func unescape(text string, inDouble bool) string {
	if !strings.Contains(text, `\`) {
		return text
	}
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) && (!inDouble || strings.IndexByte("$`\"\\", text[i+1]) >= 0) {
			i++
		}
		out.WriteByte(text[i])
	}
	return out.String()
}

// quotedValue is the value of a word written as shellquote.Quote writes one:
// single-quoted strings joined by \'
func quotedValue(word *syntax.Word) (string, bool) {
	if first, ok := word.Parts[0].(*syntax.SglQuoted); !ok || first.Dollar {
		return "", false
	}
	var value strings.Builder
	for _, part := range word.Parts {
		switch part := part.(type) {
		case *syntax.SglQuoted:
			if part.Dollar {
				return "", false
			}
			value.WriteString(part.Value)
		case *syntax.Lit:
			if part.Value != `\'` {
				return "", false
			}
			value.WriteByte('\'')
		default:
			return "", false
		}
	}
	return value.String(), true
}

// keyedValue is the value of a word written KEY='v' or KEY="v" with no
// expansion, which bash reads the same as 'KEY=v'
func keyedValue(word *syntax.Word) (string, bool) {
	key, ok := word.Parts[0].(*syntax.Lit)
	if !ok || len(word.Parts) < 2 || !strings.HasSuffix(key.Value, "=") || !plainKeyRE.MatchString(strings.TrimSuffix(key.Value, "=")) {
		return "", false
	}
	for _, part := range word.Parts[1:] {
		switch part := part.(type) {
		case *syntax.SglQuoted, *syntax.DblQuoted:
		case *syntax.Lit:
			if part.Value != `\'` {
				return "", false
			}
		default:
			return "", false
		}
	}
	return fixedValue(word)
}

// fixedValue is the value of a word with no expansion
func fixedValue(word *syntax.Word) (string, bool) {
	refs, cookable, err := wordRefs(word)
	if err != nil || !cookable || len(refs) > 0 {
		return "", false
	}
	var value strings.Builder
	for _, part := range word.Parts {
		// with no refs, no part reads a value
		_ = cookPart(&value, part, false, nil)
	}
	return value.String(), true
}

var (
	plainValueRE = regexp.MustCompile(`^[A-Za-z0-9_.,:/@%+\[\]-]+$`)
	plainKeyRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*[+-]?$`)
	valueEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")
)

// valueText is a value written as one word: bare when plain, else single-quoted
// as shellquote.Quote writes it, with a leading `KEY=` kept outside the quotes
func valueText(v string) string {
	if key, value, ok := strings.Cut(v, "="); ok && plainKeyRE.MatchString(key) {
		return key + "=" + plainOrQuoted(value)
	}
	return plainOrQuoted(v)
}

func plainOrQuoted(v string) string {
	if plainValueRE.MatchString(v) {
		return v
	}
	return shellquote.Quote(v)
}
