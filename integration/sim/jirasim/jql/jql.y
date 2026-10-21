// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

%{
//line yaccpar:1
//lint:file-ignore QF1006 ignore issue in generated code tagged as line yaccpar:233

package jql


import (
    "github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

const jiraTimeFormat = "2006-01-02T15:04:05-0700"

type Operator int

const (
    OperatorAND = Operator(opAND)
    OperatorCHANGED = Operator(opCHANGED)
    OperatorCHANGED_AFTER = Operator(predAFTER)
    OperatorCHANGED_BEFORE = Operator(predBEFORE)
    OperatorCHANGED_BY = Operator(predBY)
    OperatorCHANGED_DURING = Operator(predDURING)
    OperatorCHANGED_FROM = Operator(predFROM)
    OperatorCHANGED_ON = Operator(predON)
    OperatorCHANGED_TO = Operator(predTO)
    OperatorCONTAINS = Operator(opCONTAINS)
    OperatorEQ = Operator(opEQ)
    OperatorGT = Operator(opGT)
    OperatorGTE = Operator(opGTE)
    OperatorIN = Operator(opIN)
    OperatorIS = Operator(opIS)
    OperatorLT = Operator(opLT)
    OperatorLTE = Operator(opLTE)
    OperatorNOT = Operator(opNOT)
    OperatorOR = Operator(opOR)
    OperatorWAS = Operator(opWAS)
)

var keywords = map[int]string{
	opAND:          "AND",
	opOR:           "OR",
	opCHANGED:      "CHANGED",
	opCONTAINS:     "~",
	opEQ:           "=",
	opGT:           ">",
	opGTE:          ">=",
	opIN:           "IN",
	opIS:           "IS",
	opLT:           "<",
	opLTE:          "<=",
	opNEQ:          "!=",
	opNOT:          "NOT",
	opNOT_CONTAINS: "!~",
	opWAS:          "WAS",
	predAFTER:      "AFTER",
	predBEFORE:     "BEFORE",
	predBY:         "BY",
	predDURING:     "DURING",
	predFROM:       "FROM",
	predON:         "ON",
	predTO:         "TO",
	empty:          "EMPTY",
	null:           "NULL",
}

var keywordLookup = func() map[string]int {
	m := make(map[string]int)
	for k,v := range keywords {
		m[v] = k
	}
	return m
}()

%}

%union{
    Object any
    Value string
    List []rval2
    Expression expression
    Predicate predicates
    Call *RFunc
    Range *dateRange
}

%left<Expression>
    opAND
    opOR

%nonassoc<Expression>
    opCHANGED
    opCONTAINS
    opEQ
    opGT
    opGTE
    opIN
    opIS
    opLT
    opLTE
    opNEQ
    opNOT
    opNOT_CONTAINS
    opWAS

%nonassoc<Predicate>
    predAFTER
    predBEFORE
    predBY
    predDURING
    predFROM
    predON
    predTO

%type<Expression> expr
%type<List> value_list
%type<List> values
%type<Range> range
%token<Value> value
%token<Object> object
%token<DateTime> datetime
%type<Expression> start
%type<Object> object
%type<DateTime> datetime

%token<Value> empty
%token<Value> null

%type<Value> field
%type<Value> function
%type<Predicate> predicate predicate_list
%type<Call> function_call

%start start
%%

field: value
function: value

start:  { yylex.(*lexer).query = query { } }
start: expr { yylex.(*lexer).query = query { filter: $1 } }


value_list: '(' values ')' { $$ = $2 }

values: { $$ = make([]rval2, 0) }
    | value { $$ = []rval2 { &RVal{$1} } }
    | function_call { $$ = []rval2{$1} }
    | values ',' value { $$ = append($1, &RVal{$3}) }
    | values ',' function_call  { $$ = append($1, $3) }

range:
    value ',' value {
            if t, err := atlassian.CoerceToDateTime($1); err != nil {
                yylex.(*lexer).errorf("date coercion: %w", err)
            } else {
                if t2, err := atlassian.CoerceToDateTime($3); err != nil {
                    yylex.(*lexer).errorf("date coercion: %w", err)
                } else {
                    $$ = &dateRange { from: &RVal{ t }, to: &RVal{ t2 } }
                }
            }
        }
    | value ',' function_call {
            if t, err := atlassian.CoerceToDateTime($1); err != nil {
                yylex.(*lexer).errorf("date coercion: %w", err)
            } else {
                $$ = &dateRange { from: &RVal{t}, to: $3 }
            }
        }
    | function_call ',' value {
            if t, err := atlassian.CoerceToDateTime($3); err != nil {
                yylex.(*lexer).errorf("date coercion: %w", err)
            } else {
                $$ = &dateRange { from: $1, to: &RVal{t} }
            }
    }
    | function_call ',' function_call { $$ = &dateRange { from: $1, to: $3 } }


opWAS_IN: opWAS opIN
opWAS_NOT_IN: opWAS opNOT opIN

function_call: function value_list {
            if fc, err := yylex.(*lexer).funcCall($1, $2...); err != nil {
                     yylex.(*lexer).errorf("function call: %w", err)
            } else {
                $$ = fc
            }
        }

predicate:
    predAFTER value {
            if t, err := atlassian.CoerceToDateTime($2); err != nil {
                yylex.(*lexer).errorf("date coercion: %w", err)
            } else {
                $$.after = &RVal{ t }
            }
        }
    | predAFTER function_call { $$.after = $2 }
    | predBEFORE value {
            if t, err := atlassian.CoerceToDateTime($2); err != nil {
                yylex.(*lexer).errorf("date coercion: %w", err)
            } else {
                $$.before = &RVal{ t }
            }
        }
    | predBEFORE function_call { $$.before = $2 }
    | predBY value { $$.by =  []rval2{ &RVal{ $2 } } }
    | predBY function_call { $$.by = []rval2 { $2 } }
    | predBY value_list { $$.by = $2 }
    | predDURING '(' range ')' { $$.during = $3 }
    | predFROM value { $$.from = &RVal{ $2 } }
    | predON value {
            if t, err := atlassian.CoerceToDateTime($2); err != nil {
                yylex.(*lexer).errorf("date coercion: %w", err)
            } else {
                $$.on = &RVal{ t }
            }
        }
    | predTO value { $$.to = &RVal{ $2 } }


predicate_list: { $$ = predicates{} }
    | predicate
    | predicate predicate



expr:
    '(' expr ')' { $$ = $2 }
    | expr opAND expr { $$ = newConjunction(OperatorAND, $1, $3) }
    | expr opOR expr { $$ = newConjunction(OperatorOR, $1, $3) }
    | field opCHANGED predicate_list { $$ = newPredicated(OperatorCHANGED, $1, nil, $3) }
    | field opCONTAINS value { $$ = newComparison(OperatorCONTAINS, $1, &RVal{$3}) }
    | field opCONTAINS function_call { $$ = newComparison(OperatorCONTAINS, $1, $3)  }
    | field opNOT_CONTAINS value { $$ = newUnary(OperatorNOT, newComparison(OperatorCONTAINS, $1, &RVal{$3})) }
    | field opNOT_CONTAINS function_call { $$ = newUnary(OperatorNOT, newComparison(OperatorCONTAINS, $1, $3))  }
    | field opEQ value { $$ = newComparison(OperatorEQ, $1, &RVal{$3}) }
    | field opEQ function_call { $$ = newComparison(OperatorEQ, $1, $3)  }
    | field opIN '(' values ')' { $$ = newComparison(OperatorEQ, $1, $4...) }
    | field opNOT opIN '(' values ')' { $$ = newUnary(OperatorNOT, newComparison(OperatorEQ, $1, $5...)) }
    | field opGT value { $$ = newComparison(OperatorGT, $1, &RVal{$3}) }
    | field opGT function_call { $$ = newComparison(OperatorGT, $1, $3) }
    | field opGTE value { $$ = newComparison(OperatorGTE, $1, &RVal{$3}) }
    | field opGTE function_call { $$ = newComparison(OperatorGTE, $1, $3) }
    | field opIS empty { $$ = newComparison(OperatorEQ, $1, &RVal{nil}) }
    | field opIS null { $$ = newComparison(OperatorEQ, $1, &RVal{nil}) }
    | field opIS opNOT empty { $$ =  newUnary(OperatorNOT, newComparison(OperatorEQ, $1, &RVal{nil})) }
    | field opIS opNOT null { $$ =  newUnary(OperatorNOT, newComparison(OperatorEQ, $1, &RVal{nil})) }
    | field opLT value { $$ = newComparison(OperatorLT, $1, &RVal{$3}) }
    | field opLT function_call { $$ = newComparison(OperatorLT, $1, $3) }
    | field opLTE value { $$ = newComparison(OperatorLTE, $1, &RVal{$3}) }
    | field opLTE function_call { $$ = newComparison(OperatorLTE, $1, $3) }
    | field opNEQ value { $$ = newUnary(OperatorNOT, newComparison(OperatorEQ, $1, &RVal{$3})) }
    | field opNEQ function_call { $$ = newUnary(OperatorNOT, newComparison(OperatorEQ, $1, $3)) }
    | opNOT expr { $$ = newUnary(OperatorNOT, $2) }
    | field opWAS_IN value_list predicate_list { $$ = newPredicated(OperatorWAS, $1, $3, $4) }
    | field opWAS_NOT_IN value_list predicate_list { $$ = newUnary(OperatorNOT, newPredicated(OperatorWAS, $1, $3, $4)) }
    | field opWAS value predicate_list { $$ = newPredicated(OperatorWAS, $1, []rval2{&RVal{$3}}, $4) }
    | field opWAS function_call predicate_list { $$ = newPredicated(OperatorWAS, $1, []rval2{$3}, $4) }
    | field opWAS opNOT value predicate_list { $$ = newUnary(OperatorNOT, newPredicated(OperatorWAS, $1, []rval2{&RVal{$4}}, $5)) }
    | field opWAS opNOT function_call predicate_list { $$ = newUnary(OperatorNOT, newPredicated(OperatorWAS, $1, []rval2{$4}, $5)) }
    ;

%%


