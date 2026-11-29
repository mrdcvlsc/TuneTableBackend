# TuneTable Backend: Architecture and Internals

This folder explains how the TuneTable backend is built and how it behaves, from the process start-up down to individual
bits in the timetable structures. It is written for developers who need to change the code or reason about its behaviour.

It complements, and does not replace, the existing user-facing docs:

| Existing doc | What it covers |
|---|---|
| [`../readme.md`](../readme.md) | Setup, environment variables, deployment |
| [`../API.md`](../API.md) | Request/response reference for every route |
| [`../standard.md`](../standard.md) | Naming conventions |

> [!NOTE]
> Written against commit `e9021b5` (`main`, 2026-11-29) and updated for the V1/V2 process-crash fixes.
> Line references (`file.go#L123`) point at the code as of those fixes.
> Claims marked **verified** were reproduced by running the code against a throw-away copy of the sample data
> (see [chapter 5](05-findings-and-risks.md#how-the-findings-were-verified)); everything else comes from reading the source.

## Reading order

| # | Chapter | Read it when you want to know... |
|---|---|---|
| 1 | [Architecture and start-up](01-architecture-and-startup.md) | how the code is organised into layers and packages, what happens when the process starts, the middleware chain, every registered route, and the concurrency model |
| 2 | [Data model and data structures](02-data-model-and-structures.md) | the entities (ERD), the Go types (UML), how JSON / MongoDB / `.sched` files store them, the bit-level layouts, and the **schedule index** that ties timetables to curricula |
| 3 | [CRUD operations](03-crud-operations.md) | what each create/read/update/delete route does internally, how authorization works, and how curriculum edits re-index the stored schedules |
| 4 | [Schedule generation and the genetic algorithm](04-schedule-generation-and-ga.md) | the generation queue and worker, the constructive encoder, selection, crossover, mutation, repair, the fitness function, validation, and measured performance |
| 5 | [Findings, risks and gaps](05-findings-and-risks.md) | verified bugs (including process crashes), JSON vs MongoDB differences, security notes, and places where the code and the docs disagree |

## The system in one picture

```mermaid
flowchart LR
    subgraph client["Browser"]
        FE["TuneTableFrontend<br/>React + MUI"]
    end

    subgraph backend["TuneTableBackend process (Go + Gin)"]
        MW["Gin engine<br/>Logger, Recovery, static dist,<br/>cookie sessions, CORS in dev"]
        H["Handlers<br/>Auth, RoutesV1, RoutesV2"]
        G["RouteGlobals<br/>schedule cache, generation queue,<br/>generation results, flags, mutexes"]
        W["Generation worker goroutine<br/>encode_schedule loop"]
        GA["GeneticAlgorithm<br/>encoder, crossover, mutation,<br/>fitness, validation"]
        SP["Persistence ports<br/>StorageResources, StorageSchedule"]
    end

    subgraph stores["Storage (choose one with USE_DATABASE)"]
        J[("JSON files + .sched blobs<br/>TuneTableTemporaryData/")]
        M[("MongoDB database gass")]
    end

    FE -- "fetch, credentials: include" --> MW --> H
    H <--> G
    H --> SP
    H -- "POST /v1/generate_schedule" --> G
    G -- "starts when idle" --> W
    W --> GA
    W --> SP
    W -- "status, fitness per generation" --> G
    SP --> J
    SP --> M
```

## Key facts at a glance

| Fact | Value | Where |
|---|---|---|
| Week grid | 6 days × 24 half-hour slots = **144 slots**, slot 0 = 07:00, last slot ends 19:00 | [`Resources/Const/SchedulingConstants.go`](../Resources/Const/SchedulingConstants.go) |
| One time slot on disk | 6 bytes: `SubjectID`, `InstructorID`, `RoomID` as little-endian `uint16` (0 = empty) | [`Schedule/UniTimeTables.go#L36`](../Schedule/UniTimeTables.go#L36) |
| One section's week | 144 × 6 = **864 bytes** | same |
| Semesters | `0` 1st, `1` 2nd, `2` mid-year (`SUPPORTED_SEMESTERS = 3`) | [`Resources/Curriculum/Curriculum.go#L32`](../Resources/Curriculum/Curriculum.go#L32) |
| GA parameters | population **200**, **32** generations, up to **3** attempts per request | [`Routes/RoutesV1/SchedulePost.go#L20-L22`](../Routes/RoutesV1/SchedulePost.go#L20-L22) |
| Fitness range | `-24` (empty week) up to `+19` (perfect week) | [`GeneticAlgorithm/FitnessFunction.go`](../GeneticAlgorithm/FitnessFunction.go) |
| Generation concurrency | one queue, one worker goroutine, one department and semester at a time | [`RouteGlobals/GenerateScheduleTaskQueue.go`](../RouteGlobals/GenerateScheduleTaskQueue.go) |
| Sample data | 5 departments (incl. General), 12 curricula, 290 subjects, 89 instructors, 107 rooms; 192 / 184 / 24 sections in semesters 0 / 1 / 2 | `TuneTableTemporaryData/` |
| Measured speed (this machine) | about 0.5 ms to encode one department of 32 sections; about 1.2 s per generation and 39 s for a full 32-generation run for an 80-section department | [chapter 4](04-schedule-generation-and-ga.md#413-performance) |

## Glossary

| Term | Meaning in this code base |
|---|---|
| **General department** | Department `0` (`GEN`). Rooms and instructors with `DepartmentID = 0` are shared by every department. It cannot log in or be deleted. |
| **Curriculum** | A program (e.g. BSIT) owned by one department: year levels → semesters → subjects. Each semester entry says how many **sections** take it. |
| **Section** | One class group, e.g. `BSIT-1A`. Section letters come from `Curriculum.SECTION` (`A`–`Z`, `a`–`z`, `0`–`9`, 62 labels). |
| **Subject (catalog)** | A row in `all-subjects.json` / collection `subjects`. Curricula embed **copies** of catalog subjects. |
| **Lecture / lab block** | A subject with `LecHours > 0` and `LabHours > 0` is scheduled as two contiguous blocks, one in a lecture room and one in a lab room, taught by the same instructor. |
| **Time slot** | One half hour of one day for one section; holds `(SubjectID, InstructorID, RoomID)`. |
| **Block** | A run of consecutive slots with the same `(subject, instructor, room)` on one day. The GA treats a block as one **gene**. `GetWeekSubjectsJSON` extracts blocks. |
| **WeekTimeTable** | One section's week (`[6][24]TimeSlot`). |
| **UniTimeTables** | A whole semester's schedule: one `WeekTimeTable` per active section, in a fixed order. This is one GA **individual** (chromosome). |
| **USI** (university schedule index) | The position of a section's timetable inside `UniTimeTables`. It is **implicit**: computed by walking curricula in `CurriculumID` order (see [chapter 2](02-data-model-and-structures.md#27-the-university-schedule-index-usi)). |
| **Re-indexing** | Inserting or removing timetables in the stored semester schedules when curricula change, so positions keep matching. |
| **Encoding resource** | The GA's bookkeeping for one individual: who and what is already booked when (`EncodingResource`). |
| **Vertical validation** | Clash check **across** sections at the same time: an instructor in two places, or a room over capacity. |
| **Horizontal validation** | Completeness check **within** each section: every curriculum subject present with exactly the right number of slots, one instructor per subject, no stray subjects. |
| **Base schedule** | The schedule currently stored for the semester. The GA repairs it and keeps it as the starting elite. |
| **Genesis population** | The initial population: the repaired base plus random clash-free individuals. |
| **Section / department / university fitness** | The score of one week, the mean over one department's sections, and the mean over all sections. The GA ranks by department fitness. |
