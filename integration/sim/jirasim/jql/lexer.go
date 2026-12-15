// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jql

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const EOF = 0

// Boolean operators recurse during evaluation, even in flat AND/OR chains.
// Parentheses also grow the parser stack and can nest function calls.
const (
	maxBooleanOperators = 100
	maxParenDepth       = 100
)

type token struct {
	kind  int
	value string
}

type stateFn func(l *lexer) stateFn

type lexer struct {
	input             string
	start, pos, width int
	state             stateFn
	tokens            chan token
	query             query
	errors            []string
	funcMap           map[string]any
	booleanOperators  int
	parenDepth        int
}

func newLexer(jql string) *lexer {
	return &lexer{
		input:  jql,
		state:  lexStart,
		tokens: make(chan token, 2),
	}
}

func (l *lexer) Lex(lval *yySymType) int {
	for {
		select {
		case tkn := <-l.tokens:
			switch tkn.kind {
			case opNOT, opAND, opOR:
				l.booleanOperators++
				if l.booleanOperators > maxBooleanOperators {
					l.Error(fmt.Sprintf("JQL exceeds %d boolean operators", maxBooleanOperators))
					return yyErrCode
				}
			case '(':
				l.parenDepth++
				if l.parenDepth > maxParenDepth {
					l.Error(fmt.Sprintf("JQL exceeds %d nested parentheses", maxParenDepth))
					return yyErrCode
				}
			case ')':
				l.parenDepth--
			case value:
				lval.Value = tkn.value
				lval.Object = tkn.value
			case yyErrCode:
				l.Error(tkn.value)
			}
			return tkn.kind
		default:
			if l.state == nil {
				return 0
			}
			l.state = l.state(l)
		}
	}
}

func (l *lexer) Error(s string) {
	l.errors = append(l.errors, s)
}

func (l *lexer) backup() {
	l.pos -= l.width
}

func (l *lexer) next() rune {
	if l.pos >= len(l.input) {
		l.width = 0
		return EOF
	}

	result, width := utf8.DecodeRuneInString(l.input[l.pos:])

	l.width = width
	l.pos += l.width
	return result
}

func (l *lexer) ignore() {
	l.start = l.pos
}

func (l *lexer) emit(kind int) {
	l.tokens <- token{kind: kind, value: l.input[l.start:l.pos]}
	l.start = l.pos
}

func (l *lexer) errorf(format string, args ...interface{}) stateFn {
	l.tokens <- token{
		kind:  yyErrCode,
		value: fmt.Errorf(format, args...).Error(),
	}
	return nil
}

func (l *lexer) accept(valid string) bool {
	n := l.next()
	if n == EOF {
		return false
	}
	if strings.ContainsRune(valid, n) {
		return true
	}
	l.backup()
	return false
}

func (l *lexer) reject(invalid string) bool {
	n := l.next()
	if n == EOF {
		return false
	}
	if strings.ContainsRune(invalid, n) {
		l.backup()
		return false
	}
	return true
}

func lexStart(l *lexer) stateFn {
	r := l.next()
	switch {
	case r == EOF:
		return nil
	case r == '=':
		l.emit(opEQ)
		return lexStart
	case r == '~':
		l.emit(opCONTAINS)
		return lexStart
	case r == '!':
		rr := l.next()
		switch rr {
		case '=':
			l.emit(opNEQ)
			return lexStart
		case '~':
			l.emit(opNOT_CONTAINS)
			return lexStart
		default:
			l.backup()
			l.emit(opNOT)
			return lexStart
		}
	case r == '>':
		rr := l.next()
		switch rr {
		case '=':
			l.emit(opGTE)
			return lexStart
		default:
			l.backup()
			l.emit(opGT)
			return lexStart
		}
	case r == '<':
		rr := l.next()
		switch rr {
		case '=':
			l.emit(opLTE)
			return lexStart
		default:
			l.backup()
			l.emit(opLT)
			return lexStart
		}
	case slices.Contains([]rune{'(', ')', ','}, r):
		l.emit(int(r))
		return lexStart
	case unicode.IsSpace(r):
		return lexSpace
	case r == '"':
		return lexDoubleQuoteString
	case r == '\'':
		return lexSingleQuoteString
	default:
		return lexKeywordOrString
	}
}

func lexDoubleQuoteString(l *lexer) stateFn {
	l.ignore() // skip open quote
	for l.reject(`"`) {
	}
	l.emit(value)
	l.next()
	l.ignore() // skip close quote
	return lexStart
}

func lexSingleQuoteString(l *lexer) stateFn {
	l.ignore() // skip open quote
	for l.reject(`'`) {
	}
	l.emit(value)
	l.next()
	l.ignore() // skip close quote
	return lexStart
}

func lexKeywordOrString(l *lexer) stateFn {
	for l.reject("\t\n\v\f\r !@#$%^&*()=<>/?\\,.") {
	}
	word := l.input[l.start:l.pos]
	if token, ok := keywordLookup[strings.ToUpper(word)]; ok {
		l.emit(token)
		return lexStart
	}
	l.emit(value)
	return lexStart
}

func lexSpace(l *lexer) stateFn {
	for l.accept("\t\n\v\f\r ") {
	}
	l.ignore()
	return lexStart
}

func (l *lexer) funcCall(name string, arguments ...rval2) (*RFunc, error) {
	if fn, ok := l.funcMap[name]; ok {
		v := reflect.ValueOf(fn)
		for v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() == reflect.Func {
			t := v.Type()
			// todo: variadic
			if len(arguments) != t.NumIn() {
				return nil, fmt.Errorf("not enough arguments. expected %d", t.NumIn())
			}
			if t.NumOut() > 2 {
				return nil, fmt.Errorf("unexpected number of return values, %d, must be < 3", t.NumOut())
			}

			var sb strings.Builder
			sb.WriteString(name)
			sb.WriteString("(")
			for i, arg := range arguments {
				if i != 0 {
					sb.WriteString(",")
				}
				fmt.Fprint(&sb, arg)
			}
			sb.WriteString(")")

			return &RFunc{
				name: sb.String(),
				fn: func(source FieldSource) (any, error) {
					var args []reflect.Value
					for i := 0; i < t.NumIn(); i++ {
						a := t.In(i)
						switch reflect.New(a).Elem().Interface().(type) {
						case string:
							s, err := arguments[i].AsString(source)
							if err != nil {
								return nil, err
							}
							args = append(args, reflect.ValueOf(s))
						case float64:
							n, err := arguments[i].AsNumber(source)
							if err != nil {
								return nil, err
							}
							args = append(args, reflect.ValueOf(n))
						case time.Time:
							d, err := arguments[i].AsDateTime(source)
							if err != nil {
								return nil, err
							}
							args = append(args, reflect.ValueOf(d))
						case bool:
							b, err := arguments[i].AsBoolean(source)
							if err != nil {
								return nil, err
							}
							args = append(args, reflect.ValueOf(b))
						}
					}
					result := v.Call(args)
					switch len(result) {
					case 1:
						return result[0].Interface(), nil
					case 2:
						return result[0].Interface(), result[1].Interface().(error)
					}
					return nil, nil
				},
			}, nil
		}
	}
	return nil, fmt.Errorf("could not make function call from %s", name)
}
