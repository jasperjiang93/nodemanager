# nodemanager

A health monitoring service for a fleet of customer nodes spread across cloud
regions. It probes every node on a fixed cycle, decides when a node is genuinely
down rather than merely flaky, and escalates to a region-level alert when enough
of a region fails at once.

## Requirements

Each node is identified by `<customer_id, ip_address, region_id>`.

1. **Periodic health checks** — every node is probed on a fixed interval. No node
   is skipped and rounds never overlap.
2. **Per-node timestamps** — every node tracks `last_check_time` and
   `last_success_time`, whether or not its status changed.
3. **Debounced failure detection** — a node is marked unhealthy only after
   `failure_threshold` *consecutive* failed probes. One dropped packet must not
   page anyone.
4. **Alert on transition, not on state** — an alert fires when a node crosses
   into unhealthy. It does not re-fire on every subsequent round while the node
   stays down.
5. **Recovery** — a single successful probe returns a node to healthy and emits a
   recovery event. A later outage can alert again.
6. **Region-level aggregation** — when more than `region_down_threshold`% of a
   region's nodes are unhealthy *and* more than `region_min_customers` distinct
   customers are affected, that is a region outage, not a pile of unrelated node
   failures. It must hold for `region_failure_threshold` consecutive rounds
   before alerting, and it emits its own recovery event.
7. **Survives restart** — failure counters and alert state live in Postgres, so
   restarting the process does not reset detection progress or replay alerts.
8. **Self-monitoring** — a watchdog alerts if the check loop itself stalls, since
   a wedged monitor is silent rather than loud.

> The requirements above are reconstructed from the implementation. Reconcile
> them against the original problem statement before relying on this list.

## Running it

Needs a Postgres. The connection string lives in `config.toml`, and
`DATABASE_URL` overrides it if set.

```sh
go run main.go
```

Migrations run automatically on startup, including a seed migration that creates
5000 nodes across 500 regions, so a fresh database is immediately useful.

```sh
go test ./...
```

## Layout

```
main.go                        wiring only: config -> db -> migrations -> checker
config.toml                    all tunables, commented

internal/
  config/     config.go        TOML + DATABASE_URL override
  database/   migrate.go       runs the embedded migrations on startup
  model/      node.go          Node, NodeHealthUpdate, status constants
              region_alert.go  RegionAlert
  repository/ repository.go    package doc, shared handle
              node.go          nodes table: snapshot read + bulk write-back
              region_alert.go  region_alerts table: persisted alert state
  health/     checker.go       the round loop, concurrency, orchestration
              state.go         the state machine -- pure functions, no I/O
              prober.go        the probe interface + a simulated implementation
              alerter.go       where alerts go (currently the log)
              watchdog.go      monitors the check loop itself

migrations/
  001_create_nodes.*.sql       schema
  002_seed_nodes.*.sql         5000 demo nodes, normally distributed over regions
```

The three layers are **shape, access, decision**:

- `model/` — what the data looks like. Types only, no behaviour.
- `repository/` — how it is read and written. Methods only, no decisions, and no
  type definitions of its own.
- `health/` — what to do about it.

The split that matters most is **`state.go` vs everything else**. All the alerting
logic -- counters, thresholds, transition detection -- lives there as pure
functions that take current state and return the new state. They never touch the
database and never send an alert, and `state.go` does not import `repository` at
all: the state machine does not know a database exists. That makes every rule in
the Requirements section directly unit-testable without a database, a clock, or a
mock — which is why `state_test.go` is the largest file in the project.

`checker.go` is the only file in `health/` that talks to the repository, because
it is the one doing I/O.

## How a round works

```
read snapshot  ->  probe all nodes  ->  write results  ->  alert  ->  aggregate regions
   (1 query)      (bounded parallel)     (1 statement)              (read/decide/write)
```

1. **Read a snapshot.** One `SELECT` of every node. The whole round operates on
   this snapshot, so a node's state cannot shift underneath the round.

2. **Probe concurrently.** One goroutine per node through an `errgroup` capped at
   `max_concurrency`, each probe bounded by `check_timeout`. Round duration is
   therefore bounded by `ceil(nodes / max_concurrency) x check_timeout`
   regardless of fleet size. A panicking probe is recovered per-node so one bad
   probe cannot take down the process.

3. **Decide, then write once.** `decideNode` computes each node's new state, and
   all of them go back in a single `UPDATE ... FROM unnest(...)` — 5000 nodes,
   one round trip. Every node is written every round, including unchanged ones,
   so `last_check_time` stays honest.

4. **Alert on transitions only.** `nodeTransition` compares old status to new.
   Only a crossing produces an event, which is what keeps a node that has been
   down for hours from paging every round.

5. **Aggregate by region.** Group the round's results by `region_id`, count
   unhealthy nodes and *distinct* affected customers, and compare against the two
   thresholds. A region that breaches gets a counter row; the alert fires only
   once the counter reaches `region_failure_threshold`. When the condition lifts
   the row is deleted, and a recovery event fires only if an alert had been sent.

The round runs to completion before the next one is scheduled — the interval is
the gap *after* a round, not a fixed tick, so a slow round delays the next one
instead of overlapping with it.

## When an alert fires

Alerts are edge-triggered, never level-triggered: an event is emitted the moment a
state boundary is crossed, and silence means "nothing changed", not "nothing is
wrong". A node that has been down for six hours produces no output at all.

### Node state machine

The subtlety worth reading twice: a node that has failed a few probes is **still
recorded as `healthy`**. Only crossing `failure_threshold` flips the stored status,
and only that crossing pages anyone.

```mermaid
stateDiagram-v2
    direction LR
    [*] --> Healthy

    state "Healthy<br/>status=healthy, count=0" as Healthy
    state "Failing<br/>status=healthy, 0 < count < threshold" as Failing
    state "Unhealthy<br/>status=unhealthy" as Unhealthy

    Healthy --> Failing: probe fails
    Failing --> Failing: probe fails, still below threshold
    Failing --> Unhealthy: count reaches failure_threshold<br/>🔔 NodeDown
    Failing --> Healthy: probe succeeds, count resets

    Unhealthy --> Unhealthy: probe fails, count keeps rising (silent)
    Unhealthy --> Healthy: one probe succeeds<br/>🔔 NodeRecovered
```

Two consequences of the shape above:

- **Recovery is instant, failure is debounced.** One success is enough to clear a
  node, but `failure_threshold` failures are needed to condemn it. The asymmetry
  is deliberate: a false recovery is corrected on the next round, a false page is
  not.
- **No repeat alerts.** `Unhealthy → Unhealthy` emits nothing, which is what stops
  a long outage from paging every round.

### Region state machine

The state here *is* the row in `region_alerts`. A row existing means the outage
condition is currently holding; deleting the row is how the counter resets.

```mermaid
stateDiagram-v2
    direction LR
    [*] --> NoRow

    state "NoRow<br/>no row in region_alerts" as NoRow
    state "Accumulating<br/>row exists, alerted=false" as Accumulating
    state "Alerted<br/>row exists, alerted=true" as Alerted

    NoRow --> Accumulating: condition holds, count=1
    Accumulating --> Accumulating: still holds, count++
    Accumulating --> Alerted: count reaches region_failure_threshold<br/>🔔 RegionDown
    Accumulating --> NoRow: condition lifts, or region emptied<br/>(silent -- never alerted)

    Alerted --> Alerted: still holds, count++ (silent)
    Alerted --> NoRow: condition lifts, row deleted<br/>🔔 RegionRecovered
    Alerted --> NoRow: region has no nodes left<br/>(silent -- pruned)
```

The `Accumulating → NoRow` edge is the flapping filter: a region that breaches for
one or two rounds and then settles is cleaned up without anyone hearing about it.
The `alerted` flag exists purely to distinguish that edge from
`Alerted → NoRow` — you must not announce a recovery for an outage you never
announced.

The condition on every edge labelled "condition holds" is the same predicate,
`isBreaching`, and it requires **both** bounds at once:

```
unhealthy nodes / total nodes  >  region_down_threshold %
              AND
     distinct affected customers  >  region_min_customers
```

Requiring both is what separates "a datacenter is in trouble" from "one customer's
fleet is having a bad day".

## Two layers of debounce

These stack, and confusing them is easy:

| Layer | Knob | Meaning |
|---|---|---|
| Node | `failure_threshold` | consecutive failed probes before a node is unhealthy |
| Region | `region_failure_threshold` | consecutive rounds the region condition holds before alerting |

Detection latency stacks, but the layers overlap by one round: the round that
flips the nodes is also the first round the region condition holds. At a 60s
interval with `failure_threshold = 5` and `region_failure_threshold = 3`, nodes
go unhealthy on round 5 and the region alert fires on round 7 — seven minutes,
not eight.

`failure_threshold` also has to be chosen against the background failure rate,
because spurious flips scale as `nodes x rate^threshold`. At 5000 nodes and a 5%
background rate:

| `failure_threshold` | spurious node alerts per round |
|---|---|
| 2 | ~12.5 |
| 3 | ~0.6 |
| 4 | ~0.03 |
| 5 | ~0.002 |

Below 4 the log fills with healthy nodes that happened to fail twice in a row.

## The simulated prober

Nodes have no real endpoints yet, so `SimulatedProber` stands in. Two properties
of it are deliberate rather than incidental:

**Failures are correlated by region, not independent.** Each region is placed in
a healthy or outage phase, re-rolled every `phase_duration`. With i.i.d. failures
a region-wide outage essentially never happens, so the region alerting path would
never execute. Real datacenter failures are correlated: a rack or an uplink goes
and takes dozens of unrelated customers' nodes with it.

**Most failures hang instead of failing fast.** A machine that is truly down
black-holes packets, so the probe blocks until `check_timeout` cancels it; only a
live host with a closed port refuses quickly. Without hangs the timeout path is
dead code and probes never hold a concurrency slot, which would make both
`check_timeout` and `max_concurrency` untested.

Replacing this with a real HTTP or TCP probe means implementing `Prober` and
deleting the entire `[simulation]` config section. Nothing else changes.

## Design notes

**Why the state machine is pure.** Counters, thresholds and transitions are the
part that must be right, and they are also the part that is annoying to test
against a real database. Keeping them as pure functions in `state.go` means the
rules are tested directly and the database code stays trivial enough to read.

**Why the counters are in Postgres.** In-memory counters reset on deploy, which
would mean every restart silently delays detection by `failure_threshold` rounds
and re-fires alerts for nodes that were already known to be down. Persisting them
also makes the alert state survive a crash.

**Why the checker writes every node every round.** The alternative -- writing
only changed rows -- saves database work but makes `last_check_time` wrong for
healthy nodes, which is exactly the timestamp used to prove the monitor is alive.
One bulk statement for the whole fleet is cheap enough that the tradeoff is not
worth taking.

**Why there is no HTTP API.** The service is a daemon. Nothing here is
request-driven, so there is no server, no handlers and no router.

## Known gaps

- **Region recovery has no hysteresis.** Entering an alert is debounced by
  `region_failure_threshold`, but leaving one is not — a single round where the
  condition fails to hold clears the alert immediately. Small regions therefore
  flap: in a 4-node region, one successful probe drops the affected-customer
  count below the bound and clears the alert.
- **`checker.go` is not unit tested.** The pure functions in `state.go` are well
  covered, but the wiring in `alertNodes` and `evaluateRegions` — whether a
  detected transition actually reaches the alerter — is not. `evaluateRegions`
  needs a database to test, so this wants an integration test rather than more
  mocks.
- **Missing config keys are silently zero.** `Load` does no validation, so
  omitting `check_timeout` yields `0`, which produces an already-expired context
  and makes every probe fail instantly. Validation that rejects non-positive
  values at startup would turn a silent misconfiguration into a crash.
