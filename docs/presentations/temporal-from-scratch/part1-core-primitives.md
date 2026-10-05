---
marp: true
theme: default
paginate: true
footer: "Temporal from Scratch - Part 1"
style: |
  section {
    background-color: #111;
    color: #e8e8e8;
    font-family: Georgia, serif;
  }
  code {
    background-color: transparent;
    color: #e8e8e8;
    font-family: Menlo, Monaco, monospace;
    font-size: 0.9em;
  }
  pre {
    background-color: #1a1a1a;
    border-left: 3px solid #76b900;
    padding-left: 1em;
  }
  h1 {
    font-weight: normal;
    border-bottom: 1px solid #444;
    color: #76b900;
  }
  h2 {
    font-weight: normal;
    color: #ccc;
  }
  strong {
    font-weight: 600;
  }
  table {
    font-size: 0.8em;
    border-collapse: collapse;
    background-color: #111;
    color: #e8e8e8;
  }
  th {
    background-color: #222;
    color: #76b900;
    border-bottom: 1px solid #444;
    padding: 0.5em 1em;
    text-align: left;
  }
  td {
    background-color: #111;
    color: #e8e8e8;
    border-bottom: 1px solid #333;
    padding: 0.5em 1em;
  }
  ul {
    font-size: 0.95em;
  }
---

# Temporal from Scratch
## Part 1: Core Primitives

---

# The Problem

```go
func ProcessOrder(order Order) error {
    payment, err := chargeCard(order.Card, order.Total)
    if err != nil {
        return err
    }

    err = shipItems(order.Items, order.Address)
    if err != nil {
        refundCard(payment.ID) // What if this crashes too?
        return err
    }

    return nil
}
```

What happens when `shipItems` crashes?

---

# The Problem (cont.)

- Payment was charged
- Shipment never started
- Process died mid-execution
- State is gone

How do we pick up where we left off?

---

# Event Sourcing

Every scheduling decision becomes an immutable event:

```
1. WorkflowStarted      { input: order }
2. ActivityScheduled    { name: "chargeCard" }
3. ActivityCompleted    { result: payment }
4. ActivityScheduled    { name: "shipItems" }
   <crash>
```

On restart: replay the log, skip completed work, continue from event 4.

---

# The Durable Workflow

```go
func ProcessOrder(ctx workflow.Context, order Order) error {
    var payment Payment
    err := workflow.ExecuteActivity(ctx, "chargeCard", order.Card, order.Total).Get(ctx, &payment)
    if err != nil {
        return err
    }

    err = workflow.ExecuteActivity(ctx, "shipItems", order.Items, order.Address).Get(ctx, nil)
    if err != nil {
        workflow.ExecuteActivity(ctx, "refundCard", payment.ID).Get(ctx, nil)
        return err
    }

    return nil
}
```

Same code. Different execution model.

---

# What Changed?

| Before | After |
|--------|-------|
| Direct function calls | Activity scheduling |
| State in memory | State in event log |
| Crash = lost work | Crash = replay and continue |
| One execution | Potentially many executions |

---

# The Event Log is Portable State

```
┌─────────────┐      ┌─────────────┐      ┌─────────────┐
│  Worker A   │      │  Worker B   │      │  Worker C   │
│  (crashes)  │      │ (picks up)  │      │ (continues) │
└──────┬──────┘      └──────┬──────┘      └──────┬──────┘
       │                    │                    │
       └────────────────────┼────────────────────┘
                            │
                     ┌──────▼──────┐
                     │  Event Log  │
                     │  (durable)  │
                     └─────────────┘
```

Any worker can replay the log and continue execution.

---

# Execution Across Machines

Worker A processes events 1-5, then crashes.

```
Event Log: [WorkflowStarted, ActivityScheduled, ActivityCompleted,
            ActivityScheduled, ActivityCompleted]
```

Worker B (different machine) loads the log, replays, continues from event 5.

The workflow doesn't know or care which machine runs it.

---

# Surviving Deployments

Monday: Deploy v1.0. Workflow starts, schedules activity, yields.

```
Event Log: [WorkflowStarted, ActivityScheduled]
```

Tuesday: Deploy v1.1. All workers restart. Workflow continues.

```
Worker loads log → Replays → Schedules next activity → Continues
```

The event log survives deployments. Workers are stateless.

---

# Weeks, Months, Years

```go
func LongRunningWorkflow(ctx workflow.Context) error {
    workflow.ExecuteActivity(ctx, "StartProcess", req).Get(ctx, nil)

    workflow.Sleep(ctx, 30 * 24 * time.Hour)  // Sleep 30 days

    workflow.ExecuteActivity(ctx, "CheckStatus", req).Get(ctx, nil)

    workflow.Sleep(ctx, 365 * 24 * time.Hour) // Sleep 1 year

    return workflow.ExecuteActivity(ctx, "FinalCleanup", req).Get(ctx, nil)
}
```

Workers restart hundreds of times. Deployments happen weekly.
The workflow wakes up on schedule every time.

---

# Workflows are State Machines over the Event Log

1. **State lives in the event log**
2. **Workers are stateless** and interchangeable
3. **Replay reconstructs** any point in execution
4. **Timers are durable** and don't depend on application state

---

# Single-Threaded Execution

One workflow = one fiber

```
        Workflow Code
             │
             ▼
    ┌────────────────┐
    │     Fiber      │
    │  (one at a     │
    │   time runs)   │
    └────────────────┘
             │
             ▼
      Event Log
```

Sequential execution. Blocking calls. No concurrency (yet).

---

# Yield Points

Operations that block workflow progress:

- `Await(ctx, checkFn)` - wait for condition
- `Future.Get(ctx)` - wait for result
- `Sleep(ctx, duration)` - wait for time

At each yield point, the scheduler can:
1. Check for new events
2. Advance logical time
3. Decide what happens next

---

# Await: The Universal Primitive

```go
func Await(ctx workflow.Context, checkFn func() bool) {
    for {
        if checkFn() {
            return
        }
        ctx.Yield()  // Let scheduler run
    }
}
```

Loop until condition is true. Yield between checks.

---

# Future.Get()

```go
func (f *activityFuture) Get(ctx workflow.Context) (T, error) {
    Await(ctx, func() bool {
        events := ctx.GetByScheduledID(f.scheduledID)
        for _, ev := range events {
            switch e := ev.(type) {
            case ActivityCompleted:
                f.result = decode(e.Result)
                return true
            case ActivityFailed:
                f.err = e.Error
                return true
            }
        }
        return false
    })
    return f.result, f.err
}
```

Await until completion event appears.

---

# Activities

Side effects live outside the deterministic bubble.

Activities can:
- Call external APIs
- Access databases
- Generate random values
- Read wall-clock time

The workflow schedules activities. Workers execute them.

---

# Registering Activities

```go
// Activity is a regular function with context.Context
func ChargeCard(ctx context.Context, card Card, amount int) (Payment, error) {
    return stripe.Charge(card, amount)
}

// Register with the worker
w := worker.New(client, "task-queue", worker.Options{})
w.RegisterActivity(ChargeCard)
```

Activities are functions. Workers execute them.

---

# ExecuteActivity

```go
func ProcessOrder(ctx workflow.Context, order Order) error {
    // Schedule the activity, get a Future
    future := workflow.ExecuteActivity(ctx, "ChargeCard", order.Card, order.Total)

    // Block until result is ready
    var payment Payment
    err := future.Get(ctx, &payment)
    if err != nil {
        return err
    }

    // Use the result
    fmt.Println("Payment ID:", payment.ID)
    return nil
}
```

`ExecuteActivity()` returns a Future. `Get()` blocks until completion.

---

# Activity Lifecycle

```
┌─────────────────┐
│   Workflow      │
│   schedules     │
│   activity      │
└────────┬────────┘
         │
         ▼
┌─────────────────┐     ┌─────────────────┐
│  ActivitySched  │────▶│   Activity      │
│  event written  │     │   Worker runs   │
└─────────────────┘     │   the function  │
                        └────────┬────────┘
                                 │
                                 ▼
                        ┌─────────────────┐
                        │ ActivityCompleted│
                        │ event written   │
                        └─────────────────┘
```

---

# Activity Events

```go
type ActivityScheduled struct {
    BaseEvent
    Name          string
    Input         []byte
    RetryPolicy   *RetryPolicyPayload
    TimeoutPolicy *TimeoutPolicyPayload
    ScheduledAt   time.Time
}

type ActivityCompleted struct {
    BaseEvent
    Result []byte
}

type ActivityFailed struct {
    BaseEvent
    Error *Error
}
```

---

# Timers

```go
func Sleep(ctx Context, d time.Duration) {
    NewTimer(ctx, d).Get(ctx)
}

func NewTimer(ctx Context, d time.Duration) Future[time.Time] {
    fireAt := ctx.WorkflowTime().Add(d)
    scheduledID := ctx.EmitTimerScheduled(d, fireAt)
    return newTimerFuture(scheduledID)
}
```

Timers are durable. Sleep for a week. Restart the process. Wake up on time.

---

# Timer Events

```go
type TimerScheduled struct {
    BaseEvent
    Duration time.Duration
    FireAt   time.Time
}

type TimerFired struct {
    BaseEvent
    FiredAt time.Time
}
```

Timer worker polls for due timers, writes `TimerFired` events.

---

# What "Determinism" Means

Determinism is about the **sequence of events**, not the code path.

```go
// This is fine:
if order.Total > 1000 {
    workflow.ExecuteActivity(ctx, "NotifyManager", order).Get(ctx, nil)
}
workflow.ExecuteActivity(ctx, "ChargeCard", order).Get(ctx, &payment)
```

The condition can evaluate differently on replay (if `order` changed).
What matters: the workflow produces the same event sequence.

---

# Determinism: Same Events, Same Order

First execution:
```
1. ActivityScheduled { name: "notifyManager" }
2. ActivityScheduled { name: "chargeCard" }
```

Replay must produce:
```
1. ActivityScheduled { name: "notifyManager" }
2. ActivityScheduled { name: "chargeCard" }
```

The workflow can take any code path. The events must match.

---

# What Breaks Determinism

```go
// BAD: Different events on replay
if time.Now().Hour() < 12 {
    workflow.ExecuteActivity(ctx, "MorningActivity", req).Get(ctx, nil)
} else {
    workflow.ExecuteActivity(ctx, "AfternoonActivity", req).Get(ctx, nil)
}
```

First run at 10am: schedules `MorningActivity`
Replay at 3pm: schedules `AfternoonActivity`

Event sequence changed. Replay fails.

---

# Determinism Rules

**Forbidden inside workflows:**
- `time.Now()` - use `workflow.Now(ctx)`
- `rand.Int()` - use `workflow.SideEffect()`
- `go func()` - use `workflow.Go()`
- HTTP calls - use activities
- Database queries - use activities

These produce different results on each call, changing the event sequence.

---

# Now(ctx)

```go
func Now(ctx Context) time.Time {
    return ctx.WorkflowTime()  // Logical time, not wall clock
}
```

During replay, `Now()` returns the same time as the original execution.

---

# SideEffect

```go
func SideEffect[T any](ctx Context, fn func() T) T {
    recorded, err := ctx.Record(TypeSideEffectRecorded, func() Event {
        result := fn()  // Only called on first execution
        return SideEffectRecorded{Result: encode(result)}
    })

    return decode(recorded.Result)
}
```

First execution: call fn, record result.
Replay: return recorded result.

---

# Replay vs Live Execution

A workflow runs in two modes:

**Live Execution**: No history exists. Every operation generates new events.

**Replay**: History exists. Operations return recorded events until history is exhausted, then switch to live.

The workflow code is the same. The mode determines behavior.

---

# Live Execution

```
Workflow starts fresh. History is empty.

workflow.ExecuteActivity(ctx, "ChargeCard", req)
  → No history → Generate ActivityScheduled event
  → Write to event log
  → Return Future

future.Get(ctx, &result)
  → Yield, wait for ActivityCompleted event
  → Worker executes activity, writes result
  → Future resolves
```

Every operation creates new events.

---

# Replay

```
Workflow restarts. History has 3 events.

workflow.ExecuteActivity(ctx, "ChargeCard", req)
  → History has ActivityScheduled at position 0
  → Return recorded event (don't generate new one)
  → Return Future with scheduledID from history

future.Get(ctx, &result)
  → History has ActivityCompleted
  → Future resolves immediately (no waiting)
```

Operations return recorded events. No new events until history exhausted.

---

# The Transition Point

```
History: [ActivityScheduled, ActivityCompleted, ActivityScheduled]
                                                       ↑
                                              replayIdx = 2

workflow.ExecuteActivity(ctx, "ShipItems", req)
  → Return recorded ActivityScheduled (position 2)
  → replayIdx = 3

future.Get(ctx, &result)
  → No ActivityCompleted in history yet
  → Yield, wait for external completion
  → <now in live mode>
```

Replay catches up to where we crashed. Live execution continues.

---

# The Replay Algorithm

Two event streams:

```go
type executionState struct {
    allEvents       []Event  // Complete history
    schedulerEvents []Event  // Events that trigger decisions
    replayIdx       int      // Position in schedulerEvents
}
```

Why two streams?

---

# Scheduler Events vs All Events

**Scheduler events**: Events that the workflow code generates.
```
ActivityScheduled, TimerScheduled, SideEffectRecorded,
ChildWorkflowScheduled, WorkflowCompleted, WorkflowFailed
```

**Non-scheduler events**: Events generated externally (by workers).
```
ActivityStarted, ActivityCompleted, ActivityFailed,
TimerFired, SignalReceived, WorkflowTaskScheduled
```

---

# Why Separate Them?

Replay validates that workflow code produces the same events.

```go
// Workflow code does this:
workflow.ExecuteActivity(ctx, "DoWork", req)  // → generates ActivityScheduled
```

Workflow code does not generate `ActivityCompleted`. Workers do.
We only validate events the workflow controls.

---

# The replayIdx Pointer

```
schedulerEvents: [ActivityScheduled, ActivityScheduled, TimerScheduled]
                        ↑
                   replayIdx = 0

workflow.ExecuteActivity(ctx, "DoWork", req)
  → Expected: ActivityScheduled at position 0? Yes.
  → Return recorded event, advance replayIdx

replayIdx = 1
```

Walk through scheduler events in order. Validate each one.

---

# Record()

```go
func (r *recorder) Record(eventType string, generate func() Event) (Event, error) {
    if r.replayIdx < len(r.schedulerEvents) {
        recorded := r.schedulerEvents[r.replayIdx]
        if recorded.EventType() != eventType {
            return nil, &NondeterminismError{
                Expected: recorded.EventType(),
                Got:      eventType,
            }
        }
        r.replayIdx++
        return recorded, nil  // Return historical event
    }

    // Beyond history: generate new event
    event := generate()
    r.pending = append(r.pending, event)
    return event, nil
}
```

---

# NondeterminismError

```go
type NondeterminismError struct {
    WorkflowID string
    RunID      string
    EventSeq   int
    Expected   string
    Got        string
}
```

If workflow code changes and schedules different events, replay fails.

This catches bugs. Determinism is enforced.

---

# Visibility Boundary

```go
func (s *state) GetByScheduledID(scheduledID int) []Event {
    var result []Event
    for _, ev := range s.allEvents {
        if ev.ScheduledByID == scheduledID &&
           ev.ID <= s.visibilityBoundary {
            result = append(result, ev)
        }
    }
    return result
}
```

Futures only see events up to the visibility boundary.
Prevents seeing events generated during current replay phase.

---

# Event Types Summary

**Workflow lifecycle:**
- WorkflowStarted, WorkflowCompleted, WorkflowFailed

**Activities:**
- ActivityScheduled, ActivityStarted, ActivityCompleted, ActivityFailed

**Timers:**
- TimerScheduled, TimerFired, TimerCancelled

**Other:**
- SideEffectRecorded, SignalReceived, ChildWorkflowScheduled, ...

---

# Part 1 Recap

1. **Event sourcing** turns ephemeral state into durable history
2. **Yield points** are where the scheduler takes control
3. **Activities** execute side effects outside the deterministic bubble
4. **Timers** are durable sleep
5. **Determinism** is enforced via event type matching during replay

---

# Next: Part 2

Concurrency, Signals, and Selectors

How do multiple fibers run in a deterministic workflow?
