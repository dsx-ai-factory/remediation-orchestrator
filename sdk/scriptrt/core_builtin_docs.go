// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

// coreBuiltinModuleDocs returns structured documentation for the core Starlark
// built-in modules. These are hand-written because the upstream starlark-go
// library's types don't carry doc/param metadata.
// If the library adds/removes members, these definitions must be updated manually.
func coreBuiltinModuleDocs() map[string]*StarModule {
	return map[string]*StarModule{
		"time": {
			Name: "time",
			Doc:  "Time-related functions and constants.",
			Functions: map[string]StarFn{
				"from_timestamp": &docStarFn{
					doc: "Converts the given Unix time corresponding to the number of seconds and (optionally) nanoseconds since January 1, 1970 UTC into a time object.",
					params: []ArgType{
						{Name: "sec", Type: "int", Doc: "Seconds since Unix epoch"},
						{Name: "nsec", Type: "int", Doc: "Nanoseconds component (optional)", Optional: true},
					},
					returns: []ArgType{
						{Name: "result", Type: "time.time", Doc: "The corresponding time value"},
					},
				},
				"is_valid_timezone": &docStarFn{
					doc: "Reports whether loc is a valid time zone name.",
					params: []ArgType{
						{Name: "loc", Type: "string", Doc: "Time zone name to validate"},
					},
					returns: []ArgType{
						{Name: "result", Type: "bool", Doc: "True if the time zone name is valid"},
					},
				},
				"now": &docStarFn{
					doc: "Returns the current time. In workflow contexts, returns a deterministic time.",
					returns: []ArgType{
						{Name: "result", Type: "time.time", Doc: "The current time"},
					},
				},
				"parse_duration": &docStarFn{
					doc: "Parses a duration string (e.g. \"1h30m\", \"300ms\").",
					params: []ArgType{
						{Name: "d", Type: "string", Doc: "Duration string to parse"},
					},
					returns: []ArgType{
						{Name: "result", Type: "time.duration", Doc: "The parsed duration"},
					},
				},
				"parse_time": &docStarFn{
					doc: "Parses the given time string using a specific time format and location. Defaults to RFC3339 format and UTC location.",
					params: []ArgType{
						{Name: "x", Type: "string", Doc: "Time string to parse"},
						{Name: "format", Type: "string", Doc: "Time format string (default: RFC3339)", Optional: true},
						{Name: "location", Type: "string", Doc: "Time zone name (default: UTC)", Optional: true},
					},
					returns: []ArgType{
						{Name: "result", Type: "time.time", Doc: "The parsed time value"},
					},
				},
				"time": &docStarFn{
					doc: "Returns the time corresponding to the given date and time components in the given location. All parameters are optional.",
					params: []ArgType{
						{Name: "year", Type: "int", Doc: "Year", Optional: true},
						{Name: "month", Type: "int", Doc: "Month (1-12)", Optional: true},
						{Name: "day", Type: "int", Doc: "Day of the month", Optional: true},
						{Name: "hour", Type: "int", Doc: "Hour (0-23)", Optional: true},
						{Name: "minute", Type: "int", Doc: "Minute (0-59)", Optional: true},
						{Name: "second", Type: "int", Doc: "Second (0-59)", Optional: true},
						{Name: "nanosecond", Type: "int", Doc: "Nanosecond (0-999999999)", Optional: true},
						{Name: "location", Type: "string", Doc: "Time zone name (default: UTC)", Optional: true},
					},
					returns: []ArgType{
						{Name: "result", Type: "time.time", Doc: "The constructed time value"},
					},
				},
			},
			Constants: map[string]StarValue{
				"nanosecond":  &docStarValue{doc: "A duration representing one nanosecond.", starType: "time.duration"},
				"microsecond": &docStarValue{doc: "A duration representing one microsecond.", starType: "time.duration"},
				"millisecond": &docStarValue{doc: "A duration representing one millisecond.", starType: "time.duration"},
				"second":      &docStarValue{doc: "A duration representing one second.", starType: "time.duration"},
				"minute":      &docStarValue{doc: "A duration representing one minute.", starType: "time.duration"},
				"hour":        &docStarValue{doc: "A duration representing one hour.", starType: "time.duration"},
			},
			Types: make(map[string]StarType),
		},
		"json": {
			Name: "json",
			Doc:  "JSON encoding and decoding functions.",
			Functions: map[string]StarFn{
				"encode": &docStarFn{
					doc: "Encodes a Starlark value as a JSON string. Supports None, bool, int, float, string, dict, list, tuple, and structs.",
					params: []ArgType{
						{Name: "x", Type: "any", Doc: "Value to encode as JSON"},
					},
					returns: []ArgType{
						{Name: "result", Type: "string", Doc: "JSON-encoded string"},
					},
				},
				"decode": &docStarFn{
					doc: "Decodes a JSON string into a Starlark value. JSON objects become dicts, arrays become lists.",
					params: []ArgType{
						{Name: "x", Type: "string", Doc: "JSON string to decode"},
						{Name: "default", Type: "any", Doc: "Value to return if x cannot be decoded as JSON (optional)", Optional: true},
					},
					returns: []ArgType{
						{Name: "result", Type: "any", Doc: "Decoded Starlark value"},
					},
				},
				"indent": &docStarFn{
					doc: "Returns the indented form of a JSON-encoded string.",
					params: []ArgType{
						{Name: "s", Type: "string", Doc: "JSON string to indent"},
						{Name: "prefix", Type: "string", Doc: "Prefix for each line (default: empty)", Optional: true},
						{Name: "indent", Type: "string", Doc: "Indent string for each level (default: \"\\t\")", Optional: true},
					},
					returns: []ArgType{
						{Name: "result", Type: "string", Doc: "Indented JSON string"},
					},
				},
			},
			Constants: make(map[string]StarValue),
			Types:     make(map[string]StarType),
		},
		"math": {
			Name: "math",
			Doc:  "Mathematical functions and constants.",
			Functions: map[string]StarFn{
				"ceil":      mathUnaryFn("Returns the least integer value greater than or equal to x."),
				"copysign":  mathBinaryFn("Returns a value with the magnitude of x and the sign of y."),
				"fabs":      mathUnaryFn("Returns the absolute value of x."),
				"floor":     mathUnaryFn("Returns the greatest integer value less than or equal to x."),
				"mod":       mathBinaryFn("Returns the floating-point remainder of x/y."),
				"pow":       mathBinaryFn("Returns x raised to the power of y."),
				"remainder": mathBinaryFn("Returns the IEEE 754 floating-point remainder of x/y."),
				"round":     mathUnaryFn("Returns the nearest integer, rounding half away from zero."),
				"exp":       mathUnaryFn("Returns e raised to the power of x."),
				"sqrt":      mathUnaryFn("Returns the square root of x."),
				"acos":      mathUnaryFn("Returns the arccosine, in radians, of x."),
				"asin":      mathUnaryFn("Returns the arcsine, in radians, of x."),
				"atan":      mathUnaryFn("Returns the arctangent, in radians, of x."),
				"atan2":     mathBinaryFn("Returns the arctangent of y/x, using the signs to determine the quadrant."),
				"cos":       mathUnaryFn("Returns the cosine of the radian argument x."),
				"hypot":     mathBinaryFn("Returns the square root of x*x + y*y."),
				"sin":       mathUnaryFn("Returns the sine of the radian argument x."),
				"tan":       mathUnaryFn("Returns the tangent of the radian argument x."),
				"degrees":   mathUnaryFn("Converts angle x from radians to degrees."),
				"radians":   mathUnaryFn("Converts angle x from degrees to radians."),
				"acosh":     mathUnaryFn("Returns the inverse hyperbolic cosine of x."),
				"asinh":     mathUnaryFn("Returns the inverse hyperbolic sine of x."),
				"atanh":     mathUnaryFn("Returns the inverse hyperbolic tangent of x."),
				"cosh":      mathUnaryFn("Returns the hyperbolic cosine of x."),
				"sinh":      mathUnaryFn("Returns the hyperbolic sine of x."),
				"tanh":      mathUnaryFn("Returns the hyperbolic tangent of x."),
				"log": &docStarFn{
					doc: "Returns the natural logarithm of x, or the logarithm of x in the given base.",
					params: []ArgType{
						{Name: "x", Type: "float | int", Doc: "Value to take the logarithm of"},
						{Name: "base", Type: "float | int", Doc: "Logarithm base (default: e)", Optional: true},
					},
					returns: []ArgType{
						{Name: "result", Type: "float", Doc: "The logarithm of x"},
					},
				},
				"gamma": mathUnaryFn("Returns the Gamma function of x."),
			},
			Constants: map[string]StarValue{
				"e":  &docStarValue{doc: "The mathematical constant e (approximately 2.71828).", starType: "float"},
				"pi": &docStarValue{doc: "The mathematical constant pi (approximately 3.14159).", starType: "float"},
			},
			Types: make(map[string]StarType),
		},
		"typed": {
			Name: "typed",
			Doc:  "Contract helpers for declaring Starlark value and struct shapes.",
			Functions: map[string]StarFn{
				"dict": &docStarFn{
					doc: "Creates a contract for a dict with typed keys and values.",
					params: []ArgType{
						{Name: "key", Type: "typed.contract", Doc: "Positional contract for dictionary keys."},
						{Name: "value", Type: "typed.contract", Doc: "Positional contract for dictionary values."},
					},
					returns: []ArgType{
						{Name: "contract", Type: "typed.dict", Doc: "Dictionary contract."},
					},
				},
				"list": &docStarFn{
					doc: "Creates a contract for a list whose elements match the given contract.",
					params: []ArgType{
						{Name: "inner", Type: "typed.contract", Doc: "Positional element contract."},
					},
					returns: []ArgType{
						{Name: "contract", Type: "typed.list", Doc: "List contract."},
					},
				},
				"optional": &docStarFn{
					doc: "Creates a contract that allows None or a value matching the inner contract. An optional default can be supplied.",
					params: []ArgType{
						{Name: "inner", Type: "typed.contract", Doc: "Positional inner value contract."},
						{Name: "default", Type: "any", Doc: "Default value to use when omitted.", Optional: true},
					},
					returns: []ArgType{
						{Name: "contract", Type: "typed.optional", Doc: "Optional value contract."},
					},
				},
				"struct": &docStarFn{
					doc: "Creates a callable struct contract. Each keyword argument defines a field and its contract.",
					returns: []ArgType{
						{Name: "contract", Type: "typed.struct", Doc: "Callable struct contract."},
					},
				},
			},
			Constants: map[string]StarValue{
				"any":   &docStarValue{doc: "Matches any Starlark value.", starType: "typed.contract"},
				"bool":  &docStarValue{doc: "Matches boolean values.", starType: "typed.contract"},
				"float": &docStarValue{doc: "Matches floating-point values.", starType: "typed.contract"},
				"int":   &docStarValue{doc: "Matches integer values.", starType: "typed.contract"},
				"str":   &docStarValue{doc: "Matches string values.", starType: "typed.contract"},
			},
			Types: make(map[string]StarType),
		},
	}
}

func mathUnaryFn(doc string) *docStarFn {
	return &docStarFn{
		doc: doc,
		params: []ArgType{
			{Name: "x", Type: "float | int", Doc: "Input value"},
		},
		returns: []ArgType{
			{Name: "result", Type: "float", Doc: "The computed result"},
		},
	}
}

func mathBinaryFn(doc string) *docStarFn {
	return &docStarFn{
		doc: doc,
		params: []ArgType{
			{Name: "x", Type: "float | int", Doc: "First input value"},
			{Name: "y", Type: "float | int", Doc: "Second input value"},
		},
		returns: []ArgType{
			{Name: "result", Type: "float", Doc: "The computed result"},
		},
	}
}
