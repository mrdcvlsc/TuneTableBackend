# 4. Schedule generation and the genetic algorithm

[Back to index](README.md) · Previous: [CRUD operations](03-crud-operations.md) · Next: [Findings, risks and gaps](05-findings-and-risks.md)

- [4.1 The scheduling problem](#41-the-scheduling-problem)
- [4.2 End-to-end flow](#42-end-to-end-flow)
- [4.3 Queue, worker and status lifecycle](#43-queue-worker-and-status-lifecycle)
- [4.4 The orchestrator: `encode_schedule`](#44-the-orchestrator-encode_schedule)
- [4.5 GA overview](#45-ga-overview)
- [4.6 The constructive encoder: `EncodeIndividualGenome`](#46-the-constructive-encoder-encodeindividualgenome)
- [4.7 Initial population](#47-initial-population)
- [4.8 Selection and elitism](#48-selection-and-elitism)
- [4.9 Crossover](#49-crossover)
- [4.10 Mutation](#410-mutation)
- [4.11 Repair and invariant checks](#411-repair-and-invariant-checks)
- [4.12 Fitness function](#412-fitness-function)
- [4.13 Performance](#413-performance)
- [4.14 Validation functions](#414-validation-functions)
- [4.15 Resource estimation](#415-resource-estimation)
- [4.16 Design properties and trade-offs](#416-design-properties-and-trade-offs)
- [4.17 Tunables reference](#417-tunables-reference)

---

## 4.1 The scheduling problem

For **one department** and **one semester**, every (section, subject, class type) must get one contiguous block:
a day, a start slot, a length of `hours × 2` slots, an instructor and a room. The rest of the university
(other departments' sections) is fixed input.

### Hard constraints: never violated by the GA

| # | Constraint | Enforced by construction in | Checked afterwards by |
|---|---|---|---|
| H1 | A section has one class per slot | `DayTimeTable.IsTimeAvailable`, operators only write to empty slots | grid structure itself |
| H2 | An instructor is in one place per slot | instructor bitmap (`GetAvailability`) | `VerticalValidation` |
| H3 | A room hosts at most `Capacity` sections per slot | room counters (`count < Capacity`) | `VerticalValidation` |
| H4 | Instructors are not booked where their base availability is "unavailable" | the bitmap starts from the stored availability | not re-checked |
| H5 | Each subject gets exactly `LecHours × 2` lecture slots and `LabHours × 2` lab slots, each block contiguous within one day | `EncodeIndividualGenome` places whole blocks; operators move whole blocks | `HorizontalValidation` (slot totals only) |
| H6 | Lecture blocks in lecture rooms, lab blocks in lab rooms, gym subjects in gyms | room search by `RoomType` | not re-checked |
| H7 | Both blocks of a subject in a section have the same instructor | the encoder keeps the first block's instructor | `HorizontalValidation` |
| H8 | Instructors come from the curriculum's department, or are designated (department or General) | candidate list | not re-checked |
| H9 | Rooms are the department's own, or General ones that are shared with it | room search order | not re-checked |
| H10 | Other departments' timetables do not change | only the target department's sections are ever cleared, filled, crossed or mutated | "broke-others" check in [4.4](#44-the-orchestrator-encode_schedule) |

### Soft constraints: optimised by the fitness function

Lunch break between 11:00 and 13:00, no classes from 17:00, at most 10 hours a day, a short Saturday, at most 4 class
days a week ([4.12](#412-fitness-function)). Instructor load balancing is a **heuristic in the encoder**
(least-loaded first), not part of the fitness.

## 4.2 End-to-end flow

```mermaid
sequenceDiagram
    autonumber
    participant FE as Frontend (schedule page)
    participant API as RequestGenerateSchedule
    participant Q as Queue + results (RouteGlobals)
    participant W as Worker goroutine
    participant GA as RunGeneticAlgorithm
    participant ST as Schedule storage
    participant C as Schedule cache

    FE->>API: POST /v1/generate_schedule?department_id=D&semester=S
    API->>API: login, IsDepartmentAllowed(D)
    API->>Q: lock request_gen_sched_mutex, push (D,S), status "on queue"
    alt no worker running
        API->>W: IsGeneratingSchedule = true, go run_schedule_generation_worker()
    end
    API-->>FE: 202 "... added to the queue ... started"
    W->>W: lock ReindexUniSchedMutex, read rooms, curricula, departments, default resource
    W->>Q: pop (D,S), status "in progress"
    W->>C: base = cached or stored semester schedule (vertical-validated)
    loop attempt 1..3 until success
        W->>GA: RunGeneticAlgorithm(base, population 200, 32 generations)
        loop every generation g
            GA->>W: callback(g, best individual, university fitness)
            W->>Q: status "in progress", message with generation and fitness
            W->>ST: SaveSchedules(best) (every generation)
            W->>C: SetCachedUniversitySchedule(best)
        end
        GA-->>W: fittest schedule or error
        W->>W: nil / empty / vertical / horizontal checks
    end
    W->>ST: SaveSchedules(final)
    W->>C: SetCachedUniversitySchedule(final)
    W->>Q: status "success" + fitness progression arrays
    W->>W: queue empty? IsGeneratingSchedule = false, exit

    par polling (every 1.357 s while "on queue" or "in progress")
        FE->>Q: GET /v1/dept_gen_result
        FE->>C: GET /v2/class_json_schedule (shows the live best)
    end
```

The request never waits for the algorithm. The only feedback channel is the `SchedGenResult` record, plus the
schedule itself, which is saved after every generation so the frontend can redraw it live.

## 4.3 Queue, worker and status lifecycle

[`RoutesV1/SchedulePost.go#L34-L128`](../Routes/RoutesV1/SchedulePost.go#L34-L128),
[`RouteGlobals/GenerateScheduleTaskQueue.go`](../RouteGlobals/GenerateScheduleTaskQueue.go):

- **Push** rejects a `(department, semester)` pair that is already queued. The route then answers with status `100`,
  which Go sends as an informational response followed by `200`.
- **Start**: under `request_gen_sched_mutex`, if `IsGeneratingSchedule` is false it is set to true and the worker starts.
- **Worker**: `for { encode_schedule_recovering(); lock; if queue empty { IsGeneratingSchedule = false; unlock; return }; unlock }`.
  `encode_schedule` itself loops until the queue is empty, so the outer loop only matters for requests that arrive
  between the inner loop finishing and the mutex being taken.
- **Panic guard**: `encode_schedule_recovering` runs `encode_schedule` under a `recover`. A panic is logged with its
  stack trace and fails the request being processed with `internal server error`. If no request had been taken yet,
  every queued request is failed instead, so a panic before the first pop cannot repeat forever. The worker then
  carries on with the queue. Deferred unlocks release every lock while the panic unwinds.
- One `(department, semester)` is processed at a time; requests from different departments wait in FIFO order.

```mermaid
stateDiagram-v2
    state "not started" as NS
    state "on queue" as OQ
    state "in progress" as IP
    state "success" as OK
    state "failed" as FA
    state "internal server error" as IE

    [*] --> NS : process start (results live in memory)
    NS --> OQ : POST generate_schedule
    OK --> OQ : POST generate_schedule
    FA --> OQ : POST generate_schedule
    IE --> OQ : POST generate_schedule
    OQ --> IP : worker pops the request
    IP --> IP : each generation updates the message
    IP --> OK : schedule passed all checks and was saved
    IP --> FA : GA error, nil or empty result, or invalid result on the 3rd attempt
    IP --> IE : base schedule unreadable, clashing or wrong length, encoding resource or save error, recovered panic
    OK --> IE : a later run for another department broke this schedule
    OK --> NS : clear_department_schedules
    FA --> NS : clear_department_schedules
```

`GET /v1/dept_gen_result` returns the record, or `not started` when there is none. `GET /v1/gen_status` returns only
the `IsGeneratingSchedule` flag. A request for department `0` stays `on queue` forever, because the worker skips it
without updating the status.

## 4.4 The orchestrator: `encode_schedule`

[`RoutesV1/SchedulePost.go#L184-L908`](../Routes/RoutesV1/SchedulePost.go#L184-L908). It holds `ReindexUniSchedMutex` for
its whole run, so no curriculum, room-delete, move or clear request can change schedules while it works.

```mermaid
flowchart TD
    S([encode_schedule]) --> L["lock ReindexUniSchedMutex"]
    L --> R["read rooms, curricula, departments<br/>(log.Fatal on error: process exits)"]
    R --> DE["ReadDefaultEncodingResource<br/>(on error: every queued item = internal error)"]
    DE --> P{"pop (D,S)"}
    P -- queue empty --> END([unlock, return])
    P --> Z{"D == 0?"}
    Z -- yes --> P
    Z -- no --> IPS["status: in progress"]
    IPS --> OB["base = ObtainUniversityScheduleNoContextNoHorizontalValidation(S)"]
    OB -- "error (e.g. a clash)" --> IE0(["status: internal error<br/>with the load error, next"])
    OB --> LEN{"len(base) == sections<br/>in the curricula?"}
    LEN -- no --> IDX(["status: internal error<br/>'indexing error', next"])
    LEN -- yes --> ER["base_resource = GenerateEncodingResourceFromUniTimeTable(base)"]
    ER -- error --> IE1([status: internal error, next])
    ER --> OTH["record HorizontalValidation result of every OTHER department"]
    OTH --> TRY{"attempt < 3"}
    TRY -- no more --> FAIL([status: failed, next])
    TRY -- yes --> RUN["RunGeneticAlgorithm(... 200, 32, callback)"]
    RUN -- error --> TRY
    RUN --> NIL{"result nil or<br/>department empty?"}
    NIL -- yes --> TRY
    NIL -- no --> VV{"VerticalValidation ok?"}
    VV -- no --> TRY
    VV -- yes --> HV{"HorizontalValidation(D) ok?"}
    HV -- no --> TRY
    HV -- yes --> SAVE["SaveSchedules + cache"]
    SAVE -- error --> IE2([status: internal error, next])
    SAVE --> BRK["re-check every other department:<br/>valid before and invalid now?<br/>mark that department 'internal server error'"]
    BRK --> SUC["status: success + fitness progression"]
    SUC --> P
```

The two checks after loading the base schedule were added for the process-crash bugs V1 and V2
([chapter 5](05-findings-and-risks.md#52-verified-issues)). A schedule with a clash, or one whose length no longer
matches the curricula, now fails the request without running the GA or saving anything. Any other panic in this
flow is caught by the panic guard described in [4.3](#43-queue-worker-and-status-lifecycle).

Inside an attempt, the per-generation callback ([`#L507-L571`](../Routes/RoutesV1/SchedulePost.go#L507-L571)):

1. Measures the **department** fitness of the generation's best individual.
2. Appends it, and the university fitness, to the two progression arrays.
3. Updates the status message: `running genetic algorithm, generation g/32, population size 200, ...`.
4. Saves and caches the generation's best, unless `department_fitness <= previous_fitness`.
   `previous_fitness` starts at `-50` and is never updated, so in practice **every generation is saved**.
   The comment says "when there's new highest fit schedule"; the effect is a live preview for the polling frontend.

Each failed attempt starts again from the same base. Schedules saved by a failed attempt stay saved: they are valid,
but they are not the final result.

## 4.5 GA overview

### Representation

| GA concept | In this code |
|---|---|
| Individual (chromosome) | `SchedAndResources`: a full semester `UniTimeTables` (all departments) plus its `EncodingResource`. Only the target department's sections differ between individuals. |
| Gene | A block in one section of the target department: `(subject, instructor, room, day, start, length)`. |
| Encoding | Direct: the genotype is the timetable. |
| Feasibility | Every individual is clash-free at all times (generate-and-repair). |
| Objective | Mean section fitness over the target department (maximise). |

### Algorithm

[`GeneticAlgorithm/GeneticAlgorithm.go#L29-L526`](../GeneticAlgorithm/GeneticAlgorithm.go#L29-L526):

```text
RunGeneticAlgorithm(base, P = 200, G = 32):
    if len(base) != sections in the curricula:     // precondition, checked first
        return error
    pop[0] = Encode(base)                          // repair the stored schedule, up to 512 tries
    while len(pop) < P:                            // genesis
        x = copy(base); ClearDepartmentSchedule(x, D)
        pop.append(Encode(x))                      // up to 512 consecutive failures
    for g in 0 .. G-1:
        shuffle(pop[1:])                           // the elite stays at 0
        next = [fitter of pop[i], pop[i+1] for i = 0, 2, 4, ...]          // P/2 winners
        while len(next) < P:
            a, b = two different random winners
            next.append(Crossover(a, b))           // up to 384 consecutive failures
        for i in 1 .. P-1:                         // next[0] is never mutated
            assert valid(next[i])
            mutate(next[i])                        // 4 operators, sections with fitness > 11 untouched
            assert valid(next[i]) and bookkeeping == recomputed bookkeeping
            next[i] = Encode(next[i])              // repair; on failure re-mutate, up to 384 tries
        pop = sort next by department fitness, descending
        callback(g, pop[0], university fitness of pop[0])
    assert pop[0] not empty, vertically valid, horizontally valid for D
    return pop[0]
```

```mermaid
flowchart TD
    A([start]) --> B["pop[0] = Encode(base)<br/>repair stored schedule (≤512 tries)"]
    B --> C["genesis: clear D in a copy of base,<br/>Encode, until 200 individuals"]
    C --> G{"g < 32?"}
    G -- no --> V["final checks on pop[0]:<br/>not empty, vertical, horizontal"]
    V --> RET(["return pop[0]"])
    G -- yes --> T["shuffle pop[1:], binary tournament<br/>→ 100 winners (winner 0 includes the elite)"]
    T --> X["crossover random winner pairs<br/>→ +100 offspring"]
    X --> M["for i = 1..199: validate, 4 mutations,<br/>validate, bookkeeping check, repair"]
    M --> SO["sort by department fitness"]
    SO --> CB["callback: status, save, cache"]
    CB --> G
```

## 4.6 The constructive encoder: `EncodeIndividualGenome`

[`GeneticAlgorithm/GenerateIndividual.go#L51-L746`](../GeneticAlgorithm/GenerateIndividual.go#L51-L746).
It is used for three jobs: repairing the base schedule, creating random genesis individuals, and repairing offspring
and mutated individuals. It fills in every subject of the target department's sections that is not yet marked as
placed in `IsSchedIdxToSubIdToSkip`, and leaves everything already placed untouched.

Inputs are copied first: the schedule (deep, by value), the encoding resource (`MakeCopy`), and the curriculum slice.
The curriculum copy is **shallow**: year levels, semesters and subject lists still share memory with the caller, and
the encoder shuffles subject lists in place (harmless for correctness, surprising when debugging).

### Per section

```mermaid
flowchart TD
    S([section of department D]) --> SH["shuffle the department's room lists per type<br/>shuffle the semester's subject list"]
    SH --> NX{"next subject"}
    NX -- none left --> CHK{"all subjects recorded?"}
    CHK -- no --> ERRS(["error: some subjects not assigned"])
    CHK -- yes --> DONE([section done])
    NX --> SK{"already placed in this section?"}
    SK -- yes --> NX
    SK -- no --> CAND["candidates = designated instructors found in D or General<br/>(error if none) or all instructors of D;<br/>shuffle, then sort by TotalTeachingHours ascending"]
    CAND --> TI{"next candidate instructor"}
    TI -- "none left (last one failed)" --> ERRI(["error: no time slot / not enough instructors / rooms"])
    TI --> UNDO["if a lecture+lab subject placed its first block<br/>but not its second: undo the first block"]
    UNDO --> CT["class types in random order (lec, lab);<br/>skip a type with 0 hours"]
    CT --> SCAN["scan start positions in random order:<br/>day-major or slot-major"]
    SCAN --> F1{"section free for L slots?"}
    F1 -- no --> SCAN
    F1 -- yes --> F2{"instructor free for L slots?"}
    F2 -- no --> SCAN
    F2 -- yes --> F3{"a room with capacity for L slots?"}
    F3 -- no --> SCAN
    F3 -- yes --> PL["place block: write slots,<br/>instructor bits = unavailable,<br/>room counters + 1, load += hours"]
    PL --> MORE{"other class type?"}
    MORE -- yes --> CT
    MORE -- no --> MARK["mark subject placed"]
    MARK --> NX
    SCAN -- "scan exhausted" --> TI
```

Details that shape the result:

| Aspect | Behaviour |
|---|---|
| Block length | `L = hours × 2` slots, one contiguous block per class type. A day has `24 − L + 1` start positions. |
| Scan order | Random per class type: **day-major** (Monday 07:00, 07:30, … then Tuesday …) or **slot-major** (07:00 Monday … Saturday, then 07:30 …). The first feasible start wins, so new placements pack towards early mornings or early weekdays. Lunch breaks and evenings are left to mutation and selection. |
| Instructor choice | Least `TotalTeachingHours` first, random among equals. The instructor of the first block is reused for the second block of the same subject. |
| Room choice, normal subject | The department's rooms of the block's type (shuffled per section), then General rooms of that type in storage order, skipping General rooms whose `SharingDepartments` is non-empty and does not list `D`. |
| Room choice, gym subject | General gyms in storage order, then the department's gyms. |
| Lecture in a lab room | Not supported (TODO at [`#L540`](../GeneticAlgorithm/GenerateIndividual.go#L540)). |
| Load accounting | `AssignedSubjects += 1` per subject; `TotalTeachingHours += hours` per block. |

Error results and what they mean:

| Error text starts with | Cause |
|---|---|
| `the specialized instructor(s) … are not found` | No designated ID belongs to `D` or General. |
| `no time slot found for …` | For the last candidate instructor, no start position leaves the section free. |
| `not enough instructors (n) …` / `not enough specialized_instructors` | No candidate is free at any feasible start. For the **second** block of a lecture + lab subject the error is raised without trying other instructors, because the first block's instructor is kept. |
| `not enough <Lec/Lab/Gym> rooms (n) …` | No room of the needed type has capacity at any feasible start for the last candidate. |
| `there are some subjects … that was not assigned` | A subject could not be recorded: 0 + 0 hours, or a block longer than a day. |

Measured: about **0.5 ms** to fill all 32 DIT sections of semester 0 (median of 60 runs, max 1.6 ms).

## 4.7 Initial population

[`GeneticAlgorithm.go#L78-L193`](../GeneticAlgorithm/GeneticAlgorithm.go#L78-L193)

- **Individual 0** is the stored schedule, repaired: `Encode(base, base_resource)` keeps every existing placement of
  department `D` and only adds what is missing (new sections, new subjects). Up to 512 attempts, because each attempt
  is randomised. So a re-run starts from the current timetable as the elite and can only keep or improve its department fitness.
- **Individuals 1–199**: copy the base, `ClearDepartmentSchedule(copy, D)`, recompute the encoding resource so other
  departments' bookings of shared rooms and instructors remain, then `Encode`. Up to 512 consecutive failures abort the run.

Measured: 200 individuals for TED (80 sections) in **0.36 s**; 60 individuals for DIT in 61 ms, all 60 distinct.

## 4.8 Selection and elitism

[`GeneticAlgorithm.go#L223-L240`](../GeneticAlgorithm/GeneticAlgorithm.go#L223-L240)

- Positions `1 … P-1` are shuffled; position 0 (the best of the previous generation) stays put.
- **Binary tournament over adjacent pairs**: `(0,1), (2,3), …`; the winner has the higher department fitness
  (ties go to the second). This yields `P/2 = 100` winners.
- **Elitism**: winner 0 is the fitter of the previous best and one random individual, and index 0 is never mutated.
  The best department fitness therefore never decreases from one generation to the next, which the measured run confirms.
- The pairing reads `pop[i+1]` for every even `i`, so the population size must be even.

## 4.9 Crossover

[`GeneticAlgorithm/Crossover.go`](../GeneticAlgorithm/Crossover.go). Parents are two different random tournament winners.

1. `offspring = copy(parent1)`, clear department `D`, recompute the encoding resource (other departments' bookings only).
2. For every section of `D`, list both parents' blocks and sort by `(SubjectID, size)`. The two lists must match
   one-to-one (same subjects, same block sizes); otherwise the crossover fails and the GA tries another pair.
3. For each block `i`:

```mermaid
flowchart TD
    A(["block i of section k"]) --> B["dominant = parent whose week for section k<br/>has the higher section fitness"]
    B --> C{"random 0..99 ≤ 75?<br/>(76 %)"}
    C -- yes --> D["base = dominant, fallback = recessive"]
    C -- no --> E["base = recessive, fallback = dominant"]
    D --> F
    E --> F["try to copy base's placement:<br/>same day, start, instructor, room,<br/>if offspring slot, instructor and room are free"]
    F --> G{"next block is the same subject<br/>and instructor (lec + lab pair)?"}
    G -- yes --> H["place both blocks or neither"]
    G -- no --> I["place this block"]
    H --> J{"placed?"}
    I --> J
    J -- yes --> K([next block])
    J -- no --> L["try fallback parent's placement the same way"]
    L --> M{"placed?"}
    M -- yes --> K
    M -- no --> N["leave unplaced, count failure"] --> K
```

4. If any block stayed unplaced, `Encode(offspring)` fills the gaps with fresh random placements (repair). A repair
   failure counts as a failed crossover.

This is uniform crossover at block level, biased towards the parent whose timetable for that section is better.
A block's position is inherited, but only when it does not collide with blocks already inherited from the other parent.

## 4.10 Mutation

[`GeneticAlgorithm/RandomMutation.go`](../GeneticAlgorithm/RandomMutation.go). Every individual except index 0 receives
four operators in this order. Each operator only looks at sections of `D` whose section fitness is **≤ 11**
(`MUTATION_FITNESS_GUARD`), so already-good sections are frozen.

| Operator | Moves | How many | Probability | Feasibility test |
|---|---|---|---|---|
| `ApplyRandomDaySwapTimeSlots` | a whole day `d` ↔ day `d'` | for each of the 6 days, pick a random `d'` (skip if equal), then try it in every eligible section | 10 % per day | every instructor and room of day `d` free at `d'` and vice versa, checked against the current bookings |
| `ApplyRandomSubjectDaySwap` | one block to the same start slot on a random day | `k ∈ [1, n]` random blocks of the section | 90 % per block | target slots empty in the section, instructor free, room has capacity |
| `ApplyRandomSubjectTimeSlotNudge` | one block earlier or later on the same day by 1–3 slots | `k ∈ [0, n−1]` | 90 % per block | each target slot empty and free, or part of the same block |
| `ApplyRandomSubjectTimeSlotAndDayNudge` | one block to a random day and a shift in `[−3, 3]` | `k ∈ [1, n]` | 50 % per block | same as above, on the new day |

```text
day swap (Mon ↔ Thu):         Mon [A A B B . . C C]        Mon [D D . . E E . .]
                              Thu [D D . . E E . .]   →    Thu [A A B B . . C C]

subject day swap (block B):   Mon [A A B B . .]            Mon [A A . . . .]
                              Wed [. . . . . .]       →    Wed [. . B B . .]

time-slot nudge (+2):         Mon [A A . . B B . .]   →    Mon [A A . . . . B B]

day + nudge (Tue, −1):        Mon [. . C C C .]            Mon [. . . . . .]
                              Tue [. . . . . .]       →    Tue [. C C C . .]
```

Every move updates the bookkeeping incrementally: old slots are cleared, the instructor's old bits are set back to
available, the room counters are decremented, then the new slots, bits and counters are set.
A nudge can create a lunch gap, move a class out of the evening, or empty a day. Selection keeps the moves that help.

## 4.11 Repair and invariant checks

The mutation phase is wrapped in assertions ([`GeneticAlgorithm.go#L319-L434`](../GeneticAlgorithm/GeneticAlgorithm.go#L319-L434)):

```mermaid
flowchart LR
    A["individual i"] --> B{"vertical and horizontal<br/>validation ok?"}
    B -- no --> P1(["log.Panicf OPPSv1"])
    B -- yes --> C["4 mutation operators"]
    C --> D{"vertical and horizontal<br/>validation ok?"}
    D -- no --> P2(["log.Panicf OPPSv2"])
    D -- yes --> E["recompute encoding resource from the timetable"]
    E --> F{"equal to the incrementally<br/>maintained resource?"}
    F -- no --> P3(["log.Panicf: bookkeeping drift"])
    F -- yes --> G["Encode(i) as repair"]
    G -- ok --> H([keep repaired individual])
    G -- error --> I{"tries < 384?"}
    I -- yes --> C2["apply the 4 operators again"] --> E
    I -- no --> X(["GA error: unable to repair"])
```

- Mutations only move blocks, so the repair normally has nothing to add. It mostly re-checks that every subject can
  still be accounted for, and rebuilds the flattened resource maps.
- These `log.Panicf` calls are intended as assertions, and they run inside the worker goroutine. When one fires, the
  worker's panic guard fails the request with `internal server error` and logs the stack trace. Before the V2 fix, a
  stored schedule of the wrong length tripped the horizontal assertion and ended the whole process
  ([chapter 5](05-findings-and-risks.md#52-verified-issues)).

## 4.12 Fitness function

[`GeneticAlgorithm/FitnessFunction.go#L30-L103`](../GeneticAlgorithm/FitnessFunction.go#L30-L103). One section's week:

```text
for each day with at least one class:
    lunch   = +8   if any slot 8–11 (11:00–13:00) is free,   else −12
    evening = −4   if any slot ≥ 20 (17:00+) has a class,    else +4
    length  = −3.5 if class hours > 10,                      else +3.5
    sat     = −1   if the day is Saturday and hours > 5,     else +1
    day_score = lunch + evening + length + sat

week = mean(day_score over days with classes)
week += −2   if class days > 4,  else +2.5
empty week = −24
```

| Situation | Score |
|---|---|
| Empty week | −24 (worse than any non-empty week, so sections are never left empty on purpose) |
| Best possible | 16.5 per day, at most 4 days: **19.0** |
| Mon–Thu, 07:00–13:00 every day (no lunch gap) | per day −12 + 4 + 3.5 + 1 = −3.5, plus 2.5 → **−1.0** |
| Same hours split 07:00–11:00 and 13:00–15:00 | per day 16.5, plus 2.5 → **19.0** |
| Mon–Sat, over 10 hours a day including evenings, no lunch gap | (5 × −18.5 − 20.5) / 6 − 2 → about **−20.8** (worst non-empty) |

Aggregates:

- **Department fitness** = mean section score over the department's sections. The GA ranks and selects by this.
- **University fitness** = mean over all sections in the semester. Empty sections count −24, so it stays very negative
  until every department has generated (sample data, only DIT generated: −18.4).
- `MUTATION_FITNESS_GUARD = 11` means a section is frozen once it is better than 11, for example lunch and no evening
  classes on most days.

`MeasureFitnessPrefHeatMapComparison` (a planned preference-based term) is a stub returning `1`, and
`reciprocal_distance` is unused. The survey route collects the preference data for it.

## 4.13 Performance

### Cost model

Let `P` = population, `N` = sections in the semester, `S` = sections of the department, `B` = blocks per section.

| Step | Cost per generation |
|---|---|
| Tournament | `P` section-fitness evaluations of the department, each `O(S × 144)` |
| Crossover | `P/2 × (O(N × 144)` copy and resource rebuild `+ O(S × B log B)` block matching `+` repair encode`)` |
| Mutation | `P × (4 × O(S × B × L))` operators `+ 4 × O(N × 144)` validations and resource rebuild `+` repair |
| Sorting | `O(P log P)` comparisons; **each comparison recomputes two department fitnesses** |

### Measured (Windows, Go 1.25, sample data, semester 0)

| Measurement | Result |
|---|---|
| Encode DIT once (32 sections) | median 0.53 ms, max 1.6 ms |
| Genesis, TED (80 sections), 200 individuals | 0.36 s |
| One generation, TED, P = 200 | ≈ 1.19 s: tournament 10 ms, crossover 142 ms, **mutation + checks + repair 893 ms**, sorting 150 ms |
| Full run, TED, P = 200, G = 32 | **38.6 s**, no crossover failures |
| One generation, DIT, P = 20 | ≈ 60 ms |
| Encoding resource size | ≈ 27 KB per individual |

These numbers exclude the per-generation save and cache in the production callback (one 166 KB file write per generation).

Department fitness of TED over the 32 generations of that run (elitism keeps it non-decreasing):

```mermaid
xychart-beta
    title "TED, semester 0: best department fitness per generation"
    x-axis "generation" [0, 2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 22, 24, 26, 28, 30, 31]
    y-axis "fitness" 6 --> 10
    line [6.80, 7.41, 7.79, 8.07, 8.25, 8.52, 8.52, 8.69, 8.84, 8.94, 9.09, 9.28, 9.32, 9.41, 9.41, 9.54, 9.66]
```

| Generation | 0 | 4 | 8 | 12 | 16 | 20 | 24 | 28 | 31 |
|---|---|---|---|---|---|---|---|---|---|
| Department fitness | 6.80 | 7.79 | 8.25 | 8.52 | 8.84 | 9.09 | 9.32 | 9.41 | 9.66 |
| University fitness | −5.59 | −5.18 | −4.99 | −4.87 | −4.74 | −4.64 | −4.54 | −4.50 | −4.40 |

The curve is still rising at generation 31, so a fixed 32 generations stops before convergence on this data.

## 4.14 Validation functions

### Vertical validation (clashes across sections)

`UniTimeTables.VerticalValidation(rooms)` ([`Schedule/UniTimeTables.go#L122-L269`](../Schedule/UniTimeTables.go#L122-L269)):

```text
for each day, slot:
    instructor → [sections], room → [sections]
    for each section: report an instructor or room set without a subject (dangling)
    report every instructor in more than one section
    report every room used by more sections than its Capacity (or 15)
```

Errors are JSON strings such as
`{"Msg":"overlapping instructor time slot","Day":1,"TimeSlot":20,"InstructorID":18,"OverlappingSections":[66,69]}`,
where `OverlappingSections` are USIs.

### Horizontal validation (completeness inside sections)

`HorizontalValidation(schedule, curricula, departments, semester)` ([`GeneticAlgorithm/ValidateIndividual.go#L203-L377`](../GeneticAlgorithm/ValidateIndividual.go#L203-L377)):

| Check | Scope |
|---|---|
| `len(schedule) == GetTotalNumberOfSections` | **always**, even when a department filter is given |
| Instructor set without a subject | filtered sections |
| Subject not in the section's curriculum semester (stray) | filtered sections |
| One instructor per subject within the section | filtered sections |
| Every curriculum subject present | filtered sections |
| Slot count per subject == `(LecHours + LabHours) × 2` | filtered sections |

Not checked anywhere: room type per block, block contiguity, lecture/lab split, designated instructors, room ownership,
or instructor base availability after it was edited.

### Encoding-resource validation

`ValidateEncodingResource` cross-checks a resource against a schedule: every booked slot has its instructor marked
unavailable and room counters at least the observed count. Only `/v2/validate_schedules` uses it.

## 4.15 Resource estimation

`GET /v2/estimate_resources` → `EstimateResourceAvailability`
([`GenerateIndividual_functions.go#L121-L292`](../GeneticAlgorithm/GenerateIndividual_functions.go#L121-L292)).
A quick capacity check that never blocks generation; the frontend shows its message when a semester is selected.

```text
departments' = all departments except the first (assumed General)
share        = len(departments') − 1

supply_room[type] = Σ own rooms   Capacity × 144
                  + Σ General rooms Capacity × 144 / share
supply_instr      = Σ own instructors  available slots
                  + Σ General instructors available slots / share

demand (active year levels that have this semester, × Sections):
    gym subjects → (Lec + Lab) × 2 slots into gym demand
    others       → Lec × 2 into lecture demand, Lab × 2 into lab demand

missing_instr     = demand_total + 264 h × 2 − supply_instr      (if positive)
missing_room[type]= demand[type] + 160 h × 2 − supply_room[type] (if positive)
```

The message lists the missing hours and suggests adding rooms or instructors, or reducing hours and sections.
With exactly one non-General department `share` is 0 and the route fails with a division by zero (verified,
[chapter 5](05-findings-and-risks.md)).

## 4.16 Design properties and trade-offs

| Property | Consequence |
|---|---|
| **Feasibility-preserving search.** Operators only make clash-free moves, and the encoder repairs anything missing. | The GA never has to penalise clashes. All search effort goes into the soft constraints, and every saved intermediate schedule is usable. |
| **One department at a time, others fixed.** | Shared General rooms and instructors are first-come, first-served: the department that generates first gets the best shared slots. Re-generating one department never moves another department's classes. |
| **The stored schedule is the elite.** | Re-running improves or keeps the current timetable. If the stored timetable no longer matches the curriculum (hours changed, stray subjects), the run can fail validation; clearing the department's schedule first avoids that. |
| **Greedy, front-loaded construction.** | Random individuals start compact in the morning, often without lunch gaps. Nudges and day moves fix that over generations. |
| **Section-level freezing (fitness > 11).** | Good sections stop changing, which focuses mutation on weak sections. |
| **Full-university individuals.** | Simple bookkeeping (one resource per individual covers shared rooms), at the cost of copying every section: about 33 MB per population for 192 sections. |
| **Fixed budget.** 32 generations, no early stop, no adaptive rates. | Runtime is predictable; quality may be left on the table (the measured curve was still rising). |
| **Per-call random generators.** Each operator call creates `rand.New(rand.NewSource(time.Now().UnixMilli()))`. | Calls within the same millisecond share a seed, so their random choices are correlated. On the test machine every genesis individual was still distinct, because one encode takes about a millisecond. |

## 4.17 Tunables reference

| Constant | Value | File | Effect |
|---|---|---|---|
| `POPULATION_SIZE` | 200 | `Routes/RoutesV1/SchedulePost.go` | individuals per generation (must be even) |
| `TOTAL_GENERATION` | 32 | same | generations per attempt |
| `MAX_GENETIC_ALGORITHM_RETRY` | 3 | same | attempts per request |
| `MAX_BASE_SCHEDULE_REPAIR_TRAIALS` | 512 | `GeneticAlgorithm/GeneticAlgorithm.go` | tries to repair the stored schedule |
| `MAX_GENESIS_INDIVIDUAL_GENERATION_TRIALS` | 512 | same | consecutive failures allowed during genesis |
| `MAX_CROSSOVER_TRIALS` | 384 | same | consecutive failed crossovers allowed |
| `MAX_RE_ENCODE_REPAIR_TRIALS` | 384 | same | repair tries per mutated individual |
| `CROSSOVER_DOMINANT_GENE` | 75 (76 % effective, `≤` comparison) | `GeneticAlgorithm/Crossover.go` | chance to inherit from the fitter parent first |
| `DAY_SWAP_PERCENT_PROBABILITY` | 10 | `GeneticAlgorithm/RandomMutation.go` | per-day chance of a whole-day swap |
| `SUBJECT_DAY_SWAP_PROBABILITY` | 90 | same | per chosen block |
| `SUBJECT_TIME_SLOT_NUDGE_PROBABILITY` | 90 | same | per chosen block |
| `SUBJECT_TIME_SLOT_AND_DAY_NUDGE_PROBABILITY` | 50 | same | per chosen block |
| `MAX_TIME_SLOT_NUDGE` | 3 | same | maximum shift in slots (90 min) |
| `MUTATION_FITNESS_GUARD` | 11 | same | sections scoring above this are not mutated |
| `SECTION_WEEK_CLEAR_PERCENT_PROBABILITY`, `SUBJECT_ERASURE_PROBABILITY` | 2, 7 | same | **unused** |
| `PREFERRED_MAX_CLASS_HOUR_PER_DAY` | 10.0 | `GeneticAlgorithm/FitnessFunction.go` | daily hours threshold (Saturday threshold is half) |
| `MIN_SUBJECT_INSTRUCTOR_HOUR_BUFFER` | 264 h | `GeneticAlgorithm/GenerateIndividual_functions.go` | estimate buffer for instructors |
| `MIN_SUBJECT_ROOM_HOUR_BUFFER` | 160 h | same | estimate buffer per room type |
| `MAX_ROOM_CAPACITY` | 15 | `Resources/Rooms/Rooms.go` | 4-bit counter limit |
| Frontend poll interval | 1.357 s | `TuneTableFrontend/src/schedule/class_schedule.jsx` | status and schedule refresh during generation |
