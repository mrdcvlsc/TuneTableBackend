# 5. Findings, risks and gaps

[Back to index](README.md) · Previous: [Schedule generation and the GA](04-schedule-generation-and-ga.md)

This chapter collects behaviour that a developer should know about before changing or operating the backend.
Items marked **verified** were reproduced; the others come from reading the code and are stated as precisely as the
code allows.

- [5.1 Summary](#51-summary)
- [5.2 Verified issues](#52-verified-issues)
- [5.3 Issues found by reading the code](#53-issues-found-by-reading-the-code)
- [5.4 Security notes](#54-security-notes)
- [5.5 Where the docs and comments disagree with the code](#55-where-the-docs-and-comments-disagree-with-the-code)
- [How the findings were verified](#how-the-findings-were-verified)

---

## 5.1 Summary

| ID | Severity | Area | Finding | Status |
|---|---|---|---|---|
| V1 | Critical | Generation | A stored schedule with any clash crashed the **whole process** when a generation was requested | **fixed**, regression tests |
| V2 | Critical | Generation | A stored schedule longer or shorter than the curricula expect crashed the process | **fixed**, regression tests |
| V3 | High | Curricula | Setting a semester's sections to 0 (or raising them from 0) put later sections' timetables in the wrong place | **fixed**, regression tests |
| V4 | High | Curricula | `PATCH curriculum_update` with an unknown ID returned `400` but saved phantom sections | **fixed** with V3, regression test |
| V5 | High | Schedule edit | A failed `subject_move` leaves a damaged timetable in the cache | verified |
| V6 | High | Generation | Two out-of-range panics in the encoder's instructor loop (no department instructors; a designated ID that cannot be resolved). The worker's panic guard now turns them into a failed request instead of a process crash | verified (in isolation) |
| V7 | Medium | Estimate | With one non-General department, `/v2/estimate_resources` divides by zero | verified (in isolation) |
| R1 | High | Generation | `log.Fatal` on a storage read error at generation start exits the process | code |
| R2 | High | Auth | `subject_move` and `clear_class_schedule` let a department edit **another** department's sections | code |
| R3 | High | Security | Plain-text passwords and the MongoDB URI are written to the log | code |
| R4 | Medium | Auth | All reads are public even with `AUTH=enable` | code |
| R5 | Medium | Rooms | Capacity can be lowered below current use, even during a generation, which stores a clash (the V1 condition: generation now fails cleanly until the clash is fixed) | code |
| R6 | Medium | Subjects | Subject updates behave differently in JSON and MongoDB mode, and never adjust stored schedules | code |
| R7 | Medium | Storage | JSON schedule saves ignore write errors; some JSON resource saves return `nil` on failure | code |
| R8 | Medium | Consistency | Multi-step writes are not transactional | code |
| R9 | Medium | Concurrency | Cached schedules are edited in place and read without locks | code |
| R10 | Low–Medium | Various | Smaller issues listed in [5.3](#53-issues-found-by-reading-the-code) | code |

---

## 5.2 Verified issues

### V1. Generation crashed the process when the stored schedule had a clash (fixed)

- **Where**: [`Routes/RoutesV1/SchedulePost.go#L364-L388`](../Routes/RoutesV1/SchedulePost.go#L364-L388).
  When `ObtainUniversityScheduleNoContextNoHorizontalValidation` returned an error (for example, vertical validation
  found a clash), the status message was built from `err_gen_encoding_resource.Error()`. That variable is still `nil`
  at that point, so the call panicked. The panic happened in the worker goroutine, which had no `recover`, so the
  process exited.
- **Reproduced** (before the fix): a `POST /v2/subject_move` put instructor 18 into a slot they already taught (the
  route does not check clashes). `validate_schedules` reported `overlapping instructor time slot`.
  `POST /v1/generate_schedule` returned `202`, then the process died:

  ```text
  panic: runtime error: invalid memory address or nil pointer dereference
  github.com/mrdcvlsc/TuneTableBackend/Routes/RoutesV1.encode_schedule()
          Routes/RoutesV1/SchedulePost.go:318
  ```

- **Other ways to reach it**: lowering a room's capacity below its current use (R5), or any write that stores a clash.
- **Fix**: the message and the log line use `err_obtain_uni_sched_no_ctx`. The request now ends with
  `internal server error` and a message such as `… caused by : server detected an invalid schedule with vertically
  overlapping data`; the stored schedule is not touched. As a safety net for every other panic, the worker runs
  `encode_schedule` through `encode_schedule_recovering`. It logs the panic with its stack trace, fails the request
  being processed (or every queued request, if none had been taken yet, so the same panic cannot repeat forever), and
  keeps the worker loop running. Locks taken inside are released by their deferred unlocks while the panic unwinds.
- **Regression tests**: `TestGenerateScheduleWithClashingStoredScheduleFailsTheRequest` and
  `TestGenerateScheduleWorkerSurvivesPanics` in [`Routes/RoutesV1/SchedulePost_test.go`](../Routes/RoutesV1/SchedulePost_test.go).
  They use in-memory storage from [`Tests/MemoryPersistence`](../Tests/MemoryPersistence/MemoryPersistence.go).

### V2. Generation crashed the process when the stored schedule's length did not match the curricula (fixed)

- **Where**: `HorizontalValidation` always appends a section-count error, even when filtered to one department
  ([`ValidateIndividual.go#L215-L222`](../GeneticAlgorithm/ValidateIndividual.go#L215-L222)). The mutation phase treats
  any horizontal error as an impossible state and calls `log.Panicf`
  ([`GeneticAlgorithm.go#L333-L337`](../GeneticAlgorithm/GeneticAlgorithm.go#L333-L337)). A **shorter** schedule
  crashed even earlier: `GenerateEncodingResourceFromUniTimeTable` indexed past its end (`IndividualIterator.go:141`)
  before the GA started.
- **Reproduced** (before the fix): after V4 (192 → 208 stored sections), `POST /v1/generate_schedule` for DAS, semester 0:

  ```text
  OPPSv1!  THERE IS SOMETHING WRONG (HORIZONTAL VALIDATION) - RANDOM MUTATION INDEX [1]
  panic: ... GeneticAlgorithm/GeneticAlgorithm.go:323
  ```

  The regression test reproduced the shorter case as `index out of range [1] with length 1`.
- **Fix**: right after loading the stored schedule, `encode_schedule` compares its length with
  `GetTotalNumberOfSections`. On a mismatch it ends the request with `internal server error`
  (`indexing error, the stored 1st semester schedule has 208 section timetables but the curriculums define 192
  sections, …`) without running the GA or saving anything. `RunGeneticAlgorithm` checks the same precondition and
  returns an error instead of panicking. V3 and V4, which produced such mismatches, are fixed since; a store that was
  already misaligned still has to be reset.
- **Regression tests**: `TestGenerateScheduleWithWrongSectionCountFailsTheRequest` (longer and shorter) in
  [`Routes/RoutesV1/SchedulePost_test.go`](../Routes/RoutesV1/SchedulePost_test.go), and
  `TestRunGeneticAlgorithmRejectsBaseScheduleWithWrongSectionCount` in
  [`GeneticAlgorithm/GeneticAlgorithm_test.go`](../GeneticAlgorithm/GeneticAlgorithm_test.go).

### V3. A semester dropping to 0 sections misaligned the rest of the schedule (fixed)

- **Where**: `PatchCurriculum` in [`CurriculumsPatch.go`](../Routes/RoutesV1/CurriculumsPatch.go). When the updated
  curriculum had no sections in semester `s`, the loop `continue`d, so its old timetables were never removed from the
  stored semester schedule. The curriculum was then saved with 0 sections, and every timetable after it was one
  curriculum-chunk out of place ([USI](02-data-model-and-structures.md#27-the-university-schedule-index-usi)).
- **Reproduced** (before the fix): BSCS's 2nd-semester sections set to 0 (`PATCH` answered `200`):

  | Section (semester 1) | Before | After |
  |---|---|---|
  | BSIT 1st year A (DIT) | `GNED 03, DCIT 23, GNED 06, ITEC 50, NSTP 2, GNED 12, FITT 2, GNED 01` | *(empty)* |
  | BSPsych 2nd year A (DAS) | *(empty)* | `GNED 03, DCIT 23, GNED 06, ITEC 50, …` (BSIT's timetable) |

  `/v2/validate_schedules` then answered `500 Indexing error`, and a generation for DAS ended with status `failed`
  (`base schedule repair error … no time slot found for BPSY 197`), because DAS sections now contained DIT classes.
- **Related, same mechanism**: a curriculum that had no sections in a semester and gained some got its new
  timetables appended at the **end**, which is only right when it has the highest `CurriculumID`. The regression test
  reproduced it: the schedule became `[C2a, empty]` instead of `[empty, C2a]`.
- **Root cause**: the handler only knew where a curriculum's chunk starts when the old chunk was non-empty, so it
  skipped "new count 0" and appended for "old count 0".
- **Fix**: the chunk's start is now taken from where the curriculum begins in the walk
  ([`CurriculumsPatch.go#L133-L165`](../Routes/RoutesV1/CurriculumsPatch.go#L133-L165)), which is known even when it
  has no sections. The chunk is always replaced, by an empty one if needed. All three semesters are validated
  (length must match the curricula, else `409`) and rebuilt in memory before any is saved
  ([`#L97-L214`](../Routes/RoutesV1/CurriculumsPatch.go#L97-L214)). Stores already misaligned by the old bug are not
  repaired: `PATCH` now refuses them with `409`, and generation with an indexing error, until the schedules are reset.
- **Regression tests**: [`Routes/RoutesV1/CurriculumsPatch_test.go`](../Routes/RoutesV1/CurriculumsPatch_test.go).
  Putting back either half of the old behaviour fails exactly one of them.

### V4. Updating an unknown curriculum saved phantom sections (fixed with V3)

- **Where**: `PatchCurriculum` in [`CurriculumsPatch.go`](../Routes/RoutesV1/CurriculumsPatch.go). The ownership check
  only ran when a stored curriculum had the same ID. Re-indexing then found no existing chunk and appended the body's
  sections, saved all three semester schedules, and only afterwards called `UpdateCurriculum`, which failed.
- **Reproduced** (before the fix): `PATCH` with `CurriculumID: 999` → `400 error UpdateCurriculum(): curriculum 999 …
  does not exist`, while `univ-sem-1.sched` grew from **192 to 208** sections. That state used to crash the next
  generation (V2).
- **Fix**: the rewritten handler needs the stored curriculum to know where its sections live, so it looks it up first
  and answers `404` before touching any schedule ([`#L87-L91`](../Routes/RoutesV1/CurriculumsPatch.go#L87-L91)).
- **Regression test**: `TestPatchCurriculumRejectsUnknownCurriculumWithoutTouchingSchedules`.

### V5. A failed subject move damages the cached schedule

- **Where**: [`RoutesV2/ScheduleSubjectMove.go#L142-L163`](../Routes/RoutesV2/ScheduleSubjectMove.go#L142-L163). The
  handler works on the cached slice: it clears the old block, then writes the new one without checking bounds.
  `TimeSlotIdx + SubjectTimeSlots > 24` panics part-way; gin turns it into `500`, but the cache keeps the half-done edit.
- **Reproduced**: a 6-slot block (`GNED 03`, Monday slot 0) moved to slot 23 → `500`. Afterwards the route served
  `GNED 03` as a **1-slot** block at slot 23, while `univ-sem-2.sched` on disk still had the 6-slot block at slot 0.
  The next successful save of that semester (any move, clear, generation or curriculum edit) writes the damage to disk.
- **Fix direction**: validate `DayIdx`, `TimeSlotIdx + SubjectTimeSlots ≤ 24` and clashes first, and edit a copy that
  replaces the cache only after the save succeeds.

### V6. The encoder's instructor loop can index past its candidate list

Both cases are in [`GenerateIndividual.go#L250-L263`](../GeneticAlgorithm/GenerateIndividual.go#L250-L263), where each
pass of `target_instructor_loop` takes the next candidate by index:

1. **No instructors in the department.** For a subject without designated instructors it takes `&instructors[0]`
   without checking the length.
   Reproduced (direct call): `runtime error: index out of range [0] with length 0`.
2. **A designated ID that cannot be resolved.** The loop's "last candidate" test uses
   `len(subject.DesignatedInstructors)`, but the candidates are only the IDs found in the department or General.
   If an ID is not found (for example, it belongs to another department; curriculum writes do not validate these IDs)
   and the found instructors cannot fit the subject, the loop steps past the end.
   Reproduced (direct call, designated `[2, 9999]`, no free day for a 12-hour block):
   `runtime error: index out of range [1] with length 1`.

Inside the worker either panic used to end the process. Since the V1 fix, the worker's panic guard turns it into an
`internal server error` for that request, but the department still cannot be generated. `estimate_resources` would
warn about missing instructor hours in case 1, but nothing stops the request. The sample data is not affected.

- **Fix direction**: bound the loop by `len(specialized_instructors)` / `len(instructors)` and return the existing
  `not enough instructors` error when the list is empty or exhausted.

### V7. The resource estimate divides by zero with a single department

- **Where**: [`GenerateIndividual_functions.go#L176`](../GeneticAlgorithm/GenerateIndividual_functions.go#L176) and
  [`#L216`](../GeneticAlgorithm/GenerateIndividual_functions.go#L216) divide General resources by
  `len(departments) - 1`, where `departments` already excludes General. With one real department this is 0.
- **Reproduced** (direct call with General + one department and one General room): `runtime error: integer divide by zero`.
  Over HTTP gin answers `500`.
- **Impact**: the seed file `scheduling-system-temporary-data-empty/departments.json` has exactly one real department.
  As soon as a General room or instructor is added, every estimate fails. The schedule page requests the estimate when
  a semester is chosen and, on error, resets the semester selector (`handleSemesterChange` in
  `TuneTableFrontend/src/schedule/class_schedule.jsx`), so such an installation cannot reach the generate button.
- **Fix direction**: divide by `max(1, len(departments))`, which is probably the intended share anyway.

---

## 5.3 Issues found by reading the code

### Generation

| ID | Finding | Where |
|---|---|---|
| R1 | Read errors for rooms, curricula or departments at the start of `encode_schedule` call `log.Fatal`, which exits the process. The code after it, which marks queued items as failed, never runs. A short MongoDB outage during a generation request stops the server. | [`SchedulePost.go#L197`](../Routes/RoutesV1/SchedulePost.go#L197), `#L228`, `#L259` |
| R10a | `previous_fitness` is never updated, so the best schedule of **every** generation is saved and cached (up to 96 writes per request), not only on improvement as the comment says. It works as a live preview for the frontend. | [`SchedulePost.go#L497-L532`](../Routes/RoutesV1/SchedulePost.go#L497-L532) |
| R10b | A request for department `0` is popped and skipped without a status update, so it shows `on queue` forever. | [`SchedulePost.go#L346-L348`](../Routes/RoutesV1/SchedulePost.go#L346-L348) |
| R10c | After a lecture + lab subject's second block fails, the next "candidate instructor" iteration still uses the first block's instructor (`selected_instructor` is never reset). | [`GenerateIndividual.go#L380-L388`](../GeneticAlgorithm/GenerateIndividual.go#L380-L388) |
| R10d | The nudge operators treat any slot with the same `(subject, instructor, room)` as "part of this block". If a subject's two blocks share a room and an instructor on one day, which can only happen for gym subjects with both lecture and lab hours, a nudge can overwrite the other block and corrupt the room counters, which ends in a panic. The sample data has no such subject. | [`RandomMutation.go#L346-L364`](../GeneticAlgorithm/RandomMutation.go#L346-L364), `#L512-L518` |
| R10e | Every operator seeds its own RNG with `time.Now().UnixMilli()`. Calls within the same millisecond make correlated choices. | e.g. [`GenerateIndividual.go#L61`](../GeneticAlgorithm/GenerateIndividual.go#L61), [`RandomMutation.go#L29`](../GeneticAlgorithm/RandomMutation.go#L29) |
| R10f | Tournament pairing requires an even population (`pop[i+1]`). | [`GeneticAlgorithm.go#L227-L240`](../GeneticAlgorithm/GeneticAlgorithm.go#L227-L240) |
| R10g | Subjects with 0 + 0 hours, or a single block longer than 24 slots, can never be recorded and make every generation of that department fail. `subject_add` does not validate hours. | [`GenerateIndividual.go#L679-L711`](../GeneticAlgorithm/GenerateIndividual.go#L679-L711) |
| R10h | The fitness sort recomputes both fitnesses in every comparison (about 150 ms per generation for TED). | [`GeneticAlgorithm.go#L444-L448`](../GeneticAlgorithm/GeneticAlgorithm.go#L444-L448) |

### Resources and schedules

| ID | Finding | Where |
|---|---|---|
| R5 | `PATCH room_update` does not compare a new capacity or room type with existing bookings, and only checks the generation flag when the department changes. Lowering capacity below current use stores a schedule that fails vertical validation, which makes most schedule routes answer `409` and sets up V1. Instructor availability edits are not compared with bookings either. | [`RoomsPatch.go`](../Routes/RoutesV1/RoomsPatch.go), [`InstructorsPatch.go`](../Routes/RoutesV1/InstructorsPatch.go) |
| R6 | `subject_update` has no generation guard. JSON mode rewrites every curriculum copy and replaces the copy's `DesignatedInstructorsID` with the catalog value (usually empty). MongoDB mode changes the catalog only, so the GA, which reads curriculum copies, keeps the old hours. Neither mode fixes stored schedules, so changed hours show up as "missing/extra time slot" errors. | [`JsonWriterSubjects.go#L54-L128`](../StorageResources/JsonWriterSubjects.go#L54-L128), [`MongodbWriterSubjects.go#L77-L98`](../StorageResources/MongodbWriterSubjects.go#L77-L98) |
| R7 | JSON `SaveSchedules` drops the error from `SaveToBinFile` and always returns `nil`. `json_save_curriculum` and `json_edit_curriculum` return the earlier (nil) read error instead of the write error. All JSON writes truncate and rewrite in place, so a crash mid-write can leave a broken file. | [`StorageSchedule/JsonWriter.go#L35`](../StorageSchedule/JsonWriter.go#L35), [`JsonWriterCurriculums.go#L191-L193`](../StorageResources/JsonWriterCurriculums.go#L191-L193), `#L234-L236` |
| R8 | Department delete and the curriculum routes save schedules and resources in separate steps without rollback. A failure in the middle leaves stored schedules that no longer match the curricula (see V3 for what that looks like). | [3.3](03-crud-operations.md#33-departments), [3.5](03-crud-operations.md#35-curricula-and-schedule-re-indexing) |
| R9 | Loaders return the cached slice itself. `subject_move`, `clear_class_schedule` and `clear_department_schedules` edit it in place while `GET` handlers read it without a lock. `ClearCachedUniversitySchedule` writes the cache without its lock. `GetDepartSchedGenResult` creates the results map under a read lock. | [`RouteGlobals/Schedules.go`](../RouteGlobals/Schedules.go), [`GenerateScheduleTaskQueue.go#L51-L57`](../RouteGlobals/GenerateScheduleTaskQueue.go#L51-L57) |
| R10i | Deleting a department keeps its rooms and instructors. The sample data shows the result: 12 rooms and 11 instructors with `DepartmentID 5`, which no longer exists. | [`DepartmentDelete.go`](../Routes/RoutesV1/DepartmentDelete.go) |
| R10j | The complete-reset route stops at the first semester with nothing stored (the sample data has no mid-year file, Mongo may have no document) and still answers `200`. Both clear routes also answer `200` when the save fails. | [`ScheduleDelete.go#L153-L163`](../Routes/RoutesV1/ScheduleDelete.go#L153-L163), [`RoutesV2/ScheduleDelete.go#L137-L143`](../Routes/RoutesV2/ScheduleDelete.go#L137-L143) |
| R10k | `clear_class_schedule` indexes one past the end when the section does not exist (`500`). | [`RoutesV2/ScheduleDelete.go#L105-L133`](../Routes/RoutesV2/ScheduleDelete.go#L105-L133) |
| R10l | Room, instructor and subject deletes ignore schedule-load errors. If a semester cannot be read at all, the "still in use" check sees nothing and allows the delete. | [`RoomsDelete.go#L52-L68`](../Routes/RoutesV1/RoomsDelete.go#L52-L68) |
| R10m | JSON readers return `nil, nil` for a missing ID, and several handlers dereference the result without a check (`PatchDepartment`, `PatchRoom`, `PatchInstructor`, `room_allocation`, the delete routes). The client gets `500` instead of `404`. | e.g. [`RoomsGet.go#L107-L115`](../Routes/RoutesV1/RoomsGet.go#L107-L115) |
| R10n | `curriculum_add` finds the insert position by curriculum **code and name**, not ID. Two curricula with the same code and name can be inserted in the wrong place. | [`CurriculumsPost.go#L127-L148`](../Routes/RoutesV1/CurriculumsPost.go#L127-L148) |
| R10o | `HorizontalValidation`'s dangling-room branch is unreachable (the previous branch always `continue`s), and its dangling-instructor message indexes `SEMESTER_INDEX_NAME` (6 entries) with the section index, which panics from the seventh section (`G`) on. | [`ValidateIndividual.go#L256-L288`](../GeneticAlgorithm/ValidateIndividual.go#L256-L288) |
| R10p | Malformed `Time` arrays for instructors are silently treated as "always available" (`StringParse` errors ignored). | [`InstructorsPost.go#L41`](../Routes/RoutesV1/InstructorsPost.go#L41) |

### Deployment and operations

| ID | Finding |
|---|---|
| R10q | With `PORT` unset the server listens on a random free port and prints an address without a port. |
| R10r | Two backend instances on one MongoDB database would allocate IDs independently (no unique index) and serve stale per-process schedule caches. The design assumes one instance. |
| R10s | Development cookies are `SameSite=None` without `Secure`, which browsers reject, so login only works in the two release modes. |
| R10t | `/die` and `GET /v1/generate_schedule` stay enabled in `DEV_MODE=local_release` (already warned about in API.md). |

---

## 5.4 Security notes

| Note | Detail |
|---|---|
| Secrets in logs | `Login` pretty-prints the submitted form **including the password** and the stored bcrypt hash ([`Login.go#L71-L75`](../Auth/Login.go#L71-L75)). `PostDepartment` prints the plain-text password before hashing ([`DepartmentPost.go#L50`](../Routes/RoutesV1/DepartmentPost.go#L50)). `NewMongodbClient` prints the connection string with its credentials ([`MongodbSetup.go#L29`](../StorageResources/MongodbSetup.go#L29)). |
| Reads are public | With `AUTH=enable`, every `GET` (departments with their codes, curricula, instructors, rooms, all schedules) works without a session. Login needs ID + code + password, and ID and code are public, so only the password protects an account. |
| Cross-department schedule edits | `subject_move` and `clear_class_schedule` check the `department_id` query parameter but locate the section by `curriculum_id`, without checking that the curriculum belongs to that department. A logged-in department can therefore move or clear another department's classes. |
| Shared resources | Any logged-in department can edit, delete or move into itself any General room or instructor, create departments, and edit or delete subjects. |
| Session cookie | One `SESSION_SECRET` key means the cookie is HMAC-signed, not encrypted. It only contains the department ID, so this is a documentation issue rather than a leak. An empty secret makes every login fail with `500`. |
| Master key | While `MASTER_KEY` (32+ characters) is set, it is the only password for every department. The prebuilt Windows script ships one (README warns about this). |
| Password policy | Updates require 8+ characters; creation accepts any password, including an empty one. |

---

## 5.5 Where the docs and comments disagree with the code

| Source | Says | Code does |
|---|---|---|
| `API.md`, Authentication | "Sessions are stored in an encrypted cookie" | signed only (one key) |
| `API.md`, Authentication | "any logged-in department can **read** everything" | anyone can read, logged in or not |
| `API.md`, room / instructor / subject delete | `403` if a generated schedule still uses it | `409` for "used in a schedule"; `403` for "busy", "designated" and "in a curriculum" |
| `API.md`, `/v2/validate_schedules` | checks "missing or extra hours, or the wrong room type" | no room-type check; also returns `500` for a section-count mismatch or an inconsistent encoding resource |
| `API.md`, `/v2/estimate_resources` | "always returns `200`" | `500` when the estimate fails (including V7) |
| `Resources/Instructors/Instructor.go` comment on `Time` | bit `1` = available | bit `1` = unavailable (API.md already notes this) |
| `Auth/Session.go` comment | the secret is used for AES-256 | it is the HMAC key; no encryption key is passed |
| `SchedulePost.go` comment | save the in-between schedule "when there's new highest fit schedule" | saves every generation (R10a) |
| `FitnessFunction.go` header | the fitness differs from the defended paper | intentional; the current terms are documented in [4.12](04-schedule-generation-and-ga.md#412-fitness-function) |

---

## How the findings were verified

All experiments ran on the development machine with Go 1.25.1, **outside the repository**, and never touched the real data:

1. A Go workspace in the session scratchpad (`go.work` with the experiment module and `TuneTableBackend`) imported the
   backend packages directly.
2. For anything that writes, each probe got a fresh **sandbox**: a copy of `go.mod` plus `TuneTableTemporaryData/`.
   Because `Utils.FindProjectRoot` walks up to the nearest `go.mod`, the JSON adapters read and wrote only the sandbox.
   The probe refused to run unless a `SANDBOX` marker file was present.
3. Handlers were registered on a `gin` engine with `gin.Recovery()` and JSON persistence, the same way `main.go` and
   `main_test.go` wire them, and were called through `httptest`.
4. After the runs, `git status` in `TuneTableBackend` was clean.

The V1–V4 rows below show the behaviour **before** their fixes. Those four now have permanent regression tests that
need no sample data (see their sections), and putting any of the bugs back makes its test fail.

| Probe | Steps | Observed |
|---|---|---|
| Read-only analysis | load the shipped `.sched` files, validate, measure fitness; build 60 genesis individuals for DIT; run the GA for TED with P = 200, G = 32 | 192 / 184 stored sections, vertical errors 0, only DIT filled (DIT fitness 9.46 / 10.64); 60 of 60 genesis individuals distinct; TED 6.80 → 9.66 in 38.6 s |
| V1 | `subject_move` creating an instructor clash, then `generate_schedule` | `409` from validation, then `panic … SchedulePost.go:318`, exit status 2 |
| V2 | V4, then `generate_schedule` for DAS | `OPPSv1 … GeneticAlgorithm.go:323`, exit status 2 |
| V3 | `PATCH` BSCS with 2nd-semester sections = 0; read BSIT 1A and BSPsych 2A; validate; generate DAS | BSIT 1A empty, BSPsych 2A shows BSIT's subjects; `500 Indexing error`; generation `failed` |
| V4 | `PATCH` with `CurriculumID: 999` | `400`, stored semester-0 sections 192 → 208 |
| V5 | `subject_move` to slot 23 for a 6-slot block | `500`; cache shows a 1-slot block at 23, disk keeps the original |
| V6 | `EncodeIndividualGenome` for a curriculum of a department without instructors; and for a subject designating `[2, 9999]` that cannot fit | `index out of range [0] with length 0`; `index out of range [1] with length 1` |
| V7 | `EstimateResourceAvailability` with General + one department and one General room | `integer divide by zero` |
