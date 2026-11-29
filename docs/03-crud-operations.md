# 3. CRUD operations

[Back to index](README.md) · Previous: [Data model and data structures](02-data-model-and-structures.md) · Next: [Schedule generation and the GA](04-schedule-generation-and-ga.md)

- [3.1 Conventions and the common handler shape](#31-conventions-and-the-common-handler-shape)
- [3.2 Authentication and authorization](#32-authentication-and-authorization)
- [3.3 Departments](#33-departments)
- [3.4 Rooms, instructors and subjects](#34-rooms-instructors-and-subjects)
- [3.5 Curricula and schedule re-indexing](#35-curricula-and-schedule-re-indexing)
- [3.6 Reading schedules](#36-reading-schedules)
- [3.7 Editing schedules](#37-editing-schedules)
- [3.8 CRUD matrix](#38-crud-matrix)

The request/response shapes are in [`../API.md`](../API.md). This chapter describes what happens **inside** each route:
the checks, the storage calls, and the side effects on the stored schedules.

---

## 3.1 Conventions and the common handler shape

- Every ID, index, page and filter is a **query parameter**, also on `POST`, `PATCH` and `DELETE`. Bodies are JSON.
- Validators in [`RoutesV1/ParameterValidation.go`](../Routes/RoutesV1/ParameterValidation.go) answer `400` themselves and return `(value, false)`; the handler just returns.
  IDs must be `≥ 1`, `department_id` and indices `≥ 0`, `semester` in `0..2`, `page ≥ 0`, `page_size ≥ 1`.
- Successful writes answer `200` with a sentence (`room added successfully`). Reads answer JSON or binary.

Almost every write handler follows the same skeleton:

```mermaid
flowchart TD
    A([request]) --> B{"Auth.IsAuthSuccess<br/>(only if AUTH=enable)"}
    B -- no session --> R401([401])
    B -- ok --> C["parse query params + BindJSON"]
    C -- invalid --> R400([400])
    C --> D{"IsGeneratingSchedule?<br/>(routes that touch schedules)"}
    D -- yes --> R403G([403 busy])
    D -- no --> E["lock ReindexUniSchedMutex<br/>(routes that touch schedules)"]
    E --> F["read current state<br/>(storage and/or Obtain* schedule)"]
    F --> G{"Auth.IsDepartmentAllowed<br/>(owner department)"}
    G -- no --> R403A([403 not your department])
    G -- ok --> H{"business checks<br/>(in use? duplicate? designated?)"}
    H -- fail --> R4xx(["403 / 409 / 422"])
    H -- ok --> I["re-index and save schedules<br/>(curriculum and department routes)"]
    I --> J["WriterService.Create / Update / Delete"]
    J -- error --> R400W(["400 or 500"])
    J -- ok --> K["update schedule cache"]
    K --> OK([200 plain text])
```

The order of the steps varies by route, and it matters. For example, the curriculum routes save the re-indexed schedules
**before** the curriculum itself; see [3.5](#35-curricula-and-schedule-re-indexing).

### Pagination and filtering

All list routes (`/v1/departments`, `/v1/rooms`, `/v2/instructors`, `/v1/subjects`, `/v1/curriculum_list`) share one algorithm:

```text
total := 0; page := []
for item in ReadAll*():                         // full read, sorted by ID
    if item does not match the department filter or any *_match filter: skip
    total++
    if total-1 < page_size * page_number: skip  // before the requested page
    if len(page) < page_size: page.append(item)
return { <Items>: page, Total<Items>: total }
```

`*_match` uses `Utils.HasSubString`: case-insensitive substring after removing all whitespace from both strings.
Every page request reads the whole collection.

## 3.2 Authentication and authorization

### Login, session, logout

```mermaid
sequenceDiagram
    autonumber
    participant B as Browser
    participant L as Auth.Login
    participant S as ReaderService
    participant C as Cookie session
    B->>L: POST /auth_gasss_login {id, code, password}
    L->>L: id == 0 ? 400
    L->>S: ReadAllDepartments()
    L->>L: find department with same ID and same Code (case/space-insensitive)
    alt not found
        L-->>B: 404
    else MASTER_KEY has 32+ chars
        L->>L: constant-time compare password with MASTER_KEY
    else
        L->>L: bcrypt.CompareHashAndPassword(stored hash, password)
    end
    alt mismatch
        L-->>B: 401 incorrect credentials
    else session already has department_user
        L-->>B: 208 you are already logged in
    else
        L->>C: Set department_user = DepartmentID, Save()
        C-->>B: Set-Cookie session_id (HMAC-signed, HttpOnly)
        L-->>B: 200 login successful
    end
```

- The session holds only `department_user` (the department ID). It is decoded as a `uint16` on later requests.
- `208` is returned even if the already-logged-in session belongs to a **different** department; switching needs a logout first.
- `GET /who` returns the ID or the text `no one is logged in`. `DELETE /auth_gasss_logout` deletes the key (`403` if there is none).

### Permission checks

[`Auth/Authenticate.go`](../Auth/Authenticate.go):

| Function | With `AUTH=enable` | Otherwise |
|---|---|---|
| `IsAuthSuccess(ctx)` | `401` unless the session has `department_user` | `true` |
| `IsDepartmentAllowed(ctx, target)` | `true` if `target == 0` (General) **or** `target == session department`; else `403` | `true` |

```mermaid
flowchart LR
    Q{"AUTH == enable?"} -- no --> ALLOW([allowed])
    Q -- yes --> S{"session has department_user?"}
    S -- no --> D401([401])
    S -- yes --> T{"target department == 0<br/>or == session department?"}
    T -- yes --> ALLOW
    T -- no --> D403([403])
```

What this means in practice:

- **Reads are public.** No `GET` handler calls `IsAuthSuccess`, nor does `POST /v2/available_subject_moves`.
- **General resources are writable by every logged-in department.** Because `target == 0` always passes, any department
  can edit, delete or claim (move into its own department) General rooms and instructors.
- **Subjects are global.** Any logged-in department can create, update or delete them.
- **Ownership is checked against different IDs per route.** Updates check the *stored* owner; creates check the body;
  schedule edits check the `department_id` query parameter, not the department of the section being edited
  (see [3.7](#37-editing-schedules) and [chapter 5](05-findings-and-risks.md)).

## 3.3 Departments

| Route | Steps | Side effects and notes |
|---|---|---|
| `GET /v1/all_departments` | `ReadAllDepartments`, blank `SaltedHashedPassword` | Includes General. |
| `GET /v1/departments` | paginated, `code_match`, `name_match` | Hashes blanked. |
| `GET /v1/department_data?department_id&semester` | For each curriculum of the department: a `YearLevels` array **as long as the curriculum's**, filled with `{Name, Sections}` for active year levels that have this semester, `{"" , 0}` otherwise | The frontend uses the array index as `year_level_idx`, which is why inactive levels are kept as blanks. |
| `POST /v1/department_add` | login → bind → `bcrypt(SaltedHashedPassword, cost 10)` → `CreateDepartment` | New ID is `max + 1`. No uniqueness or empty checks on `Code`/`Name`; an empty password is accepted. The plain-text password is printed to the log before hashing. |
| `PATCH /v1/department_update` | login → bind → `IsDepartmentAllowed(body.DepartmentID)` → `ReadDepartment` → non-empty password must be `≥ 8` chars (`422`) and is re-hashed, empty keeps the old hash → `UpdateDepartment` | The writer rejects ID `0`. JSON mode with an unknown ID dereferences `nil` when the password is empty (`500`). |
| `DELETE /v1/department_remove?department_id` | see below | |

`DeleteDepartment` ([`DepartmentDelete.go`](../Routes/RoutesV1/DepartmentDelete.go)) is the only department route that touches schedules:

```mermaid
sequenceDiagram
    autonumber
    participant H as DeleteDepartment
    participant RG as RouteGlobals
    participant RS as Resource storage
    participant SS as Schedule storage
    H->>H: login, department_id != 0, IsDepartmentAllowed
    H->>RG: IsGeneratingSchedule? (403 if true)
    H->>RG: lock ReindexUniSchedMutex
    H->>RS: ReadAllCurriculum()
    loop semester 0, 1, 2
        H->>H: ObtainUniversityScheduleNoHorizontalValidation
        H->>H: keep every timetable whose curriculum is NOT this department's
        H->>SS: SaveSchedules(filtered, semester)
        H->>RG: SetCachedUniversitySchedule
    end
    H->>RS: DeleteDepartment(id)
    loop curricula of this department
        H->>RS: DeleteCurriculum(id)
    end
    H-->>H: 200 department deleted successfully
```

- Rooms and instructors of the department are **not** deleted. They keep the old `DepartmentID` and become invisible
  to every department-filtered list.
- The steps are not transactional. If `DeleteDepartment` or a `DeleteCurriculum` call fails after the schedules were
  saved, the stored schedules no longer match the remaining curricula.

## 3.4 Rooms, instructors and subjects

### Rooms

| Route | Steps | Notes |
|---|---|---|
| `GET /v1/rooms?department_id&page&page_size[&name_match]` | paginated; exact `DepartmentID` match | General rooms are listed only with `department_id=0`. |
| `GET /v1/room_allocation?room_id` | `ReadRoom` → `409` if `Capacity != 1` → for each semester: `ObtainUniversityScheduleNoHorizontalValidation`, cache, scan all sections for slots with this room, merge into blocks | Labels sections `CODE-<year+1><letter>`. Instructor names are resolved only for the room's department and General (all instructors for a General room). |
| `POST /v1/room_add` | login → bind → `IsDepartmentAllowed(body.DepartmentID)` → `CreateRoom` | Writer rejects a non-zero ID, capacity > 15 and duplicate names. `RoomType` is not validated; capacity `0` is accepted (the room is then never bookable). |
| `PATCH /v1/room_update` | login → bind → `ReadRoom(body.RoomID)` → if the department changes: busy check and lock → `IsDepartmentAllowed(stored department)` → `UpdateRoom` | Capacity and type changes are **not** checked against existing bookings and are allowed during a generation. Reducing capacity below current use makes stored schedules fail vertical validation. |
| `DELETE /v1/room_remove?room_id` | login → busy check → lock → `ReadRoom` → `IsDepartmentAllowed(stored)` → for each semester `ObtainUniversityScheduleNoContext` (errors ignored), cache, `409` if any slot uses the room → `DeleteRoom` | If a semester cannot be loaded at all, the usage check sees an empty schedule and allows the delete. |

### Instructors

| Route | Steps | Notes |
|---|---|---|
| `GET /v2/instructors?department_id&page&page_size[&firstname_match&initial_match&lastname_match]` | paginated | No availability in the result. |
| `GET /v2/instructor_basic?instructor_id` | `ReadAllInstructors`, find | `Time` as JSON numbers (precision loss in JS). |
| `GET /v2/instructor_resources?instructor_id` | `ReadInstructor` (`404` in JSON mode, `500` in Mongo mode when missing) → `base_time_slots` → per semester: obtain + cache, scan all sections for this instructor, mark their bits unavailable, collect blocks | Room names resolved for the instructor's department + General (all rooms for a General instructor). |
| `POST /v1/instructor_add` | login → bind `InstructorWithTimeString` → `IsDepartmentAllowed(body.DepartmentID)` → `StringParse(Time)` (error ignored) → `CreateInstructor` | A malformed `Time` silently becomes "always available". |
| `PATCH /v1/instructor_update` | login → bind → `ReadInstructor` → if the department changes: busy check, lock → read departments and curricula → **designation check** → `IsDepartmentAllowed(stored department)` → `UpdateInstructor` | Availability changes are not compared with existing bookings. |
| `DELETE /v1/instructor_remove?instructor_id` | login → busy → lock → `ReadInstructor` → `IsDepartmentAllowed(stored)` → `403` if **any** curriculum designates the instructor → `409` if any schedule uses them → `DeleteInstructor` | |

Designation check on department moves ([`InstructorsPatch.go#L69-L98`](../Routes/RoutesV1/InstructorsPatch.go#L69-L98)):
moving instructor *I* to department *T* is refused when `T` is neither the current department nor General, and some
curriculum whose `DepartmentID != T` lists *I* in a subject's `DesignatedInstructorsID`.

### Subjects

| Route | Steps | Notes |
|---|---|---|
| `GET /v1/subjects?page&page_size[&code_match&name_match]` | paginated | |
| `POST /v1/subject_add` | login → bind → `CreateSubject` | No validation of hours. A subject with 0 + 0 hours, or more than 12 hours in one block, can never be placed and makes generation fail for every department that uses it. |
| `PATCH /v1/subject_update` | login → bind → `UpdateSubject` | **No busy check or lock.** JSON: rewrites the catalog **and** every curriculum copy, replacing the copy's `DesignatedInstructorsID` with the catalog's. Mongo: catalog only, so curricula (and therefore the GA) keep the old hours. Existing schedules are not adjusted, so changing hours of a scheduled subject leaves "missing/extra time slot" validation errors. |
| `DELETE /v1/subject_remove?subject_id` | login → busy → lock → `403` if any curriculum embeds it → `409` if any schedule uses it → `DeleteSubject` | |

```mermaid
sequenceDiagram
    autonumber
    participant B as Browser
    participant H as PostRoom
    participant A as Auth
    participant W as JsonWriter
    participant F as rooms.json
    B->>H: POST /v1/room_add {DepartmentID, Capacity, RoomType, Name}
    H->>A: IsAuthSuccess
    H->>H: BindJSON
    H->>A: IsDepartmentAllowed(body.DepartmentID)
    H->>W: CreateRoom(room)
    W->>W: RoomID must be 0, Capacity must be 15 or less
    W->>W: lock RoomMutex
    W->>F: read + unmarshal + sort
    W->>W: duplicate name (case/space-insensitive)? error
    W->>W: RoomID = last + 1, append
    W->>F: sort + MarshalIndent + WriteFile
    W-->>H: nil
    H-->>B: 200 room added successfully
```

## 3.5 Curricula and schedule re-indexing

Curricula define the positions of every section timetable ([USI](02-data-model-and-structures.md#27-the-university-schedule-index-usi)).
Every curriculum write must therefore splice the three stored semester schedules in the same request.
All three routes run under the busy check and `ReindexUniSchedMutex`, and load each semester with
`ObtainUniversityScheduleNoHorizontalValidation`: a schedule with a vertical clash blocks curriculum edits with `409`.

### Reads

| Route | Steps |
|---|---|
| `GET /v1/curriculum_list?department_id&page&page_size[&code_match&name_match]` | paginated; items without year levels |
| `GET /v1/curriculum_load?curriculum_id` | full document, or `404` |

### Add: `POST /v1/curriculum_add` ([`CurriculumsPost.go`](../Routes/RoutesV1/CurriculumsPost.go))

1. Login, bind, require `GetTotalSections() > 0` (active year levels, all semesters).
2. Busy check, lock, `ReadAllCurriculum`, `IsDepartmentAllowed(body.DepartmentID)`.
3. Load the three semester schedules (vertical-validated).
4. `CreateCurriculum` → new ID = `max + 1`, so the new curriculum always sorts **last**.
5. For each semester with `new_sections > 0`: iterate the **old** schedule with the **new** curriculum list and look for
   sections whose curriculum has the same code **and** name. Normally there is none, because the new curriculum is
   past the end of the old schedule, so `new_sections` empty timetables are **appended**. If a match is found
   (an older curriculum with the same code and name), the empty timetables are inserted at that position instead.
6. Save each semester and update the cache. On a failure the new curriculum is deleted again
   (`delete_curriculum_on_failure`), but semesters already saved are not rolled back.

### Update: `PATCH /v1/curriculum_update` ([`CurriculumsPatch.go`](../Routes/RoutesV1/CurriculumsPatch.go))

The stored curriculum is looked up first: an unknown `CurriculumID` answers `404` before anything is touched, and
the ownership check uses the stored department. Then every semester is rebuilt **in memory**, and only when all
three succeed are the changed ones saved:

```mermaid
flowchart TD
    S([semester s]) --> C["load schedule (vertical-validated)"]
    C --> L{"len == sections of the<br/>stored curricula?"}
    L -- no --> R409(["409 indexing error<br/>(nothing saved)"])
    L -- yes --> D["iterate with the OLD curricula:<br/>start = usi where the curriculum begins (known even with 0 sections),<br/>map (yearLevel, s, section) → timetable, len = count"]
    D --> H["new chunk: for each ACTIVE year level y of the update,<br/>for each section k < Sections:<br/>old timetable for (y, s, k) if present, else empty"]
    H --> E{"old len == 0 and<br/>new chunk empty?"}
    E -- yes --> N([unchanged, next semester])
    E -- no --> I["schedule = left + new chunk + right<br/>(the new chunk may be empty)"]
    I --> N2([keep in memory, next semester])
```

After all three semesters: save and cache each changed schedule, then `UpdateCurriculum(updated)`.
This replaced the original per-semester loop, which skipped semesters whose new section count was 0 and appended at
the end when the old count was 0 (V3, [chapter 5](05-findings-and-risks.md)).

```text
before:  [ ...left... | A1a A1b A2a A2b A2c | ...right... ]      curriculum A: year 1 has 2 sections, year 2 has 3
update:  year 1 → 3 sections, year 2 → 1 section
after:   [ ...left... | A1a A1b  ∅  A2a   | ...right... ]      kept by (year, section) key, new ones empty, extras dropped
```

Properties (covered by [`CurriculumsPatch_test.go`](../Routes/RoutesV1/CurriculumsPatch_test.go)):

| Case | Result |
|---|---|
| Section counts change, the curriculum still has sections in `s` | Existing timetables keep their (year, section) key, new sections start empty, removed sections are dropped. |
| A semester drops to **0** sections | The curriculum's timetables for that semester are removed; later curricula keep their positions. Before the V3 fix the semester was skipped and every later curriculum was misaligned. |
| A semester goes from 0 to some sections | Empty timetables are inserted at the curriculum's own position. Before the V3 fix they were appended at the end. |
| Year levels reordered | Timetables follow the position, not the year-level name. |
| `CurriculumID` does not exist | `404`, nothing saved. Before the fix, phantom sections were saved and the request then failed with `400` (V4). |
| A stored schedule does not line up with the curricula | `409 indexing error`, nothing saved. |
| `DepartmentID` changed in the body | Allowed, only the stored owner is checked. Positions do not change because order is by ID. |
| Saving fails part-way through the three semesters, or `UpdateCurriculum` fails after the saves | Still not rolled back (R8). |

### Delete: `DELETE /v1/curriculum_remove?curriculum_id` ([`CurriculumsDelete.go`](../Routes/RoutesV1/CurriculumsDelete.go))

For each semester: find the contiguous chunk of this curriculum (`start`, `length`) with the old curricula, remove it
with `Utils.RemoveChunkInSlice`, save, cache. Then `DeleteCurriculum`.

```text
before:  [ ...left... | B1a B1b B2a B2b | ...right... ]
after:   [ ...left... | ...right... ]
```

### Overview of all re-indexing writers

```mermaid
flowchart LR
    subgraph writers["Routes that change schedule positions"]
        CA["POST curriculum_add<br/>append (or insert) empty timetables"]
        CU["PATCH curriculum_update<br/>rebuild the curriculum's chunk"]
        CD["DELETE curriculum_remove<br/>cut the curriculum's chunk"]
        DD["DELETE department_remove<br/>filter out the department's chunks"]
    end
    subgraph store["Per semester s in 0..2"]
        S0[("schedule[s]")]
    end
    subgraph after["Then"]
        RW["Create / Update / Delete the resource"]
        CACHE["SetCachedUniversitySchedule(s)"]
    end
    CA --> S0
    CU --> S0
    CD --> S0
    DD --> S0
    S0 --> CACHE
    S0 --> RW
```

In `curriculum_add` the resource write happens **before** the splice; in the other three it happens **after**.

## 3.6 Reading schedules

### The `Obtain*` loaders

All schedule reads go through one of five loaders in [`RoutesV1/ObtainUniversitySchedule.go`](../Routes/RoutesV1/ObtainUniversitySchedule.go).
They differ only in error reporting and validation:

| Loader | Writes HTTP errors | Vertical check | Horizontal check | Returns the schedule on a validation error | Used by |
|---|---|---|---|---|---|
| `ObtainUniversitySchedule(ctx, depts, s)` | yes (`400`, `500`, `409`) | yes | yes, for `depts` (`nil` = all) | no | `GET /v1/university_schedule` |
| `ObtainUniversityScheduleNoHorizontalValidation(ctx, s)` | yes | yes | no | no | most schedule routes, curriculum and department re-indexing |
| `ObtainUniversityScheduleNoContext(depts, s)` | no | yes | yes | **yes** (with an error) | room / instructor / subject delete (errors ignored) |
| `ObtainUniversityScheduleNoContextNoHorizontalValidation(s)` | no | yes | no | **yes** (with an error) | the generation worker |
| `ObtainUniversityScheduleNoValidation(s)` | no | no | no | n/a | `/v2/validate_schedules` |

```mermaid
flowchart TD
    A([Obtain*]) --> B{"cache has a non-empty<br/>schedule for s?"}
    B -- yes --> C["use cached slice<br/>(same memory as the cache)"]
    B -- no --> D["SchedulePersistence.LoadSchedules(s)"]
    D -- "file or document missing" --> E["NewEmptyIndividual(curricula, s)<br/>(one empty timetable per section)"]
    D -- other error --> ERR([error])
    D -- ok --> F[loaded schedule]
    C --> G{"IsEmpty()?<br/>(no subject anywhere)"}
    E --> G
    F --> G
    G -- yes --> RET([return without validation])
    G -- no --> H["VerticalValidation(rooms)"]
    H --> I["HorizontalValidation(curricula, depts, s)<br/>(variants that check it)"]
    I --> RET2([return])
```

Notes:

- The loaders do **not** put the result into the cache themselves. Most callers call `SetCachedUniversitySchedule` right after.
- An empty schedule skips all validation, including the length check.
- All callers that get the cached slice share its memory. A handler that edits it edits the cache.

### Read routes

| Route | Loader | Output |
|---|---|---|
| `GET /v1/university_schedule?semester` | full validation for all departments (`409` on any problem) | binary, `N × 864` bytes |
| `GET /v1/class_schedule?department_id&semester&schedule_idx` | vertical only | binary, 864 bytes for one USI (`department_id` is parsed but unused) |
| `GET /v2/class_json_schedule?department_id&semester&curriculum_id&year_level_idx&section_idx` | vertical only | JSON blocks for one section, located by walking the iterator. Instructor and room names are resolved only for `department_id` and General; others appear as `""`. Logs university, department and section fitness. |
| `GET /v1/room_allocation`, `GET /v2/instructor_resources` | vertical only, all three semesters | see [3.4](#34-rooms-instructors-and-subjects) |
| `GET /v2/validate_schedules?department_id&semester` | none, then its own checks (below) | JSON list of messages |
| `POST /v1/university_schedule?semester` | loads from **persistence** (not cache), full validation | `200` if the body equals the stored bytes, else `409` |

`/v2/validate_schedules` ([`RoutesV2/ScheduleGet.go#L245`](../Routes/RoutesV2/ScheduleGet.go#L245)):

```mermaid
flowchart TD
    A([validate]) --> B["ObtainUniversityScheduleNoValidation + cache"]
    B --> C{"IsEmpty?"}
    C -- yes --> R404(["404 ['all university schedules are empty']"])
    C -- no --> D{"len == GetTotalNumberOfSections?"}
    D -- no --> R500(["500 'Indexing error'"])
    D -- yes --> E["GenerateEncodingResourceFromUniTimeTable<br/>+ ValidateEncodingResource"]
    E -- inconsistent --> R500B([500])
    E --> F["VerticalValidation(rooms)"]
    F -- errors --> R409V(["409 [JSON-encoded clash objects]"])
    F --> G["HorizontalValidation(this department)"]
    G -- errors --> R409H(["409 [messages]"])
    G --> R200(["200 []"])
```

## 3.7 Editing schedules

| Route | Steps | Notes |
|---|---|---|
| `POST /v2/available_subject_moves` (body: a block) | busy check → params → curricula → load (vertical) → `ReadDefaultEncodingResource` + `GenerateEncodingResourceFromUniTimeTable` (whole university) → cache → find the section → build a `[6][24]bool`: a slot is `true` if it belongs to the moved block, or the section is free **and** the instructor is free **and** the room has capacity | Read-only, no login. Instructors and rooms are looked up only among General and `department_id`; a block that uses anything else dereferences `nil` (`500`). Finding `SubjectTimeSlots` consecutive `true` cells is left to the client. |
| `POST /v2/subject_move` (body: the block with a new start) | login → busy → lock → params → `IsDepartmentAllowed(department_id)` → load (vertical) → cache → find the section → clear **every** slot in the section with the same `(subject, instructor, room)` → write `SubjectTimeSlots` slots from `(DayIdx, TimeSlotIdx)` → save | No clash check, no bounds check, and no check that `department_id` owns the curriculum. The edit happens on the cached slice, so a failure part-way leaves the cache damaged (verified). |
| `DELETE /v2/clear_class_schedule` | login → busy → params → `IsDepartmentAllowed(department_id)` → lock → load → cache → compute the USI with nested loops → zero that timetable → save | Answers `200` even when the save fails. A section that does not exist indexes past the end (`500`). Same ownership gap as `subject_move`. |
| `DELETE /v1/clear_department_schedules?department_id&semester` | login → busy → `IsDepartmentAllowed` → lock → load → cache → zero every timetable of the department → save → result status `not started` | Answers `200` even when the save fails. |
| `GET /v1/delete_all_generated_university_schedules_for_all_semester_a_complete_reset` | login → busy → lock → clear the cache → `DeleteSchedules(0)`, `(1)`, `(2)` | Stops at the first semester that has nothing stored (JSON: no file; Mongo: no document) and still answers `200`. |
| `POST /v2/add_schedule_preference` (body: list of blocks) | login → bind → read `week-time-table-scedule-preferences.json` from the **working directory** → append → write | Survey data only; not locked, so simultaneous submissions can lose one. |

The frontend's move flow (`src/schedule/class_schedule.jsx`):

```mermaid
sequenceDiagram
    autonumber
    participant U as User
    participant FE as Frontend
    participant API as Backend
    U->>FE: click a block (pick up)
    FE->>API: POST /v2/available_subject_moves (block)
    API-->>FE: 6 x 24 booleans
    FE->>FE: grey out cells, keep block "in hand"
    U->>FE: drop on (day, slot)
    FE->>FE: check SubjectTimeSlots consecutive true cells
    alt not enough free cells
        FE-->>U: "Move Not Allowed"
    else
        FE->>API: POST /v2/subject_move (block with new DayIdx, TimeSlotIdx)
        API->>API: clear old slots, write new slots, SaveSchedules
        API-->>FE: 200 subject move success
        FE-->>U: block shown at the new place
    end
```

The safety of a move depends entirely on the client doing step 5. The server-side `subject_move` would accept a clash.

## 3.8 CRUD matrix

| Entity | Create | Read | Update | Delete | Touches stored schedules |
|---|---|---|---|---|---|
| Department | `POST /v1/department_add` | `GET /v1/all_departments`, `/v1/departments`, `/v1/department_data` | `PATCH /v1/department_update` | `DELETE /v1/department_remove` | delete: removes the department's timetables |
| Room | `POST /v1/room_add` | `GET /v1/rooms`, `/v1/room_allocation` | `PATCH /v1/room_update` | `DELETE /v1/room_remove` | delete: blocked if used |
| Instructor | `POST /v1/instructor_add` | `GET /v2/instructors`, `/v2/instructor_basic`, `/v2/instructor_resources` | `PATCH /v1/instructor_update` | `DELETE /v1/instructor_remove` | delete: blocked if used or designated |
| Subject | `POST /v1/subject_add` | `GET /v1/subjects` | `PATCH /v1/subject_update` | `DELETE /v1/subject_remove` | delete: blocked if used or in a curriculum |
| Curriculum | `POST /v1/curriculum_add` | `GET /v1/curriculum_list`, `/v1/curriculum_load` | `PATCH /v1/curriculum_update` | `DELETE /v1/curriculum_remove` | all three re-index |
| Semester schedule | `POST /v1/generate_schedule` (GA, [chapter 4](04-schedule-generation-and-ga.md)) | `GET /v1/university_schedule`, `/v1/class_schedule`, `/v2/class_json_schedule`, `/v2/validate_schedules` | `POST /v2/subject_move` | `DELETE /v2/clear_class_schedule`, `/v1/clear_department_schedules`, `GET …complete_reset` | yes |
| Generation result | (by the worker) | `GET /v1/dept_gen_result`, `/v1/gen_status` | (by the worker) | `DELETE /v1/clear_department_schedules` resets it | no |
| Session | `POST /auth_gasss_login` | `GET /who` | | `DELETE /auth_gasss_logout` | no |
| Survey preference | `POST /v2/add_schedule_preference` | | | | no |
