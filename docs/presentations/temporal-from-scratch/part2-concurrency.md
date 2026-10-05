---
marp: true
theme: default
paginate: true
footer: "Temporal from Scratch - Part 2"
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
## Part 2: Fibers, Channels & Selectors

---

# Why Concurrency?

```go
func ProcessOrders(ctx Context, orders []Order) error {
    for _, order := range orders {
        workflow.ExecuteActivity(ctx, "ProcessOrder", order).Get(ctx, nil)  // Sequential
    }
    return nil
}
```

100 orders at 1 second each = 100 seconds.

---

# Fan-Out Pattern

```go
func ProcessOrders(ctx Context, orders []Order) error {
    var futures []workflow.Future
    for _, order := range orders {
        f := workflow.ExecuteActivity(ctx, "ProcessOrder", order)
        futures = append(futures, f)
    }

    for _, f := range futures {
        err := f.Get(ctx, nil)  // Wait for each
        if err != nil {
            return err
        }
    }
    return nil
}
```

Schedule all, then wait. Parallel execution.

---

# The Concurrency Problem

How do we run multiple things at once deterministically?

- Goroutines? Non-deterministic scheduling.
- Multiple processes? Coordination nightmare.
- Real threads? Race conditions.

---

# Fibers

Cooperative coroutines with explicit yield points.

```
     Scheduler
         │
    ┌────┴────┐
    │         │
  Fiber 1   Fiber 2
    │         │
    ▼         ▼
  (runs)   (waiting)
```

One fiber runs at a time. Scheduler chooses who runs next.

---

# Why Fibers Work

1. **Deterministic scheduling** - consistent execution order
2. **No race conditions** - only one fiber runs at a time
3. **Safe memory sharing** - no locks needed
4. **Controlled yield** - fibers decide when to yield

---

# The Fiber Struct

```go
type fiber struct {
    wake         chan chan bool  // scheduler sends acker, fiber replies
    currentAcker chan bool       // current acknowledgment channel
}
```

The `chan chan bool` is the key insight:
- Scheduler sends an acker channel to wake the fiber
- Fiber replies `false` (yielding) or `true` (done)

---

# yield()

```go
func (f *fiber) yield() {
    if f.currentAcker != nil {
        f.currentAcker <- false  // "I'm yielding, not done"
    }
    acker, ok := <-f.wake        // Wait for scheduler
    if !ok {
        runtime.Goexit()         // Scheduler closed us
    }
    f.currentAcker = acker
}
```

Send acknowledgment. Wait for wake signal. Continue.

---

# wakeup()

```go
func (f *fiber) wakeup() (alive bool) {
    acker := make(chan bool)
    f.wake <- acker       // Send wake signal with new acker
    done := <-acker       // Wait for fiber to respond
    return !done          // alive = not done
}
```

Create acker. Send it. Wait for response.

---

# launch()

```go
func (f *fiber) launch(fn func()) {
    go func() {
        acker, ok := <-f.wake    // Wait for first wake
        if !ok {
            return
        }
        f.currentAcker = acker
        fn()                     // Run the user function
        f.currentAcker <- true   // "I'm done"
    }()
}
```

Start goroutine. Wait for wake. Run. Signal completion.

---

# Fiber Lifecycle

```
┌─────────────────────────────────────────────────────┐
│                     Scheduler                        │
│                                                     │
│   1. Send acker ──────────────────▶ Fiber wakes    │
│                                          │          │
│                                          ▼          │
│                                    Fiber runs       │
│                                          │          │
│   2. Receive ack ◀────────────────── Fiber yields  │
│      (false = yielding)                             │
│      (true = terminated)                            │
└─────────────────────────────────────────────────────┘
```

---

# The Scheduler Struct

```go
type Scheduler struct {
    fibers          []*fiber
    fiberSpawned    bool  // a fiber was spawned this round
    fiberTerminated bool  // a fiber terminated this round
    progress        bool  // progress was signaled this round
}
```

Tracks all active fibers and round state.

---

# The Scheduler Loop

```go
func (s *Scheduler) advance() {
    for {
        s.fiberSpawned = false
        s.fiberTerminated = false
        s.progress = false

        for i := 0; i < len(s.fibers); i++ {
            alive := s.fibers[i].wakeup()
            if !alive {
                s.fibers[i] = nil
                s.fiberTerminated = true
            }
        }
        s.fibers = removeNils(s.fibers)

        allDone := len(s.fibers) == 0
        quiescent := !s.fiberSpawned && !s.fiberTerminated && !s.progress
        if allDone || quiescent { break }
    }
}
```

Loop until we've exhausted all possible work.

---

# Quiescence

```go
quiescent := !s.fiberSpawned && !s.fiberTerminated && !s.progress
```

**Quiescence = "we've done all the work we can with current state."**

A round with no changes means:
- No fiber spawned or terminated
- No internal communication unblocked a waiter (channels)
- All fibers are blocked on futures not ready in current state

Time to commit our generated events and return.

---

# The Advance() Cycle

```
     ┌─────────────────────────────────────────────┐
     │              Workflow Task                   │
     │  (current state + any new completion events) │
     └─────────────────────────────────────────────┘
                         │
                         ▼
                   ┌──────────┐
                   │ Advance()│  Run fibers on existing state
                   └──────────┘  until quiescence
                         │
                         ▼
              ┌─────────────────────┐
              │ Commit new events   │  (ScheduleActivity, StartTimer...)
              └─────────────────────┘
                         │
                         ▼
              External systems execute
              (activity runs, timer fires)
                         │
                         ▼
                  Next workflow task...
```

---

# The Context

```go
type Ctx struct {
    s *Scheduler
    f *fiber
}

func (c *Ctx) SignalProgress() {
    c.s.progress = true
}
```

Connects fibers to the scheduler.

`SignalProgress()` prevents quiescence when internal communication
(channels) unblocks a fiber - that fiber needs another round to run.

---

# Go(): Spawning Fibers

```go
func (c *Ctx) Go(fn func(*Ctx)) {
    f := newFiber()
    ctx := &Ctx{s: c.s, f: f}
    f.launch(func() { fn(ctx) })
    c.s.fibers = append(c.s.fibers, f)
    c.s.fiberSpawned = true
}
```

Create fiber. Launch it. Add to scheduler. Mark spawned.

---

# Await(): Blocking on Conditions

```go
func (c *Ctx) Await(checkFn func() bool) {
    for !checkFn() {
        c.f.yield()
    }
}
```

Check condition. If false, yield. Repeat until true.

This is the foundation for all blocking operations.

---

# Memory Sharing

```go
func Workflow(ctx *Ctx) {
    results := make([]int, 3)

    for i := 0; i < 3; i++ {
        idx := i
        ctx.Go(func(ctx *Ctx) {
            results[idx] = compute(idx)  // Safe!
        })
    }

    ctx.Await(func() bool {
        return allNonZero(results)
    })
}
```

Only one fiber runs at a time. No data races.

---

# Demo: Cooperative Scheduling

```go
s.Run(func(ctx *Ctx) {
    order = append(order, 1)
    ctx.Go(func(ctx *Ctx) {
        order = append(order, 2)
    })
    order = append(order, 3)
    ctx.Await(func() bool { return len(order) >= 3 })
    order = append(order, 4)
})
// Result: [1, 3, 2, 4]
```

Parent runs → spawns child → continues → yields → child runs → parent resumes.

---

# Why Not Go Channels?

```go
// This would NOT work:
ch := make(chan int)

Go(ctx, func(ctx *Ctx) {
    ch <- 42  // Blocks on Go channel, not fiber yield!
})

<-ch  // Deadlock - fiber never yielded to let sender run
```

Go channels block the goroutine, not the fiber. The scheduler
never gets control back to run other fibers.

We need channels that yield to the scheduler when blocking.

---

# Channels: Fiber-Safe Communication

```go
type Channel[T any] struct {
    sendWaiters []*waiter[T]
    recvWaiters []*waiter[T]
    closed      bool
}

type waiter[T any] struct {
    value T
    ready bool
    ok    bool
}
```

Queues of waiting senders and receivers. Blocking = Await loop.

---

# Channel Send

```go
func (ch *Channel[T]) Send(ctx *Ctx, value T) {
    // Fast path: receiver already waiting
    if len(ch.recvWaiters) > 0 {
        recv := ch.recvWaiters[0]
        ch.recvWaiters = ch.recvWaiters[1:]
        recv.value = value
        recv.ok, recv.ready = true, true
        ctx.SignalProgress()
        return
    }
    // Slow path: wait for a receiver
    w := &waiter[T]{value: value}
    ch.sendWaiters = append(ch.sendWaiters, w)
    ctx.Await(func() bool { return w.ready })
}
```

---

# Channel Receive

```go
func (ch *Channel[T]) Receive(ctx *Ctx) (T, bool) {
    // Fast path: sender already waiting
    if len(ch.sendWaiters) > 0 {
        sender := ch.sendWaiters[0]
        ch.sendWaiters = ch.sendWaiters[1:]
        value := sender.value
        sender.ready = true
        ctx.SignalProgress()
        return value, true
    }
    // Slow path: wait for a sender
    w := &waiter[T]{}
    ch.recvWaiters = append(ch.recvWaiters, w)
    ctx.Await(func() bool { return w.ready })
    return w.value, w.ok
}
```

---

# Channel Demo

```go
s.Run(func(ctx *Ctx) {
    ch := NewChannel[int]()

    ctx.Go(func(ctx *Ctx) {
        for i := 1; i <= 3; i++ {
            ch.Send(ctx, i)
        }
        ch.Close()
    })

    for {
        v, ok := ch.Receive(ctx)
        if !ok { break }
        fmt.Println(v)  // 1, 2, 3
    }
})
```

Producer sends, consumer receives. Rendezvous blocking.

---

# Futures: Awaitable Values

```go
type Future[T any] interface {
    Get(ctx *Ctx) (T, error)
}

type ValueFuture[T any] struct {
    value T
    ready bool
}

func (f *ValueFuture[T]) Get(ctx *Ctx) (T, error) {
    ctx.Await(func() bool { return f.ready })
    return f.value, nil
}
```

Block until the value is available.

---

# Selectors: Wait for First

```go
type Selector struct {
    cases  []*selectorCase
    winner *selectorCase
}

type selectorCase struct {
    run    func(ctx *Ctx)  // blocks on the future
    invoke func()          // callback when this case wins
    fired  bool            // already fired?
}
```

Race multiple futures. First to complete wins.

---

# AddFuture

```go
func AddFuture[T any](s *Selector, f Future[T], callback func(T, error)) {
    var result T
    var err error

    cas := &selectorCase{}
    cas.run = func(ctx *Ctx) {
        result, err = f.Get(ctx)      // Block on future
        if s.winner == nil {
            s.winner = cas            // First to complete wins
            ctx.SignalProgress()
        }
    }
    cas.invoke = func() { callback(result, err) }
    s.cases = append(s.cases, cas)
}
```

---

# Select

```go
func (s *Selector) Select(ctx *Ctx) {
    s.winner = nil

    // Spawn a fiber for each pending case
    for _, c := range s.cases {
        if c.fired { continue }
        cas := c
        ctx.Go(func(ctx *Ctx) { cas.run(ctx) })
    }

    // Wait for any future to complete
    ctx.Await(func() bool { return s.winner != nil })

    s.winner.fired = true
    s.winner.invoke()
}
```

Spawn race fibers. Wait for winner. Invoke callback.

---

# Selector Demo: Timeout

```go
s.Run(func(ctx *Ctx) {
    work := NewValueFuture[int]()
    timeout := NewValueFuture[bool]()

    ctx.Go(func(ctx *Ctx) { timeout.Resolve(true) })  // Timeout wins

    sel := NewSelector()
    AddFuture(sel, work, func(v int, err error) {
        fmt.Println("Work done:", v)
    })
    AddFuture(sel, timeout, func(_ bool, _ error) {
        fmt.Println("Timed out!")
    })
    sel.Select(ctx)  // Prints "Timed out!"
})
```

---

# Determinism Through Cooperation

| Goroutines | Fibers |
|------------|--------|
| Preemptive | Cooperative |
| OS schedules | Workflow schedules |
| Non-deterministic | Deterministic |
| Need locks | No locks needed |
| Race conditions | Safe sharing |

---

# Part 2 Recap

1. **Fibers** are cooperative coroutines with consistent ordering
2. **Scheduler** wakes fibers round-robin until quiescence
3. **Go()** spawns child fibers within the same workflow
4. **Await()** blocks until a condition is true
5. **Channels** provide fiber-safe communication
6. **Selectors** wait for the first of N futures

---

# Where Does Replay Fit?

The fiber scheduler is **deterministic by construction**.

Given the same inputs, fibers execute in the same order every time.

But we haven't mentioned replay once. Why?

---

# Replay Lives in the Event Log

```
┌─────────────────────────────────────────────────────────┐
│                     Event Log                            │
│  [ActivityScheduled] [ActivityCompleted] [TimerFired]   │
└─────────────────────────────────────────────────────────┘
                          │
                          ▼
┌─────────────────────────────────────────────────────────┐
│                   Fiber Scheduler                        │
│         (deterministic execution engine)                 │
└─────────────────────────────────────────────────────────┘
```

The event log feeds the same events → scheduler produces the same results.

Replay is just "run the scheduler with historical events."

---

# Separation of Concerns

| Layer | Responsibility |
|-------|----------------|
| **Event Log** | Durability, replay, event ordering |
| **Fiber Scheduler** | Deterministic execution, concurrency |
| **Workflow Code** | Business logic |

The scheduler doesn't know if it's replaying or running fresh.
It just executes fibers given the current event state.

This separation makes the system easier to reason about and test.

---

# Next: Part 3

The Rest of the Owl

Child workflows, workers, store interface, and testing.
