# TuneTable HTTP API

Reference for every route the backend registers in [`main.go`](main.go).
For setup, environment variables and how schedule generation works, see the [README](readme.md).

## Contents

- [Conventions](#conventions)
- [Authentication](#authentication)
- [Shared values](#shared-values)
- [Departments](#departments)
- [Rooms](#rooms)
- [Instructors](#instructors)
- [Subjects](#subjects)
- [Curricula](#curricula)
- [Schedule generation](#schedule-generation)
- [Reading schedules](#reading-schedules)
- [Editing schedules](#editing-schedules)
- [Utility and dev-only routes](#utility-and-dev-only-routes)
- [Binary schedule format](#binary-schedule-format)

---

## Conventions

| | |
|---|---|
| Base URL | `http://localhost:3000` in development. In a release build the frontend calls the same origin it was loaded from. |
| Parameters | All IDs, indices and paging values are **query parameters**, including on `POST`, `PATCH` and `DELETE`. Request bodies are JSON unless noted. |
| Success responses | Reads return JSON (or binary for two schedule routes). Writes return **plain text** such as `room added successfully`. |
| Errors | Plain-text message with a 4xx/5xx status, for example `400 missing 'page_size' parameter or parameter value`. Match on the status code, not the wording. |
| Field names | JSON keys are `PascalCase` and match the data files (`RoomID`, `DepartmentID`, ...). The exceptions are `/v1/const`, `/v1/gen_status`, `/v2/instructor_resources` and the login body, which use `snake_case`. |
| Versions | `/v1` and `/v2` are not alternatives. Each route exists in only one of them. Use the path shown here. |

### Common query parameters

| Parameter | Valid values | Notes |
|---|---|---|
| `department_id` | integer ≥ 0 | `0` is the General (`GEN`) department, which holds shared rooms and instructors. |
| `semester` | `0`, `1`, `2` | `0` = 1st semester, `1` = 2nd semester, `2` = mid-year. Anything else returns `400`. |
| `page`, `page_size` | `page` ≥ 0, `page_size` ≥ 1 | Pages are 0-based. Both are required on every paginated route. |
| `room_id`, `instructor_id`, `subject_id`, `curriculum_id` | integer ≥ 1 | `0` means "none" throughout the system and is never a valid ID. |
| `year_level_idx`, `section_idx` | integer ≥ 0 | Position inside a curriculum. Section `0` is `A`, `1` is `B`, and so on. |

### Errors you'll see on most write routes

| Status | When |
|---|---|
| `400` | A parameter is missing or invalid, or the JSON body can't be parsed. |
| `401` | Login is enabled (`AUTH=enable`) and there is no session. |
| `403` | Your department doesn't own the target resource, **or** a schedule generation is running. Routes that change rooms, instructors, subjects, curricula or schedules refuse to run during generation; wait for [`/v1/gen_status`](#get-v1gen_status) to return `false`. |
| `500` | Storage read or write failed. |

---

## Authentication

Login is enforced only when the backend runs with `AUTH=enable`. With login off, every route behaves as if you were logged in as every department.

Sessions are stored in an encrypted cookie named `session_id`. Browsers must send it on every request; the frontend uses `fetch(..., { credentials: "include" })`.

**What a session allows:** any logged-in department can **read** everything. To **write**, the target resource must belong to your department **or to department `0` (General)**. Any logged-in department can create new departments and edit or delete subjects, because subjects are shared by every department.

### `POST /auth_gasss_login`

```bash
curl -i -c cookies.txt -X POST http://localhost:3000/auth_gasss_login \
  -H 'Content-Type: application/json' \
  -d '{"id": 1, "code": "DIT", "password": "your-password"}'
```

| Field | Type | Notes |
|---|---|---|
| `id` | number | Department ID. `0` (General) can't log in. |
| `code` | string | Department code. Case and whitespace are ignored. |
| `password` | string | The department's password, or `MASTER_KEY` when that variable is set to 32+ characters. While `MASTER_KEY` is set, it is the **only** password accepted. |

| Status | Body |
|---|---|
| `200` | `login successful` (sets the `session_id` cookie) |
| `208` | `you are already logged in` |
| `400` | Bad body, or `id` is `0` |
| `401` | `incorrect credentials` |
| `404` | No department with that ID and code |

### `DELETE /auth_gasss_logout`

`200 logout success`, or `403 you're not logged in`.

### `GET /who`

Returns the logged-in department's ID as a JSON number (for example `1`), or the plain text `no one is logged in` with status `200`.

---

## Shared values

### `GET /v1/const`

The timetable dimensions. Clients should read these instead of hard-coding them.

```json
{
  "daily_school_hours": 12,
  "daily_time_slots": 24,
  "time_slot_bytes": 6,
  "time_slot_per_hour": 2,
  "weekly_school_days": 6,
  "weekly_time_slots": 144
}
```

**Time slot indexing**, used by every schedule route:

- `DayIdx`: `0` = Monday … `5` = Saturday.
- `TimeSlotIdx`: `0`–`23`, one per half hour. The frontend labels slot `0` as 7:00, so slot `n` starts at 7:00 + 30 min × n.
- `SubjectTimeSlots`: how many consecutive half-hour slots a block lasts. `4` is 2 hours.

---

## Departments

```json
{ "DepartmentID": 1, "Code": "DIT", "Name": "Department of Information Technology" }
```

Password hashes are never returned.

### `GET /v1/all_departments`

All departments as a JSON array, including `0` (General).

### `GET /v1/departments`

Paginated. Query: `page`, `page_size`, and optional `code_match` and `name_match`, which filter by substring.

```json
{ "Departments": [ { "DepartmentID": 0, "Code": "GEN", "Name": "General" } ], "TotalDepartments": 5 }
```

`TotalDepartments` counts the departments that match the filters, not just the current page.

### `GET /v1/department_data`

Query: `department_id`, `semester`. Returns the department's curricula with the section count of each year level for that semester. The schedule page uses it to build its section selector.

```json
[
  {
    "CurriculumID": 10,
    "CurriculumName": "Bachelor of Science in Information Technology",
    "CurriculumCode": "BSIT",
    "YearLevels": [ { "Name": "1st Year", "Sections": 4 }, { "Name": "2nd Year", "Sections": 4 } ]
  }
]
```

Inactive year levels are still listed, with an empty `Name` and `0` sections.

### `POST /v1/department_add`

Requires login. Body:

```json
{ "Code": "DCS", "Name": "Department of Computer Studies", "SaltedHashedPassword": "plain-text password" }
```

Despite the field name, send the **plain-text** password. The server bcrypt-hashes it before storing. Leave out `DepartmentID`; the server assigns one.

### `PATCH /v1/department_update`

Requires login as that department. Body: the full department, including `DepartmentID`. Send a new plain-text password of 8+ characters in `SaltedHashedPassword` to change it, or leave the field empty to keep the current one. A shorter password returns `422`.

### `DELETE /v1/department_remove?department_id=N`

Requires login as that department, so a department can only delete itself. Department `0` can't be deleted (`403`). This also deletes the department's curricula and removes their sections from every semester's schedule. It returns `403` while a generation is running.

---

## Rooms

```json
{ "RoomID": 4, "DepartmentID": 1, "Capacity": 1, "RoomType": 0, "Name": "RM 1" }
```

| Field | Notes |
|---|---|
| `Capacity` | How many sections the room can hold in the same time slot, from 1 to 15. |
| `RoomType` | `0` lecture, `1` laboratory, `2` gym. |
| `DepartmentID` | `0` makes the room available to every department. |

### `GET /v1/rooms`

Query: `department_id`, `page`, `page_size`, optional `name_match`.
Response: `{ "Rooms": [...], "TotalRooms": 20 }`.

### `GET /v1/room_allocation?room_id=N`

What is booked in the room, as an array with **one entry per semester** (index = `semester`):

```json
[
  [
    { "SubjectCode": "GNED 02", "CourseSection": "BSCS-1A", "InstructorName": "Johnson",
      "DayIdx": 2, "TimeSlotIdx": 0, "SubjectTimeSlots": 6 }
  ],
  [],
  []
]
```

Returns `409` for rooms with `Capacity` above 1, because the frontend can't draw overlapping bookings.

### `POST /v1/room_add`

Body: a room without `RoomID`; the server assigns it. You must own `DepartmentID`, or use `0`.

### `PATCH /v1/room_update`

Body: the full room, including `RoomID`. Moving a room to another department returns `403` while a generation is running.

### `DELETE /v1/room_remove?room_id=N`

Returns `403` if any generated schedule still uses the room, or while a generation is running.

---

## Instructors

### `GET /v2/instructors`

Query: `department_id`, `page`, `page_size`, optional `firstname_match`, `initial_match`, `lastname_match`.

```json
{
  "Instructors": [
    { "InstructorID": 2, "DepartmentID": 1, "FirstName": "Kolaide", "MiddleInitial": "H", "LastName": "Mehldurin" }
  ],
  "TotalInstructors": 17
}
```

### `GET /v2/instructor_basic?instructor_id=N`

```json
{
  "InstructorID": 1, "DepartmentID": 0, "FirstName": "Mathers", "MiddleInitial": "S", "LastName": "Mathonly",
  "AssignedSubjects": 0, "TotalTeachingHours": 0, "Time": [0, 0, 0]
}
```

> [!WARNING]
> `Time` holds three 64-bit integers sent as JSON **numbers**. JavaScript loses precision above 2^53, so a browser can't read these values exactly.
> Use `base_time_slots` from `/v2/instructor_resources`, which sends the same values as strings.

### `GET /v2/instructor_resources?instructor_id=N`

The instructor's availability and teaching load:

```json
{
  "base_time_slots": ["1", "774", "0"],
  "semesters_time_slots": [["...", "...", "..."], ["..."], ["..."]],
  "semesters_sub_assign": [
    [ { "SubjectCode": "DCIT 21", "CourseSection": "BSCS-1A", "RoomName": "CL 7",
        "DayIdx": 0, "TimeSlotIdx": 18, "SubjectTimeSlots": 6 } ],
    [],
    []
  ]
}
```

- `base_time_slots`: the instructor's own availability (see [Availability bitmap](#availability-bitmap)).
- `semesters_time_slots[s]`: the same bitmap for semester `s`, with assigned classes also marked as unavailable.
- `semesters_sub_assign[s]`: the classes the instructor teaches in semester `s`.

### `POST /v1/instructor_add`

```json
{ "DepartmentID": 1, "FirstName": "Ada", "MiddleInitial": "B", "LastName": "Lovelace", "Time": ["0", "0", "0"] }
```

Leave out `InstructorID`; the server assigns it. `Time` must be exactly three decimal strings.

### `PATCH /v1/instructor_update`

Same body as add, plus `InstructorID`. Moving an instructor to another department returns `403` while a generation is running, and can also return `403` while a curriculum still names them as a designated instructor.

### `DELETE /v1/instructor_remove?instructor_id=N`

Returns `403` if a curriculum names the instructor as a designated instructor, if a generated schedule still uses them, or while a generation is running.

### Availability bitmap

An instructor's week is 144 half-hour slots, stored as three 64-bit integers (`Time[0]` holds slots 0–63, `Time[1]` slots 64–127, `Time[2]` slots 128–143).

For day `d` and slot `t`, the bit index is `i = d * 24 + t`. The bit is `(Time[i / 64] >> (i % 64)) & 1`, where **`0` means available and `1` means unavailable**. So `["0", "0", "0"]` means available all week.

The comment on `Instructor.Time` in `Resources/Instructors/Instructor.go` says the opposite. The code in `InstructorTimeSlotMap.go` is correct.

---

## Subjects

Subjects are shared by every department.

```json
{ "ID": 102, "Code": "ITEC 50", "Name": "Web Systems and Technologies", "LecHours": 2, "LabHours": 1, "BitFlags": 0 }
```

`BitFlags & 1` marks a gym/PE subject. Inside a curriculum, a subject can also carry `DesignatedInstructorsID` (an array of instructor IDs). When set, the generator only assigns those instructors to it.

### `GET /v1/subjects`

Query: `page`, `page_size`, optional `code_match`, `name_match`.
Response: `{ "Subjects": [...], "TotalSubjects": 16 }`.

### `POST /v1/subject_add`

Body: a subject without `ID`. Requires login.

### `PATCH /v1/subject_update`

Body: the full subject, including `ID`. Requires login.

### `DELETE /v1/subject_remove?subject_id=N`

Returns `403` if any curriculum or generated schedule still uses the subject, or while a generation is running.

---

## Curricula

A curriculum is a program such as BSIT: year levels, then semesters, then subjects.

```json
{
  "CurriculumID": 10,
  "CurriculumName": "Bachelor of Science in Information Technology",
  "CurriculumCode": "BSIT",
  "DepartmentID": 1,
  "YearLevels": [
    {
      "Name": "1st Year",
      "IsActive": true,
      "Semesters": [
        { "Name": "1st Semester", "Sections": 4, "Subjects": [ { "ID": 100, "Code": "DCIT 22", "...": "..." } ] }
      ]
    }
  ]
}
```

`Semesters[s]` corresponds to the `semester` parameter `s`. Inactive year levels (`IsActive: false`) aren't scheduled.

### `GET /v1/curriculum_list`

Query: `department_id`, `page`, `page_size`, optional `code_match`, `name_match`.

```json
{
  "Curriculums": [ { "CurriculumID": 5, "DepartmentID": 1, "CurriculumName": "Bachelor of Science in Computer Science", "CurriculumCode": "BSCS" } ],
  "TotalCurriculums": 2
}
```

### `GET /v1/curriculum_load?curriculum_id=N`

The full curriculum. Returns `404` if it doesn't exist.

### `POST /v1/curriculum_add`

Body: a full curriculum without `CurriculumID`. It must have at least one section. The server adds empty timetables for the new sections to every semester's schedule.

### `PATCH /v1/curriculum_update`

Body: the full curriculum, including `CurriculumID`. It must have at least one section. When section counts change, the server adds or removes the matching timetables, keeping existing sections' schedules where it can.

### `DELETE /v1/curriculum_remove?curriculum_id=N`

Deletes the curriculum and removes its sections from every semester's schedule.

All three curriculum write routes return `403` while a generation is running.

---

## Schedule generation

Generation runs in the background. Requests join a queue that processes one department and semester at a time.

```
POST /v1/generate_schedule  ──►  poll GET /v1/dept_gen_result  ──►  Status "success"
                                 (or GET /v1/gen_status for "is anything running")
```

### `GET /v2/estimate_resources?department_id=N&semester=S`

A quick pre-check before generating. It always returns `200` with plain text: either
`the system estimated that there are enough resources for this department semester`, or a list of what is missing, such as
`add more LECTURE room(s), or increase one or more LECTURE room's class/section capacity`.

### `POST /v1/generate_schedule?department_id=N&semester=S`

Requires login as that department. There is no body.

| Status | Meaning |
|---|---|
| `202` | Added to the queue. The body says whether generation started now or another one is already running. |
| `200` | This department and semester is already queued; the body starts with `the ... is already in schedule generation queue`. The handler sets status `100`, which Go sends as an informational response followed by `200`. |

Only the requesting department's sections are replaced. Other departments' timetables stay as they are.

### `GET /v1/dept_gen_result?department_id=N&semester=S`

```json
{
  "Status": "in progress",
  "Message": "...",
  "FitnessProgressionDepartment": [0.41, 0.52, 0.61],
  "FitnessProgressionUniversity": [0.38, 0.40, 0.44]
}
```

`Status` is one of `not started`, `on queue`, `in progress`, `success`, `failed`, `internal server error`. The two fitness arrays (one value per generation) are present only when the generator has produced them.

Results are kept in memory, so they reset to `not started` when the backend restarts.

### `GET /v1/gen_status`

`{"status": true}` while any generation is running, `false` otherwise. Write routes return `403` while it is `true`.

---

## Reading schedules

A semester's university schedule is an ordered list of section timetables: every active section of every curriculum, in storage order. Its position in that list is the **schedule index**. Prefer the routes that take `curriculum_id` + `year_level_idx` + `section_idx`, so you don't depend on that order.

### `GET /v2/class_json_schedule`

Query: `department_id`, `semester`, `curriculum_id`, `year_level_idx`, `section_idx`.
Returns one section's week as a list of class blocks:

```json
[
  { "SubjectID": 100, "InstructorID": 12, "RoomID": 11,
    "SubjectCode": "DCIT 22", "InstructorLastName": "Wilson", "RoomName": "RM 8",
    "DayIdx": 0, "TimeSlotIdx": 0, "SubjectTimeSlots": 2 }
]
```

This `SubjectAssignmentInfo` shape is also the body for the [editing routes](#editing-schedules).

### `GET /v2/validate_schedules?department_id=N&semester=S`

Checks the semester's schedule. The body is always a JSON array of messages:

| Status | Body |
|---|---|
| `200` | `[]`: no problems found |
| `404` | `["all university schedules are empty"]` |
| `409` | One message per clash or misallocation |

Messages about clashes across sections are themselves JSON-encoded objects inside the string, such as
`"{\"Msg\":\"a room was assigned, but no subject was scheduled for the time slot.\",\"Day\":2,\"TimeSlot\":5,...}"`.
Parse them with `JSON.parse` if you need the day and slot.

The route first checks **across** sections for rooms or instructors that are double-booked. If none are, it checks **within** the given department's sections, comparing each one with its curriculum: missing or extra hours, or the wrong room type.

### `GET /v1/class_schedule?department_id=N&semester=S&schedule_idx=I`

One section's timetable in the [binary format](#binary-schedule-format) (864 bytes), as `application/octet-stream`.

### `GET /v1/university_schedule?semester=S`

Every section's timetable for the semester in the [binary format](#binary-schedule-format). Before responding, it validates **every** department and returns `409` if any section clashes or doesn't match its curriculum. `/v2/validate_schedules` checks only one department, so a semester can pass there and still return `409` here.

### `POST /v1/university_schedule?semester=S`

A **test route** that does not save anything. It compares the binary body with the stored schedule and returns `200 schedule successfully matched` or `409` with the first mismatch. It's used to check that a client serializes schedules correctly.

---

## Editing schedules

These routes take the section in the query (`department_id`, `semester`, `curriculum_id`, `year_level_idx`, `section_idx`) and one class block from `/v2/class_json_schedule` as the JSON body.

### `POST /v2/available_subject_moves`

Body: the block you want to move, unchanged. Returns a 6 × 24 array of booleans, `[DayIdx][TimeSlotIdx]`. Each value is about **one half-hour slot**: `true` if the section has nothing else there, the instructor is available and the room has capacity. Slots the block already occupies are `true`.

To find valid start positions, look for `SubjectTimeSlots` consecutive `true` values on the same day. The server doesn't do this for you.

It's a `POST` only so that it can carry a body; it changes nothing and doesn't require login.

### `POST /v2/subject_move`

Body: the block with `DayIdx` and `TimeSlotIdx` set to the new start. `SubjectID`, `InstructorID` and `RoomID` identify which block to move. The server clears every slot that holds that subject, instructor and room combination, writes the block at the new position, and saves.

> [!IMPORTANT]
> `subject_move` does **not** check for clashes. Call `available_subject_moves` first, and only send a start position where every slot the block will cover is `true`.
> If `TimeSlotIdx + SubjectTimeSlots` goes past slot 23, the request fails with `500`.

### `DELETE /v2/clear_class_schedule`

Same query, no body. Empties one section's week.

### `DELETE /v1/clear_department_schedules?department_id=N&semester=S`

Empties every section of the department for that semester, and resets its `dept_gen_result` to `not started`.

### `GET /v1/delete_all_generated_university_schedules_for_all_semester_a_complete_reset`

> [!CAUTION]
> Empties the schedules of **every department for every semester**. It's a `GET`, so opening the URL in a browser runs it.
> Any logged-in department can call it. Use it only to recover from a schedule that no longer matches the curricula
> (the backend log mentions it when `validate_schedules` finds a section count mismatch).

### `POST /v2/add_schedule_preference`

Requires login. Body: an array of `SubjectAssignmentInfo` blocks. The backend appends it to `week-time-table-scedule-preferences.json` in its working directory. This collects survey data for research; the generator doesn't read it.

---

## Utility and dev-only routes

| Route | Available | Returns |
|---|---|---|
| `GET /using_database_persistence` | always | `202` with `m` (MongoDB) or `j` (JSON files) |
| `GET /v1/generate_schedule` | when `GIN_MODE` ≠ `release` | Same as the `POST`, so you can start a generation from a browser |
| `GET /cpu` | when `GIN_MODE` ≠ `release` | `{"cpu": 8}` |
| `GET /die` | when `GIN_MODE` ≠ `release` | Stops the backend process immediately |

> [!WARNING]
> `/die` and the `GET` version of `generate_schedule` stay enabled with `DEV_MODE=local_release` unless `GIN_MODE=release` is also set.
> Since those two modes can't be combined, **any device on the LAN can shut down a local release server** by opening `/die`.

---

## Binary schedule format

Used by `GET /v1/university_schedule`, `GET /v1/class_schedule` and the `.sched` storage files.

- A section timetable is 6 days × 24 slots = 144 **time slots**, written day by day (Monday slot 0, Monday slot 1, …, Saturday slot 23).
- Each time slot is 6 bytes: `SubjectID`, `InstructorID`, `RoomID`, each a little-endian `uint16`. `0` means empty.
- One section is 144 × 6 = **864 bytes**. A university schedule is the sections one after another, so its length is always a multiple of 864.

Reading slot `t` of day `d` for section `s` with JavaScript:

```js
const view = new DataView(arrayBuffer)
const offset = ((s * 144) + (d * 24) + t) * 6
const subjectId    = view.getUint16(offset,     true)
const instructorId = view.getUint16(offset + 2, true)
const roomId       = view.getUint16(offset + 4, true)
```

The serializer is `SerializeUniversitySchedule` in [`Schedule/UniTimeTables.go`](Schedule/UniTimeTables.go).
