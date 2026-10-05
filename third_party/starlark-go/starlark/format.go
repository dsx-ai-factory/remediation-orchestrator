package starlark

// Python-style format spec engine for f-strings and str.format().
// Spec format: [[fill]align][sign][#][0][width][.precision][type]

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// ApplyConversion applies a conversion specifier (!s or !r) to a value.
func ApplyConversion(v Value, conv byte) Value {
	switch conv {
	case 's':
		if s, ok := v.(String); ok {
			return s
		}
		return String(v.String())
	case 'r':
		return String(v.String())
	}
	return v
}

// FormatValue formats a Starlark value using a Python-style format spec.
// The spec may be prefixed with "!s" or "!r" to apply a conversion before formatting.
func FormatValue(v Value, spec string) (string, error) {
	// Handle conversion prefix (e.g. "!s>10" or "!r").
	if len(spec) >= 2 && spec[0] == '!' && (spec[1] == 's' || spec[1] == 'r') {
		v = ApplyConversion(v, spec[1])
		spec = spec[2:]
	}

	if spec == "" {
		if s, ok := v.(String); ok {
			return string(s), nil
		}
		return v.String(), nil
	}

	for i := 0; i < len(spec); i++ {
		if spec[i] > 127 {
			return "", fmt.Errorf("non-ASCII characters in format spec are not supported: %q", spec)
		}
	}

	// Parse the format spec.
	var (
		fill  rune = ' '
		align byte // '<', '>', '^', or 0
		sign  byte // '+', '-', ' ', or 0
		width int
		prec  int = -1
		typ   byte
	)

	s := spec

	// Parse [[fill]align]. Spec is ASCII-only (validated above).
	fillExplicit := false
	if len(s) >= 2 && (s[1] == '<' || s[1] == '>' || s[1] == '^') {
		fill = rune(s[0])
		align = s[1]
		fillExplicit = true
		s = s[2:]
	} else if len(s) >= 1 && (s[0] == '<' || s[0] == '>' || s[0] == '^') {
		align = s[0]
		s = s[1:]
	}

	// Parse [sign].
	if len(s) >= 1 && (s[0] == '+' || s[0] == '-' || s[0] == ' ') {
		sign = s[0]
		s = s[1:]
	}

	// Parse [#] -- alternate form.
	altForm := false
	if len(s) >= 1 && s[0] == '#' {
		altForm = true
		s = s[1:]
	}

	// Parse [0] -- zero-pad. Sets fill='0' and default align='>'.
	// Like Python: the '0' flag sets fill even with explicit alignment,
	// unless an explicit fill character was also given (e.g. "*>05d").
	if len(s) >= 1 && s[0] == '0' {
		if !fillExplicit {
			fill = '0'
		}
		if align == 0 {
			align = '>'
		}
		s = s[1:]
	}

	const maxWidthOrPrec = 10000

	// Parse [width].
	for len(s) > 0 && s[0] >= '0' && s[0] <= '9' {
		width = width*10 + int(s[0]-'0')
		if width > maxWidthOrPrec {
			return "", fmt.Errorf("width too large in format spec: %q", spec)
		}
		s = s[1:]
	}

	// Parse [.precision].
	if len(s) >= 1 && s[0] == '.' {
		s = s[1:]
		prec = 0
		for len(s) > 0 && s[0] >= '0' && s[0] <= '9' {
			prec = prec*10 + int(s[0]-'0')
			if prec > maxWidthOrPrec {
				return "", fmt.Errorf("precision too large in format spec: %q", spec)
			}
			s = s[1:]
		}
	}

	// Parse [type].
	if len(s) >= 1 {
		typ = s[0]
		s = s[1:]
	}

	if len(s) > 0 {
		return "", fmt.Errorf("invalid format spec: %q", spec)
	}

	// When using a custom fill character, don't delegate width to Go's fmt
	// (which only pads with spaces/zeros). Instead, format without width and
	// apply padding ourselves via applyAlign.
	fmtWidth := width
	if fill != ' ' && fill != '0' {
		fmtWidth = 0
	}

	// Default alignment: right for numeric types, left for strings (matches Python).
	isNumeric := typ != 's' && (typ != 0 || isNumericValue(v))
	defaultAlign := align
	if defaultAlign == 0 {
		if isNumeric {
			defaultAlign = '>'
		} else {
			defaultAlign = '<'
		}
	}

	// No explicit type spec: resolve to the value's natural format.
	// Int uses 'd' for proper sign/zero-pad handling. Everything else
	// (including Float) uses its str() representation, matching Python.
	if typ == 0 {
		if _, ok := v.(Int); ok {
			typ = 'd'
		} else {
			str := formatValueToString(v)
			if f, ok := v.(Float); ok && sign != 0 {
				fv := float64(f)
				if sign == '+' && fv >= 0 {
					str = "+" + str
				} else if sign == ' ' && fv >= 0 {
					str = " " + str
				}
			}
			if prec >= 0 {
				str = truncateRunes(str, prec)
			}
			return applyAlign(str, fill, defaultAlign, width), nil
		}
	}

	// Build Go format string and format the value.
	var result string
	var err error
	switch typ {
	case 'd':
		i, err := formatValueToInt64(v, 'd')
		if err != nil {
			return "", err
		}
		result = buildGoFmt(sign, fill, fmtWidth, prec, altForm, "d", i)
	case 'f', 'F':
		f, err := formatValueToFloat64(v)
		if err != nil {
			return "", err
		}
		result = buildGoFmt(sign, fill, fmtWidth, prec, altForm, "f", f)
	case 'e', 'E', 'g', 'G':
		f, err := formatValueToFloat64(v)
		if err != nil {
			return "", err
		}
		if (typ == 'g' || typ == 'G') && prec < 0 {
			prec = 6 // Python default: 6 significant digits
		}
		verb := string(typ)
		result = buildGoFmt(sign, fill, fmtWidth, prec, altForm, verb, f)
	case 's':
		str := formatValueToString(v)
		if prec >= 0 {
			str = truncateRunes(str, prec)
		}
		return applyAlign(str, fill, defaultAlign, width), nil
	case 'x':
		result, err = formatIntBase(v, typ, sign, fill, fmtWidth, prec, altForm, "x", "0x")
	case 'X':
		result, err = formatIntBase(v, typ, sign, fill, fmtWidth, prec, altForm, "X", "0X")
	case 'o':
		result, err = formatIntBase(v, typ, sign, fill, fmtWidth, prec, altForm, "o", "0o")
	case 'b':
		result, err = formatIntBase(v, typ, sign, fill, fmtWidth, prec, altForm, "b", "0b")
	default:
		return "", fmt.Errorf("unsupported format type: %c", typ)
	}

	if err != nil {
		return "", err
	}

	// Apply width/alignment with the correct fill character.
	if width > 0 && utf8.RuneCountInString(result) < width {
		result = applyAlign(result, fill, defaultAlign, width)
	}

	return result, nil
}

func formatValueToString(v Value) string {
	if s, ok := v.(String); ok {
		return string(s)
	}
	return v.String()
}

// truncateRunes truncates s to at most n runes.
func truncateRunes(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

func isNumericValue(v Value) bool {
	switch v.(type) {
	case Int, Float:
		return true
	}
	return false
}

func formatValueToInt64(v Value, verb byte) (int64, error) {
	switch v := v.(type) {
	case Int:
		i, ok := v.Int64()
		if !ok {
			return 0, fmt.Errorf("integer too large for format")
		}
		return i, nil
	default:
		return 0, fmt.Errorf("format spec '%c' requires int, got %s", verb, v.Type())
	}
}

func formatValueToFloat64(v Value) (float64, error) {
	switch v := v.(type) {
	case Float:
		return float64(v), nil
	case Int:
		i, ok := v.Int64()
		if !ok {
			return 0, fmt.Errorf("integer too large for float conversion")
		}
		return float64(i), nil
	default:
		return 0, fmt.Errorf("format spec requires number, got %s", v.Type())
	}
}

// addPrefix inserts a prefix like "0o" or "0b" after an optional sign character.
func addPrefix(s, prefix string) string {
	if len(s) > 0 && (s[0] == '+' || s[0] == '-' || s[0] == ' ') {
		return string(s[0]) + prefix + s[1:]
	}
	return prefix + s
}

// addSpaceSign prepends a space for non-negative values (Python's ' ' sign flag).
func addSpaceSign(s string, v int64) string {
	if v >= 0 && (len(s) == 0 || s[0] != '+') {
		return " " + s
	}
	return s
}

// formatIntBase formats an integer in a non-decimal base (x, X, o, b) with
// Python-compatible sign handling and optional alternate-form prefix.
func formatIntBase(v Value, typ, sign byte, fill rune, fmtWidth, prec int, altForm bool, verb, prefix string) (string, error) {
	i, err := formatValueToInt64(v, typ)
	if err != nil {
		return "", err
	}
	// When post-processing is needed (prefix or sign insertion), format
	// without width to avoid Go's space padding interfering with insertion.
	// Zero-pad is safe because '0' isn't misidentified as a sign character.
	w := fmtWidth
	if (altForm || sign == ' ') && fill != '0' {
		w = 0
	}
	fmtSign := sign
	if sign == ' ' {
		fmtSign = 0
	}
	if altForm {
		w = max(w-2, 0)
	}
	result := buildGoFmt(fmtSign, fill, w, prec, false, verb, i)
	if altForm {
		result = addPrefix(result, prefix)
	}
	if sign == ' ' {
		result = addSpaceSign(result, i)
	}
	return result, nil
}

// buildGoFmt constructs a Go fmt format string and formats the value.
func buildGoFmt(sign byte, fill rune, width, prec int, altForm bool, verb string, val interface{}) string {
	goFmt := "%"
	if sign == '+' || sign == ' ' {
		goFmt += string(sign)
	}
	if altForm {
		goFmt += "#"
	}
	if fill == '0' && width > 0 {
		goFmt += "0"
	}
	if width > 0 {
		goFmt += fmt.Sprintf("%d", width)
	}
	if prec >= 0 {
		goFmt += fmt.Sprintf(".%d", prec)
	}
	goFmt += verb
	return fmt.Sprintf(goFmt, val)
}

func applyAlign(s string, fill rune, align byte, width int) string {
	runeLen := utf8.RuneCountInString(s)
	if width <= runeLen {
		return s
	}
	pad := width - runeLen
	switch align {
	case '<':
		return s + strings.Repeat(string(fill), pad)
	case '>':
		return strings.Repeat(string(fill), pad) + s
	case '^':
		left := pad / 2
		right := pad - left
		return strings.Repeat(string(fill), left) + s + strings.Repeat(string(fill), right)
	default:
		return s + strings.Repeat(string(fill), pad)
	}
}
