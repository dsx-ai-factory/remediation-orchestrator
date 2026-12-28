# typed Starlark builtin

The `typed` package implements Remediation Orchestrator's `typed` Starlark builtin. Workflow scripts use it to declare small runtime-visible contracts for values that already have an intended shape.

`typed` is not a static type system and it does not change Starlark semantics. It is a set of ordinary Go-backed Starlark values that can validate constructed records, describe nested shapes, and provide metadata for docs and REPL completion.

## Public Starlark surface

Scripts get these contract values and constructors through the `typed` builtin:

```python
typed.struct(...)
typed.bool
typed.float
typed.int
typed.str
typed.optional(...)
typed.list(...)
typed.dict(...)
typed.any
```

Use `typed.any` for intentionally loose values such as JSON-like payloads or branch-dependent shapes. Use `typed.list(...)` and `typed.dict(...)` when scripts depend on nested container contents.

## Defining records

`typed.struct(...)` declares a record-shaped contract and returns a callable constructor. The struct declaration is keyword-only: each keyword is a field name, and each value is another `typed` contract.

```python
ValidationOutcome = typed.struct(
    success = typed.bool,
    suggestion = typed.optional(typed.str),
    message = typed.optional(typed.str),
)

def _return_success():
    return ValidationOutcome(success = True)

def _return_failure(suggestion, message):
    return ValidationOutcome(
        success = False,
        suggestion = suggestion,
        message = message,
    )
```

Constructed values are struct-like Starlark values with normal dot access:

```python
outcome = _return_failure("send_to_engineer", "health check failed")
print(outcome.success)     # prints: False
print(outcome.suggestion)  # prints: send_to_engineer
```

Optional fields may be omitted. When an optional field has no explicit default, omitted values are stored as `None`:

```python
Person = typed.struct(
    name = typed.str,
    nickname = typed.optional(typed.str),
    state = typed.optional(typed.str, default = "new"),
)

person = Person(name = "Ada")

# person.nickname == None
# person.state == "new"
```

## Nested shapes

Contracts compose by passing one contract into another:

```python
HealthAlertMessage = typed.struct(
    issue_category = typed.str,
    summary = typed.str,
    details = typed.str,
)

BrokenInstance = typed.struct(
    canonical_name = typed.str,
    message = HealthAlertMessage,
    machine_labels = typed.dict(typed.str, typed.str),
    related_nodes = typed.list(typed.str),
)
```

Nested struct contracts are also used for metadata. If a REPL session has a value built from `BrokenInstance`, completion can offer `message`, and then `message.summary`, because the contract still exists at runtime.

## Validation behavior

Validation happens when a typed constructor is called or when a typed container contract validates a value:

```python
Person = typed.struct(name = typed.str)

Person(name = "Ada")  # ok
Person(name = 42)     # error: typed.struct.name: expected typed.str, got int
Person(age = 42)      # error: typed.struct: unknown field "age"
Person()              # error: typed.struct: missing required fields: name
```

The current implementation returns concrete Starlark errors. It does not try to prove all script paths ahead of time, and it does not validate values assigned to ordinary untyped variables.

## Implementation concepts

The central implementation idea is a `contract`: a Go-backed Starlark value that can validate another Starlark value. Every public `typed` declaration is represented as a contract internally.

Primitive contracts such as `typed.str` and `typed.int` validate raw values directly. Wrapper contracts such as `typed.optional(...)`, `typed.list(...)`, and `typed.dict(...)` hold inner contracts and delegate validation to them with a more specific path in the error message.

`typed.struct(...)` is both a contract and a callable constructor. Calling it validates keyword fields, fills omitted optional fields, and returns a `structValue` that keeps a pointer to the contract that created it. That retained contract is what lets the runtime later recover field metadata for REPL completion.

The public Go API is intentionally narrow:

- `Module` is the Starlark module installed by `scriptrt`.
- `ValueAttributes(...)` projects typed struct values into field metadata for REPL variables and nested completion.

## Mirrored surfaces

There is one important manual mirror outside this package:

- `core_builtin_docs.go` contains hand-written docs for generated help and completion surfaces.

`scriptrt` imports `typed.Module` once, so new module members added to `Module` are automatically part of the runtime builtin. The docs surface is hand-written; when the Starlark API gains or loses a member, update `core_builtin_docs.go`, the package tests, and REPL metadata behavior when relevant.

## Design boundaries

Keep `typed` focused on declarative value contracts and record metadata. It should answer "what shape does this value have?" and "is this value valid for that shape?"

APIs that execute work, mutate external state, schedule workflows, or wrap control flow belong in the module that owns that behavior. Adding those capabilities to `typed` would change it from a contract module into a mixed contract-and-capability module, so make that an explicit design decision rather than a convenience addition.
