# Tests of Starlark f-string expressions.
# option:fstring

load("assert.star", "assert")

# --- Basics ---

assert.eq(f"hello", "hello")
assert.eq(f"", "")

x = 42
name = "world"
assert.eq(f"x is {x}", "x is 42")
assert.eq(f"{1 + 2}", "3")
assert.eq(f"{x * 2}", "84")
assert.eq(f"{x // 10}", "4")
assert.eq(f"hello {name}! x={x}", "hello world! x=42")

# --- Escaped braces ---

assert.eq(f"{{", "{")
assert.eq(f"}}", "}")
assert.eq(f"{{hello}}", "{hello}")
assert.eq(f"a {{b}} c", "a {b} c")
assert.eq(f"{{{x}}}", "{42}")

# --- Type coercion (non-string values become their str() representation) ---

assert.eq(f"{True}", "True")
assert.eq(f"{False}", "False")
assert.eq(f"{None}", "None")
assert.eq(f"{[1, 2, 3]}", "[1, 2, 3]")
assert.eq(f"{(1, 2)}", "(1, 2)")

# --- Expressions with various syntax ---

d = {"key": "value"}
assert.eq(f"{d['key']}", "value")
assert.eq(f"{str(42)}", "42")
assert.eq(f"{len('abc')}", "3")
assert.eq(f"{'hello'.upper()}", "HELLO")
assert.eq(f"{'yes' if True else 'no'}", "yes")
assert.eq(f"{'yes' if False else 'no'}", "no")
assert.eq(f"{(1 + 2) * 3}", "9")
assert.eq(f"{[x * 2 for x in [1, 2, 3]]}", "[2, 4, 6]")

# F-strings inside comprehensions
items = ["a", "b", "c"]
assert.eq([f"{x}!" for x in items], ["a!", "b!", "c!"])
assert.eq([f"{i}={v}" for i, v in enumerate(items)], ["0=a", "1=b", "2=c"])

fn = lambda x: x + 1
assert.eq(f"{fn(9)}", "10")

# Comparison operators inside expressions
assert.eq(f"{1 == 1}", "True")
assert.eq(f"{1 != 2}", "True")
assert.eq(f"{1 <= 2}", "True")
assert.eq(f"{2 >= 1}", "True")
assert.eq(f"{1 < 2}", "True")
assert.eq(f"{2 > 1}", "True")

# Nested string literals inside expressions
assert.eq(f"{'hello'}", "hello")
assert.eq(f"result: {'pass' if 1 > 0 else 'fail'}", "result: pass")

# --- Conversion specifiers (!s, !r) ---
# !s calls str(): strings pass through, non-strings get their str() representation.
# !r calls repr(): strings get quoted, non-strings are the same as !s.

# The difference: !r quotes strings, !s does not.
assert.eq(f"{'hello'!s}", "hello")
assert.eq(f"{'hello'!r}", '"hello"')

# For non-strings, !s and !r produce the same result.
assert.eq(f"{42!s}", "42")
assert.eq(f"{42!r}", "42")

# Conversion applies before format spec: !r produces '"hello"' (7 chars), then right-aligns.
assert.eq(f"{'hello'!r:>15}", '        "hello"')
assert.eq(f"{'hello'!s:>15}", "          hello")

# Conversion with various types
assert.eq(f"{True!r}", "True")
assert.eq(f"{None!r}", "None")

# --- Mixed bracket types in expressions ---
# Verifies the parser correctly tracks [], {}, () nesting inside f-string expressions.

d2 = {1: "one", 2: "two"}
assert.eq(f"{ d2[1] }", "one")
assert.eq(f"{ {1: 'a', 2: 'b'}[1] }", "a")
a = [10, 20, 30]
assert.eq(f"{a[0]}", "10")
assert.eq(f"{a[0] + a[1]}", "30")
t2 = (100, 200)
assert.eq(f"{t2[0]}", "100")
assert.eq(f"{str(42)[0]}", "4")
assert.eq(f"{ {1: [10, 20]}[1][0] }", "10")

# Dict literal inside expression with format spec
assert.eq(f"{ {1: 'a'}[1]:>5}", "    a")

# --- Additional expression coverage ---

# Unary operators
assert.eq(f"{-(-42)}", "42")

# Boolean logic
assert.eq(f"{not False}", "True")

# Membership operator
assert.eq(f"{1 in [1, 2, 3]}", "True")

# Nested function calls
assert.eq(f"{int(str(42))}", "42")

# Attribute access (struct)
obj = struct(name="test")
assert.eq(f"{obj.name}", "test")

# Single-quote reuse inside single-quoted f-string
d3 = {'y': 99}
assert.eq(f'{d3["y"]}', "99")

# --- Evaluation order ---
# Expressions are evaluated left to right.

results = []
def track(val):
    results.append(val)
    return val
s = f"{track('a')}{track('b')}{track('c')}"
assert.eq(results, ["a", "b", "c"])
assert.eq(s, "abc")

# --- Backslash escapes in literal portions ---

assert.eq(f"hello\tworld", "hello\tworld")
assert.eq(f"line1\nline2", "line1\nline2")
assert.eq(f"a\\b", "a\\b")
assert.eq(f"quote\"here", 'quote"here')
assert.eq(f"tab\there={x}", "tab\there=42")
assert.eq(f"nl\n{x}", "nl\n42")
assert.eq(f"\x41={x}", "A=42")
assert.eq(f"\u0041={x}", "A=42")
assert.eq(f"\101={x}", "A=42")

# --- Triple-quoted f-strings ---

assert.eq(f"""hello
{x}""", "hello\n42")
assert.eq(f"""line one
line {'two'}""", "line one\nline two")
assert.eq(f"""value: {x + 1}""", "value: 43")
assert.eq(f'''hello
{x}''', "hello\n42")
assert.eq(f'''line one
line {"two"}''', "line one\nline two")
assert.eq(f'''value: {x + 1}''', "value: 43")

# Expressions containing quote characters that match the outer triple-quote style
assert.eq(f"""{  "hello"  }""", "hello")
assert.eq(f"""{  "a" + "b"  }""", "ab")
assert.eq(f'''{"abc"}''', "abc")
assert.eq(f"""{d["key"]}""", "value")
assert.eq(f"""{  "x" if True else "y"  }""", "x")

# --- Raw f-strings ---

assert.eq(rf"hello\n {x}", "hello\\n 42")
assert.eq(fr"hello\n {x}", "hello\\n 42")

# --- Format specs ---

# Integer
assert.eq(f"{42:d}", "42")
assert.eq(f"{42:05d}", "00042")
assert.eq(f"{42:10d}", "        42")
assert.eq(f"{42:+d}", "+42")
assert.eq(f"{-42:+d}", "-42")
assert.eq(f"{42: d}", " 42")
assert.eq(f"{-42: d}", "-42")

# Float
assert.eq(f"{3.14159:.2f}", "3.14")
assert.eq(f"{3.14159:f}", "3.141590")
assert.eq(f"{3.14159:.0f}", "3")
assert.eq(f"{1.5e10:.2e}", "1.50e+10")

# General float (g/G): default precision is 6 significant digits (matches Python)
assert.eq(f"{3.141592653589793:g}", "3.14159")
assert.eq(f"{3.141592653589793:.10g}", "3.141592654")
assert.eq(f"{3.14159:.2g}", "3.1")
assert.eq(f"{1000000.0:g}", "1e+06")
assert.eq(f"{0.00001:g}", "1e-05")
assert.eq(f"{3.141592653589793:G}", "3.14159")
assert.eq(f"{1000000.0:G}", "1E+06")

# String alignment
assert.eq(f"{'hello':s}", "hello")
assert.eq(f"{'hi':>10}", "        hi")
assert.eq(f"{'hi':>10s}", "        hi")
assert.eq(f"{'hi':<10}", "hi        ")
assert.eq(f"{'hi':<10s}", "hi        ")
assert.eq(f"{'ab':>5}", "   ab")
assert.eq(f"{'ab':<5}", "ab   ")
assert.eq(f"{'ab':^5}", " ab  ")

# String precision truncates to N characters
assert.eq(f"{'hello':.3s}", "hel")
assert.eq(f"{'hello':.10s}", "hello")
assert.eq(f"{'hello':.0s}", "")
assert.eq(f"{'hello':>10.3s}", "       hel")
assert.eq(f"{'hello':.3}", "hel")  # no explicit type, still truncates strings

# Custom fill character
assert.eq(f"{'hi':*>10}", "********hi")
assert.eq(f"{'hi':*<10}", "hi********")
assert.eq(f"{'hi':*^10}", "****hi****")

# Hex, octal, binary
assert.eq(f"{255:x}", "ff")
assert.eq(f"{255:X}", "FF")
assert.eq(f"{255:o}", "377")
assert.eq(f"{255:b}", "11111111")

# Width with no type defaults based on value type
assert.eq(f"{42:>10}", "        42")
assert.eq(f"{4.5:02}", "4.5")
assert.eq(f"{4.5:010}", "00000004.5")
assert.eq(f"{4.5:+}", "+4.5")
# Starlark Float.String() uses %g, which may produce scientific notation.
assert.eq(f"{1000000.0:>20}", "               1e+06")

# Default alignment: numbers right-align, strings left-align (matches Python).
# Fill character requires an explicit align char in the spec.
# With no align char, test that the default is correct.
assert.eq(f"{42:10d}", "        42")      # numeric right-aligns by default
assert.eq(f"{'hi':10s}", "hi        ")    # string left-aligns by default
assert.eq(f"{42:*>10d}", "********42")    # explicit right-align with custom fill
assert.eq(f"{42:*<10d}", "42********")    # explicit left-align with custom fill
assert.eq(f"{'hi':*<10s}", "hi********")  # string with custom fill

# Zero/small width never truncates
assert.eq(f"{42:0d}", "42")
assert.eq(f"{'hi':0s}", "hi")
assert.eq(f"{42:1d}", "42")
assert.eq(f"{'hello':1s}", "hello")

# Explicit alignment with zero-pad: '0' flag sets fill='0' (matches Python)
assert.eq(f"{42:>05d}", "00042")

# Multiple format specs in one f-string
assert.eq(f"int={42:05d} float={3.14:.1f} str={'ok':>5}", "int=00042 float=3.1 str=   ok")

# UTF-8 alignment -- padding should count characters, not bytes
accent_e = "\u00e9"  # e-acute, 2 bytes in UTF-8
assert.eq(f"{accent_e:>5}", "    " + accent_e)

# Sign and width on e/E/x/X/o/b format types
assert.eq(f"{3.14:+.2e}", "+3.14e+00")
assert.eq(f"{3.14:+10.2e}", " +3.14e+00")
assert.eq(f"{255:+x}", "+ff")
assert.eq(f"{255:10x}", "        ff")
assert.eq(f"{255:+10o}", "      +377")
assert.eq(f"{255: x}", " ff")
assert.eq(f"{255: o}", " 377")
assert.eq(f"{255: b}", " 11111111")

# Space sign with width (sign absorbed into width, not prepended)
assert.eq(f"{255: 10x}", "        ff")
assert.eq(f"{-255: 10x}", "       -ff")

# Alternate form (#) produces 0x/0o/0b prefixes
assert.eq(f"{255:#x}", "0xff")
assert.eq(f"{255:#X}", "0XFF")
assert.eq(f"{255:#o}", "0o377")
assert.eq(f"{255:#b}", "0b11111111")

# Alternate form with width: prefix counts toward total width
assert.eq(f"{255:#010b}", "0b11111111")   # 10 chars total including 0b
assert.eq(f"{255:#06x}", "0x00ff")        # 6 chars total including 0x
assert.eq(f"{255:#06o}", "0o0377")        # 6 chars total including 0o
assert.eq(f"{7:#010b}", "0b00000111")     # zero-padded binary

# Small widths with alternate form: prefix alone meets or exceeds width
assert.eq(f"{7:#2x}", "0x7")
assert.eq(f"{7:#1x}", "0x7")
assert.eq(f"{7:#2o}", "0o7")
assert.eq(f"{7:#1o}", "0o7")
assert.eq(f"{7:#2b}", "0b111")
assert.eq(f"{7:#1b}", "0b111")

# Alternate form with space-padded width: prefix counts toward total width
assert.eq(f"{255:#10x}", "      0xff")
assert.eq(f"{-255:#10x}", "     -0xff")
assert.eq(f"{255: #10x}", "      0xff")

---
# option:fstring
# Format spec errors -- separated because assert.fails errors terminate the chunk
# if they occur at parse time.

load("assert.star", "assert")

assert.fails(lambda: f"{42:j}", "unsupported format type")
assert.fails(lambda: f"{'hello':d}", "'d' requires int")
assert.fails(lambda: f"{'hello':.2f}", "requires number")
assert.fails(lambda: f"{[1,2]:d}", "'d' requires int")
assert.fails(lambda: f"{3.7:d}", "'d' requires int")
assert.fails(lambda: f"{-2.9:d}", "'d' requires int")

# Error message should name the actual format type, not always 'd'
assert.fails(lambda: f"{'hello':x}", "'x' requires int")
assert.fails(lambda: f"{'hello':o}", "'o' requires int")
assert.fails(lambda: f"{'hello':b}", "'b' requires int")

# Excessive width/precision
assert.fails(lambda: f"{42:99999999999999999d}", "width too large")
assert.fails(lambda: f"{3.14:.99999999999999999f}", "precision too large")
