# 2. Data model and data structures

[Back to index](README.md) · Previous: [Architecture and start-up](01-architecture-and-startup.md) · Next: [CRUD operations](03-crud-operations.md)

- [2.1 Domain concepts](#21-domain-concepts)
- [2.2 Entity relationship diagram](#22-entity-relationship-diagram)
- [2.3 Physical storage](#23-physical-storage)
- [2.4 Go type model (UML)](#24-go-type-model-uml)
- [2.5 The time grid](#25-the-time-grid)
- [2.6 Timetable structures](#26-timetable-structures)
- [2.7 The university schedule index (USI)](#27-the-university-schedule-index-usi)
- [2.8 Binary schedule format](#28-binary-schedule-format)
- [2.9 Instructor availability bitmap](#29-instructor-availability-bitmap)
- [2.10 Room occupancy counters](#210-room-occupancy-counters)
- [2.11 Subjects: hours, gym flag, designated instructors](#211-subjects-hours-gym-flag-designated-instructors)
- [2.12 The encoding resource](#212-the-encoding-resource)
- [2.13 In-memory global state](#213-in-memory-global-state)
- [2.14 The sample dataset](#214-the-sample-dataset)

---

## 2.1 Domain concepts

- A **department** owns **curricula**, **instructors** and **rooms**. Department `0` (General) owns the shared ones.
- A **curriculum** is a tree stored as one document: year levels → semesters (index `0`, `1`, `2`) → subjects.
  Each semester entry carries a `Sections` count, the number of class groups that take it.
- **Subjects** live in a global catalog, but curricula **embed copies** of them. The scheduler reads the copies.
- A **semester schedule** (`UniTimeTables`) is one weekly timetable per active section of every curriculum in the
  university, for one semester. There are three such schedules, one per semester index.
- Each timetable slot names a subject, an instructor and a room by ID; `0` means empty.

Nothing in the stored schedule says which section a timetable belongs to. The mapping is positional and is
recomputed from the curricula every time ([2.7](#27-the-university-schedule-index-usi)).

## 2.2 Entity relationship diagram

This is the **logical** model. JSON files and MongoDB store the same shapes: one document per department, curriculum,
subject, instructor and room, plus one blob per semester schedule.

```mermaid
erDiagram
    DEPARTMENT {
        uint16 DepartmentID PK "0 = General (shared)"
        string Code "login uses ID + Code"
        string Name
        string SaltedHashedPassword "bcrypt hash, never returned"
    }
    CURRICULUM {
        uint16 CurriculumID PK "order defines schedule positions"
        uint16 DepartmentID FK
        string CurriculumCode "e.g. BSIT"
        string CurriculumName
    }
    YEAR_LEVEL {
        int index "position in YearLevels"
        string Name
        bool IsActive "inactive levels are never scheduled"
    }
    SEMESTER_PLAN {
        int index "0 1st, 1 2nd, 2 mid-year"
        string Name
        int Sections "number of class groups"
    }
    CURRICULUM_SUBJECT {
        uint16 ID FK "catalog subject ID"
        uint8 LecHours "copied from catalog"
        uint8 LabHours "copied from catalog"
        uint16 BitFlags "bit 0 = gym"
        uint16_list DesignatedInstructorsID "optional"
    }
    SUBJECT {
        uint16 ID PK
        string Code
        string Name
        uint8 LecHours
        uint8 LabHours
        uint16 BitFlags
    }
    INSTRUCTOR {
        uint16 InstructorID PK
        uint16 DepartmentID FK "0 = shared"
        string FirstName
        string MiddleInitial
        string LastName
        string_list Time "3 decimal uint64, 1 bit per slot, 1 = unavailable"
    }
    ROOM {
        uint16 RoomID PK
        uint16 DepartmentID FK "0 = shared"
        string Name "unique"
        uint16 Capacity "sections per slot, 1 to 15"
        uint16 RoomType "0 lec, 1 lab, 2 gym"
        uint16_list SharingDepartments "optional, general rooms only"
    }
    SEMESTER_SCHEDULE {
        int Semester PK "0, 1, 2"
        bytes Schedule "N x 864 bytes"
    }
    SECTION_TIMETABLE {
        int USI "implicit position"
    }
    TIME_SLOT {
        int day "0 Mon .. 5 Sat"
        int slot "0 .. 23"
        uint16 SubjectID FK "0 = empty"
        uint16 InstructorID FK
        uint16 RoomID FK
    }
    GENERATION_RESULT {
        uint16 DepartmentID PK "memory only"
        int Semester PK
        string Status
        string Message
    }

    DEPARTMENT ||--o{ CURRICULUM : owns
    DEPARTMENT ||--o{ INSTRUCTOR : employs
    DEPARTMENT ||--o{ ROOM : owns
    CURRICULUM ||--|{ YEAR_LEVEL : embeds
    YEAR_LEVEL ||--|{ SEMESTER_PLAN : embeds
    SEMESTER_PLAN ||--o{ CURRICULUM_SUBJECT : embeds
    SUBJECT ||--o{ CURRICULUM_SUBJECT : "copied into"
    CURRICULUM_SUBJECT }o--o{ INSTRUCTOR : designates
    ROOM }o--o{ DEPARTMENT : "shared with"
    SEMESTER_SCHEDULE ||--|{ SECTION_TIMETABLE : "concatenates"
    SEMESTER_PLAN ||--o{ SECTION_TIMETABLE : "Sections count gives"
    SECTION_TIMETABLE ||--|{ TIME_SLOT : "6 x 24"
    TIME_SLOT }o--o| SUBJECT : schedules
    TIME_SLOT }o--o| INSTRUCTOR : "taught by"
    TIME_SLOT }o--o| ROOM : "held in"
    DEPARTMENT ||--o{ GENERATION_RESULT : "has per semester"
```

### Which relationships are enforced

| Relationship | Enforced? | By whom |
|---|---|---|
| Room names unique | yes | JSON writer: case- and whitespace-insensitive; Mongo writer: exact match ([`JsonWriterRooms.go#L34-L38`](../StorageResources/JsonWriterRooms.go#L34-L38), [`MongodbWriterRooms.go#L42-L49`](../StorageResources/MongodbWriterRooms.go#L42-L49)) |
| Room capacity at most 15 | yes | both room writers |
| Subject cannot be deleted while a curriculum embeds it or a schedule uses it | yes | [`SubjectsDelete.go`](../Routes/RoutesV1/SubjectsDelete.go) |
| Room / instructor cannot be deleted while a schedule uses it | yes | [`RoomsDelete.go`](../Routes/RoutesV1/RoomsDelete.go), [`InstructorsDelete.go`](../Routes/RoutesV1/InstructorsDelete.go) |
| Instructor cannot be deleted while any curriculum designates them | yes | [`InstructorsDelete.go#L73-L91`](../Routes/RoutesV1/InstructorsDelete.go#L73-L91) |
| Instructor cannot move to another non-General department while a curriculum outside that department designates them | yes | [`InstructorsPatch.go#L69-L98`](../Routes/RoutesV1/InstructorsPatch.go#L69-L98) |
| Curriculum's `DepartmentID` exists | no | |
| Deleting a department deletes its curricula | yes | [`DepartmentDelete.go`](../Routes/RoutesV1/DepartmentDelete.go) |
| Deleting a department deletes its rooms and instructors | **no** (orphans remain; the sample data has rooms and instructors of a department `5` that does not exist) | |
| Curriculum subject copy matches the catalog | JSON mode only, on subject update | [`JsonWriterSubjects.go#L102-L113`](../StorageResources/JsonWriterSubjects.go#L102-L113) |
| Schedule length equals the number of active sections | checked, not enforced | `HorizontalValidation`, `/v2/validate_schedules` |

## 2.3 Physical storage

### JSON mode (default)

All files live in `<project root>/TuneTableTemporaryData/` ([1.7](01-architecture-and-startup.md#where-the-data-folder-is-found)).

| File | Content | Written by |
|---|---|---|
| `departments.json` | `[]Department` | `JsonWriterDepartments.go` |
| `curriculums.json` | `[]Curriculum` with embedded year levels, semesters, subject copies | `JsonWriterCurriculums.go`, and `UpdateSubject` |
| `all-subjects.json` | `[]Subject` (catalog) | `JsonWriterSubjects.go` |
| `instructors.json` | `[]InstructorWithTimeString` (bitmap as 3 decimal strings) | `JsonWriterInstructors.go` |
| `rooms.json` | `[]Room` | `JsonWriterRooms.go` |
| `univ-sem-1.sched`, `univ-sem-2.sched`, `univ-sem-3.sched` | semester `0`, `1`, `2` schedules in the [binary format](#28-binary-schedule-format) | [`StorageSchedule/JsonWriter.go`](../StorageSchedule/JsonWriter.go) |
| `week-time-table-scedule-preferences.json` (in the **working directory**, not the data folder) | `[][]SubjectAssignmentInfo` survey answers | [`RoutesV2/SchedulePost.go`](../Routes/RoutesV2/SchedulePost.go) |

Every JSON operation is a whole-file **read-modify-write**:

```mermaid
flowchart LR
    A["lock file mutex"] --> B["FindProjectRoot()"] --> C["os.ReadFile + json.Unmarshal"]
    C --> D["sort by ID"] --> E["modify slice in memory"]
    E --> F["sort by ID"] --> G["json.MarshalIndent"] --> H["os.WriteFile (truncate + write)"] --> I["unlock"]
```

- New IDs are `last ID + 1` after sorting, or `1` for an empty file. IDs are never reused while higher ones exist.
- Readers return `(nil, nil)` when a single record is not found; handlers do not always check for `nil`
  ([chapter 5](05-findings-and-risks.md)).
- Writes are not atomic: a crash during `WriteFile` can leave a truncated file.

### MongoDB mode (`USE_DATABASE=MongoDB`)

Database `gass`, one collection per entity: `departments`, `curriculums`, `subjects`, `instructors`, `rooms`, `schedules`.
Field names are the same as in JSON (bson tags match the json tags). Collections are resolved lazily on first use.

| Operation | Implementation |
|---|---|
| Read all | `Find({}, sort by ID asc, projection _id: 0)`, decode with a 15 s cursor context |
| Read one | `FindOne({<ID field>: id})`; a missing document is an error (`mongo.ErrNoDocuments`) |
| Create | Under the writer mutex: `Find` with `sort ID desc, limit 1`, then `InsertOne` with `max + 1` |
| Update | `ReplaceOne({<ID field>: id}, document)`; rooms additionally check for a duplicate name and for zero matches |
| Delete | `DeleteOne({<ID field>: id})` |
| Schedule save | `ReplaceOne({Semester: s}, {Semester, Schedule: bytes}, upsert)` |
| Schedule load | `FindOne({Semester: s})`, then deserialize the bytes |

Schedules are stored in MongoDB as the same binary blob, inside a document `{Semester: int, Schedule: BinData}`
([`StorageSchedule/MongodbWriter.go#L17-L20`](../StorageSchedule/MongodbWriter.go#L17-L20)).

### JSON vs MongoDB behaviour

The two adapters implement the same interfaces but do not behave identically:

| Behaviour | JSON adapter | MongoDB adapter |
|---|---|---|
| Single read, missing ID | `nil, nil` | `nil, ErrNoDocuments` |
| Locking on reads | per-file mutex | none |
| Room name uniqueness | case- and whitespace-insensitive | exact string |
| `UpdateSubject` | also rewrites every curriculum's embedded copy (overwriting its `DesignatedInstructorsID`) | catalog only; curriculum copies keep the old hours |
| `UpdateCurriculum` / `UpdateDepartment` / `UpdateInstructor` with an unknown ID | error | no error (`ReplaceOne` matches nothing) |
| `DeleteSchedules` for a semester never saved | error (`os.Remove`) | error (`DeletedCount == 0`) |
| Save schedule failure | **ignored** (`SaveToBinFile` error dropped) | returned |

## 2.4 Go type model (UML)

### Resources

```mermaid
classDiagram
    class Department {
        +uint16 DepartmentID
        +string Code
        +string Name
        +string SaltedHashedPassword
    }
    class Curriculum {
        +uint16 CurriculumID
        +string CurriculumName
        +string CurriculumCode
        +uint16 DepartmentID
        +List~YearLevel~ YearLevels
        +GetTotalSections() int
        +GetTotalSectionsBySemester(semester) int
    }
    class YearLevel {
        +string Name
        +bool IsActive
        +List~Semester~ Semesters
    }
    class Semester {
        +string Name
        +int Sections
        +List~Subject~ Subjects
    }
    class Subject {
        +uint16 ID
        +string Code
        +string Name
        +uint8 LecHours
        +uint8 LabHours
        +uint16 BitFlags
        +List~uint16~ DesignatedInstructors
        +IsGymType() bool
        +Serialize() uint32
        +Deserialize(uint32)
    }
    class Instructor {
        +uint16 InstructorID
        +uint16 DepartmentID
        +string FirstName
        +string MiddleInitial
        +string LastName
        +int AssignedSubjects
        +float32 TotalTeachingHours
        +InstructorTimeSlotBitMap Time
    }
    class InstructorWithTimeString {
        +uint16 InstructorID
        +uint16 DepartmentID
        +string FirstName
        +string MiddleInitial
        +string LastName
        +List~string~ Time
    }
    class InstructorTimeSlotBitMap {
        <<array of 3 uint64>>
        +SetAvailability(available, day, slot)
        +GetAvailability(day, slot) bool
        +Stringify() List~string~
        +StringParse(List~string~) error
        +Serialize() bytes
    }
    class Room {
        +uint16 RoomID
        +uint16 DepartmentID
        +uint16 Capacity
        +uint16 RoomType
        +string Name
        +List~uint16~ SharingDepartments
        -timeSlotClassCount 72 bytes
        +GetTimeSlotClassCount(day, slot) uint8
        +IncTimeSlotClassCount(day, slot)
        +DecTimeSlotClassCount(day, slot)
        +SetTimeSlotClassCount(day, slot, n)
    }
    Department "1" --> "*" Curriculum : DepartmentID
    Department "1" --> "*" Instructor : DepartmentID
    Department "1" --> "*" Room : DepartmentID
    Curriculum *-- YearLevel
    YearLevel *-- Semester
    Semester *-- Subject
    Instructor *-- InstructorTimeSlotBitMap
    InstructorWithTimeString ..> Instructor : storage form of
```

`Instructor.AssignedSubjects`, `Instructor.TotalTeachingHours` and `Room.timeSlotClassCount` are **working fields** used
by the GA. They are not persisted. `Room.timeSlotClassCount` is unexported, so neither JSON nor BSON ever sees it.

### Schedules

```mermaid
classDiagram
    class TimeSlot {
        -uint16 subjectID
        -uint16 instructorID
        -uint16 roomID
        +Set(subject, instructor, room) error
        +GetSubjectID() uint16
        +GetInstructorID() uint16
        +GetRoomID() uint16
    }
    class DayTimeTable {
        <<array of 24 TimeSlot>>
        +GetTimeSlot(slot) TimeSlot
        +IsTimeAvailable(start, size) bool
    }
    class WeekTimeTable {
        <<array of 6 DayTimeTable>>
        +GetDayTimeTable(day) DayTimeTable
        +GetWeekSubjectsJSON() List~TimeSlotSubjectJSON~
    }
    class UniTimeTables {
        <<slice of WeekTimeTable>>
        +GetWeekTimeTable(usi) WeekTimeTable
        +IsEmpty() bool
        +VerticalValidation(rooms) List~error~
        +VerticalRangedValidation(rooms, ...) List~error~
    }
    class TimeSlotSubjectJSON {
        +uint16 SubjectID
        +uint16 InstructorID
        +uint16 RoomID
        +int Day
        +int StartingTimeSlot
        +int TimeSlotSize
    }
    class UniInstructorValidationError {
        +string Msg
        +int Day
        +int TimeSlot
        +uint16 InstructorID
        +List~uint16~ OverlappingSections
    }
    class UniRoomValidationError {
        +string Msg
        +int Day
        +int TimeSlot
        +uint16 RooomID
        +List~uint16~ OverlappingSections
    }
    UniTimeTables *-- WeekTimeTable
    WeekTimeTable *-- DayTimeTable
    DayTimeTable *-- TimeSlot
    WeekTimeTable ..> TimeSlotSubjectJSON : extracts blocks
    UniTimeTables ..> UniInstructorValidationError : reports
    UniTimeTables ..> UniRoomValidationError : reports
```

Package functions: `SerializeUniversitySchedule`, `DeserializeUniversitySchedule`, `NewUniTimeTables`.

### Persistence ports and adapters

```mermaid
classDiagram
    class readerRepository {
        <<interface>>
        +ReadAllCurriculum()
        +ReadCurriculum(id)
        +ReadAllSubjects()
        +ReadSubject(id)
        +ReadAllDepartments()
        +ReadDepartment(id)
        +ReadAllInstructors()
        +ReadInstructor(id)
        +ReadDepartmentInstructors(dept)
        +ReadAllRooms()
        +ReadRoom(id)
    }
    class writerRepository {
        <<interface>>
        +CreateDepartment / UpdateDepartment / DeleteDepartment
        +CreateSubject / UpdateSubject / DeleteSubject
        +CreateCurriculum() uint16 / UpdateCurriculum / DeleteCurriculum
        +CreateInstructor / UpdateInstructor / DeleteInstructor
        +CreateRoom / UpdateRoom / DeleteRoom
    }
    class ResourcesPersistence {
        +readerRepository ReaderService
        +writerRepository WriterService
    }
    class JsonReader
    class JsonWriter
    class MongodbReader {
        +MongoDB Mongo
    }
    class MongodbWriter {
        -Mutex mutex
        +MongoDB Mongo
    }
    class loadRepository {
        <<interface>>
        +LoadSchedules(semester) UniTimeTables
    }
    class saveRepository {
        <<interface>>
        +SaveSchedules(schedule, semester)
        +DeleteSchedules(semester)
    }
    class SchedulePersistence {
        +saveRepository SaveService
        +loadRepository LoadService
    }
    class SchedJsonReader
    class SchedJsonWriter
    class SchedMongodbReader
    class SchedMongodbWriter
    ResourcesPersistence o-- readerRepository
    ResourcesPersistence o-- writerRepository
    readerRepository <|.. JsonReader
    readerRepository <|.. MongodbReader
    writerRepository <|.. JsonWriter
    writerRepository <|.. MongodbWriter
    SchedulePersistence o-- loadRepository
    SchedulePersistence o-- saveRepository
    loadRepository <|.. SchedJsonReader
    loadRepository <|.. SchedMongodbReader
    saveRepository <|.. SchedJsonWriter
    saveRepository <|.. SchedMongodbWriter
```

`ResourcesPersistence` is `StorageResources.Persistence`, `SchedulePersistence` is `StorageSchedule.Persistence`, and
the `Sched*` classes are the `JsonReader`, `JsonWriter`, `MongodbReader` and `MongodbWriter` types of package `StorageSchedule`.
The interfaces are unexported, but any type with the right methods can be assigned to the exported fields. The tests
and the experiments behind chapter 5 rely on this.

### Algorithm and application-state types

```mermaid
classDiagram
    class EncodingResource {
        +IsSchedIdxToSubIdToSkip "map usi to map subjectID to bool"
        +DeptIdToInstructors "map dept to list of Instructor"
        +DeptIdToRoomtypeToRooms "map dept to map type to list of Room"
        +IdToInstructor "map id to *Instructor (flattened)"
        +IdToRoom "map id to *Room (flattened)"
        +MakeCopy() EncodingResource
        +EstimateMemoryUsageInBytes() uint64
    }
    class SchedAndResources {
        +UniTimeTables UniSched
        +EncodingResource Resources
    }
    class IterIndices {
        +int Usi
        +int Curriculum
        +int YearLevel
        +int Semester
        +int Section
    }
    class IterValues {
        +UniTimeTables Sched
        +WeekTimeTable WeekSched
        +Curriculum Curriculum
        +YearLevel YearLevel
        +Semester Semester
    }
    class MissingResources {
        +int InstructorTimeSlot
        +int RoomLecTimeSlot
        +int RoomLabTimeSlot
        +int RoomGymTimeSlot
    }
    class scheduleCache {
        -RWMutex rw_mutex
        -semester_schedule "array of 3 UniTimeTables"
    }
    class DeptSchedGenKey {
        +uint16 DepartmentID
        +int Semester
    }
    class SchedGenResult {
        +SchedGenStatusType Status
        +string Message
        +List~float64~ FitnessProgressionDepartment
        +List~float64~ FitnessProgressionUniversity
    }
    SchedAndResources *-- EncodingResource
    DeptSchedGenKey ..> SchedGenResult : key of
```

### API DTOs (not persisted)

| Type | Defined in | Used by |
|---|---|---|
| `SubjectAssignmentInfo` (`SubjectID`, `InstructorID`, `RoomID`, codes/names, `DayIdx`, `TimeSlotIdx`, `SubjectTimeSlots`) | [`RoutesV1/ScheduleGet.go#L13`](../Routes/RoutesV1/ScheduleGet.go#L13) | `/v2/class_json_schedule` output, body of the move routes, survey records |
| `RoomSubjectAssignmentInfo` | [`RoutesV1/RoomsGet.go#L87`](../Routes/RoutesV1/RoomsGet.go#L87) | `/v1/room_allocation` |
| `InstructorSubjectAssignmentInfo` | [`RoutesV2/InstructorsGet.go#L191`](../Routes/RoutesV2/InstructorsGet.go#L191) | `/v2/instructor_resources` |
| `*TablePage` (`Rooms`, `Subjects`, `Curriculums`, `Departments`, `Instructors` + total) | the matching `*Get.go` files | paginated list routes |
| `CurriculumMicroData`, `YearLevelMicroData` | [`RoutesV1/DepartmentsGet.go#L13-L23`](../Routes/RoutesV1/DepartmentsGet.go#L13-L23) | `/v1/department_data` |
| `TimeSlotMoveAvailability` (`[6][24]bool`) | [`RoutesV2/ScheduleSubjectGet.go#L17`](../Routes/RoutesV2/ScheduleSubjectGet.go#L17) | `/v2/available_subject_moves` |

## 2.5 The time grid

Constants in [`Resources/Const/SchedulingConstants.go`](../Resources/Const/SchedulingConstants.go):

| Constant | Value | Meaning |
|---|---|---|
| `N_WEEKLY_SCHOOL_DAYS` | 6 | Monday (`0`) to Saturday (`5`) |
| `N_DAILY_SCHOOL_HOURS` | 12 | teaching hours per day |
| `N_HOUR_TIME_SLOTS` | 2 | 30-minute slots |
| `N_DAILY_TIME_SLOTS` | 24 | slots per day |
| `N_WEEKLY_TIME_SLOTS` | 144 | slots per week |

The backend never stores clock times. The frontend labels slot `n` as `07:00 + 30 min × n`, so the day runs 07:00–19:00.
The fitness function relies on two windows:

| Slots | Clock | Used for |
|---|---|---|
| 8–11 | 11:00–13:00 | lunch window (one free slot here counts as a lunch break) |
| 20–23 | 17:00–19:00 | "after 5 pm" penalty |

Subject hours convert to slots with `hours × N_HOUR_TIME_SLOTS`, so a 3-hour lecture is a 6-slot block.

## 2.6 Timetable structures

All timetable types are arrays of plain values ([`Schedule/`](../Schedule)):

```text
TimeSlot        = { subjectID, instructorID, roomID uint16 }      6 bytes, 0 = empty
DayTimeTable    = [24]TimeSlot                                    144 bytes
WeekTimeTable   = [6]DayTimeTable                                 864 bytes (one section)
UniTimeTables   = []WeekTimeTable                                 N × 864 bytes (one semester)
```

Consequences:

- `copy(dst, src)` on a `UniTimeTables` is a full deep copy, so cloning an individual is one memory copy.
- Indexing past day `5` or slot `23` panics. The accessors `GetDayTimeTable`, `GetTimeSlot` and `IsTimeAvailable` panic
  with explicit messages; raw indexing panics with Go's index-out-of-range.
- `IsTimeAvailable(start, size)` only checks the **section's own** slots for `subjectID == 0`.
  Instructor and room availability are separate checks against the encoding resource.

### Blocks

`WeekTimeTable.GetWeekSubjectsJSON()` ([`WeekTimeTable.go#L25`](../Schedule/WeekTimeTable.go#L25)) turns a week into
**blocks**: maximal runs of consecutive slots on one day with identical `(subject, instructor, room)`.
The GA's crossover and mutation work on blocks, and the JSON schedule routes return them.
The same run-length scan is duplicated in the room, instructor and JSON schedule handlers.

```text
day 0:  [S7 I3 R4][S7 I3 R4][S7 I3 R4][S7 I3 R4][ 0 ][ 0 ][S9 I3 R11][S9 I3 R11] ...
          └────────── block {S7, I3, R4, day 0, start 0, size 4} ─┘          └ block {S9 ..., start 6, size 2}
```

## 2.7 The university schedule index (USI)

This is the single most important idea for reasoning about the backend.

A semester schedule is a flat list of section timetables. It carries **no labels**: no curriculum ID, no year level,
no section letter. Position `usi` is mapped back to a section by walking the curricula in a fixed order, implemented
once in `IterateSectionsWeekSchedule` ([`IndividualIterator.go#L64`](../GeneticAlgorithm/IndividualIterator.go#L64)):

```text
usi := 0
for curriculum in curricula            // always sorted by CurriculumID (both adapters sort)
    for yearLevel in curriculum.YearLevels
        if !yearLevel.IsActive            -> skip
        if semester >= len(Semesters)     -> skip
        for section in 0 ..< Semesters[semester].Sections
            callback(usi, curriculum, yearLevel, section)
            usi++
```

```mermaid
flowchart LR
    subgraph curricula["Curricula sorted by CurriculumID (semester 0, sample data)"]
        C1["1 BECED (TED)<br/>4 years x 4 sections"]
        C2["2 BSBM-FM (TED)"]
        C5["5 BSCS (DIT)"]
        C10["10 BSIT (DIT)"]
        C12["12 BSTM (DOM)"]
    end
    subgraph sched["univ-sem-1.sched (192 x 864 bytes)"]
        P1["usi 0-15"]
        P2["usi 16-31"]
        P5["usi 64-79"]
        P10["usi 144-159"]
        P12["usi 176-191"]
    end
    C1 --> P1
    C2 --> P2
    C5 --> P5
    C10 --> P10
    C12 --> P12
```

Sample semester-0 layout (all twelve curricula have four active year levels with four sections each):

| usi | Curriculum | Dept | | usi | Curriculum | Dept |
|---|---|---|---|---|---|---|
| 0–15 | 1 BECED | TED | | 96–111 | 7 BSE-Math | TED |
| 16–31 | 2 BSBM-FM | TED | | 112–127 | 8 BSE-Science | TED |
| 32–47 | 3 BSBM-HRM | DOM | | 128–143 | 9 BSHM | DOM |
| 48–63 | 4 BSBM-MM | DOM | | 144–159 | 10 BSIT | DIT |
| 64–79 | 5 BSCS | DIT | | 160–175 | 11 BSPsych | DAS |
| 80–95 | 6 BSE-English | TED | | 176–191 | 12 BSTM | DOM |

Within a curriculum, `usi = start + Σ(sections of earlier active year levels) + section`.
Departments are **interleaved**: a department's sections are not contiguous.

Invariants that every writer must keep:

1. `len(schedule[s]) == GetTotalNumberOfSections(curricula, s)` for each semester `s`.
2. The order of timetables equals the iteration order above.
3. Any change to curricula that changes (1) or (2) must splice the stored schedules in the same request.
   This is what the curriculum routes' "re-indexing" does ([chapter 3](03-crud-operations.md#35-curricula-and-schedule-re-indexing)).

When the invariant breaks, nothing fails loudly at first. Every later section silently reads its neighbour's timetable.
Only validation reports a length mismatch (verified: [chapter 5](05-findings-and-risks.md)).
If `len(schedule)` is **shorter** than the curricula expect, the iterator indexes past the end and panics.

Empty timetables are all identical, so a misalignment is harmless until the shifted sections contain classes.

## 2.8 Binary schedule format

Used by `.sched` files, the Mongo `schedules` documents, `GET /v1/university_schedule` and `GET /v1/class_schedule`
([`UniTimeTables.go#L38-L90`](../Schedule/UniTimeTables.go#L38-L90)).

```text
offset(usi, day, slot) = ((usi × 144) + (day × 24) + slot) × 6

byte:   0         1         2          3          4        5
      ┌─────────────────────┬─────────────────────┬────────────────────┐
      │ SubjectID (LE u16)  │ InstructorID (LE)   │ RoomID (LE u16)    │
      └─────────────────────┴─────────────────────┴────────────────────┘

file:  [ section 0: 864 bytes ][ section 1: 864 bytes ] ... [ section N-1 ]
```

- Section count = `len(bytes) / 864`; trailing bytes that do not fill a section are ignored.
- There is no header, no version and no checksum. The file only makes sense together with the current curricula.
- The frontend mirrors the format in `src/js/schedule.js` (`serializeSchedule` / `deserializeSchedule`),
  and `POST /v1/university_schedule` exists to check that a client encodes it byte-for-byte.

## 2.9 Instructor availability bitmap

`InstructorTimeSlotBitMap` is `[3]uint64` ([`InstructorTimeSlotMap.go#L35`](../Resources/Instructors/InstructorTimeSlotMap.go#L35)).
The limb count is derived at compile time from `144 / 64` rounded up through a constant bit-reduction trick (`u1BitReduce`).

```text
bit index i = day × 24 + slot            (0 … 143)
limb = i / 64,  bit = i % 64
value 0 = available, 1 = unavailable

limb 0: bits   0– 63  →  Mon 0–23, Tue 0–23, Wed 0–15
limb 1: bits  64–127  →  Wed 16–23, Thu 0–23, Fri 0–23, Sat 0–7
limb 2: bits 128–143  →  Sat 8–23            (bits 144–191 unused)
```

- `GetAvailability` returns `bit == 0` ([`#L84`](../Resources/Instructors/InstructorTimeSlotMap.go#L84)). The comment on
  `Instructor.Time` says the opposite; the code is the truth (also noted in API.md).
- Storage and the REST API use **decimal strings** (`["0","774","0"]`) because JavaScript numbers cannot hold 64 bits.
  `StringParse` returns an error for a wrong length or a non-numeric string, but every caller (both readers and the
  instructor add/update handlers) ignores it. A malformed `Time` array is therefore stored and read as zero, or only
  partly filled, which means "available".
- The GA uses the same bitmap as its live "is this instructor free" table. Booking a class sets the bit to 1;
  moving a class sets the old bits back to 0.

## 2.10 Room occupancy counters

Each `Room` carries `timeSlotClassCount [72]uint8`: two 4-bit counters per byte, one counter per weekly slot
([`Rooms.go#L24`](../Resources/Rooms/Rooms.go#L24)).

```text
i = day × 24 + slot          byte = i / 2
even i → low nibble          odd i → high nibble

byte k:  [ high nibble: slot 2k+1 ][ low nibble: slot 2k ]
```

- `IncTimeSlotClassCount` panics if the count would exceed the room's `Capacity` or 15.
- `DecTimeSlotClassCount` is a no-op at 0.
- A booking is possible while `count < Capacity`, which is how one room can host several sections at once
  (the sample data has two rooms with capacity 4 and 10).

## 2.11 Subjects: hours, gym flag, designated instructors

[`Resources/Curriculum/Subject.go`](../Resources/Curriculum/Subject.go):

| Field | Effect on scheduling |
|---|---|
| `LecHours` | One contiguous block of `LecHours × 2` slots in a **lecture** room (`RoomType 0`) |
| `LabHours` | One contiguous block of `LabHours × 2` slots in a **lab** room (`RoomType 1`) |
| `BitFlags & 1` (gym) | Both blocks go to **gym** rooms (`RoomType 2`), General gyms first, then department gyms |
| `DesignatedInstructorsID` (curriculum copy) | Only these instructors (from the curriculum's department or General) may teach it. IDs from other departments are ignored; if none remain, encoding fails. |

Lecture and lab blocks of one subject in one section are always taught by **the same instructor**. Horizontal
validation enforces this ([`ValidateIndividual.go#L302-L321`](../GeneticAlgorithm/ValidateIndividual.go#L302-L321)).
Block placement is otherwise independent: the two blocks may be on different days.

`Subject.Serialize()` packs `[16-bit flags][8-bit lab][8-bit lec]` into a `uint32`. It is only exercised by tests;
storage uses JSON fields.

## 2.12 The encoding resource

`EncodingResource` ([`EncodingResource.go#L19-L26`](../GeneticAlgorithm/EncodingResource.go#L19-L26)) is the GA's
working memory for **one individual**: a mutable copy of every instructor and room, with live booking state.

```mermaid
flowchart TB
    subgraph ER["EncodingResource (one per individual)"]
        SK["IsSchedIdxToSubIdToSkip<br/>usi → subjectID → true<br/>'this subject is already placed in this section'"]
        DI["DeptIdToInstructors<br/>dept → list of Instructor<br/>(availability bitmap, load counters)"]
        DR["DeptIdToRoomtypeToRooms<br/>dept → roomType → list of Room<br/>(occupancy counters)"]
        II["IdToInstructor<br/>id → pointer into DeptIdToInstructors"]
        IR["IdToRoom<br/>id → pointer into DeptIdToRoomtypeToRooms"]
    end
    DI -. flattened .-> II
    DR -. flattened .-> IR
```

| Function | Purpose |
|---|---|
| `ReadDefaultEncodingResource(persistence)` | Reads all rooms and instructors and builds an **empty** resource: nothing booked, base availability only. Built once per `encode_schedule` call and used as the template. |
| `MakeCopy()` | Deep copy of maps and slices, then rebuilds the two flattened pointer maps. |
| `GenerateEncodingResourceFromUniTimeTable(schedule, curricula, semester, default)` | Copy of the default, then replays **every** section of the semester: mark the instructor unavailable, increment the room counter, mark the subject placed, add load. It is deliberately university-wide, because General rooms and instructors are shared between departments. |
| `IsEqualEncodingResource(a, b)` | Compares placed subjects, instructors (incl. bitmap and load counters) and rooms (incl. all 144 counters). The GA uses it as an invariant check after mutation. |
| `ValidateEncodingResource` | Cross-checks a resource against a schedule (used by `/v2/validate_schedules`). |

Shuffling and sorting in the encoder reorder the slices inside `DeptIdToInstructors` and `DeptIdToRoomtypeToRooms`,
which leaves `IdToInstructor` and `IdToRoom` pointing at the wrong elements. The encoder therefore rebuilds both maps
before it returns ([`GenerateIndividual.go#L724-L743`](../GeneticAlgorithm/GenerateIndividual.go#L724-L743)). Code that
shuffles these slices must do the same.

Measured size: about 25 KB for the sample data (`EstimateMemoryUsageInBytes`). A full population of 200 resources plus
200 schedules of 192 sections is roughly 5 MB + 33 MB.

## 2.13 In-memory global state

| State | Type | Lifetime | Notes |
|---|---|---|---|
| Schedule cache | `[3]UniTimeTables` + RWMutex | Filled lazily; replaced on writes and by the GA after every generation; cleared only by the complete-reset route | Holds the **same slice** handlers mutate in place. |
| Generation queue | `[]DeptSchedGenKey` | Until popped | Duplicate `(department, semester)` pairs are rejected. |
| Generation results | `map[DeptSchedGenKey]SchedGenResult` | Until restart | Status values: `not started`, `on queue`, `in progress`, `success`, `failed`, `internal server error`. |
| `IsGeneratingSchedule` | `atomic.Bool` | While a worker runs | |
| `RecentScheduleUpdate` | `atomic.Uint64` | | Declared, never used. |

## 2.14 The sample dataset

Numbers from `TuneTableTemporaryData/` as shipped with the backend (used by the tests and the experiments in this documentation):

| Item | Count |
|---|---|
| Departments | 5 (`GEN`, `DIT`, `DAS`, `DOM`, `TED`) |
| Curricula | 12, each with four year levels and four sections per semester entry |
| Subjects | 290 (4 gym subjects, all lecture-only; max lecture 6 h, max lab 9 h) |
| Curriculum subjects with designated instructors | 5 (BSCS general-education and math subjects) |
| Instructors | 89 (1 General; 2 with any unavailable slot) |
| Rooms | 107 (2 General lecture rooms, 1 General gym; capacities 1 except one 4 and one 10) |
| Sections per semester | 192 / 184 / 24 (semester 0 / 1 / 2) |
| Sections per department, semester 0 | TED 80, DOM 64, DIT 32, DAS 16 |
| Weekly contact hours per section, semester 0 | 2 to 31, mean 20.2 |
| Blocks per section, semester 0 | 1 to 12 |
| Stored schedules | `univ-sem-1.sched` (192 sections) and `univ-sem-2.sched` (184): only DIT is filled; no mid-year file |
| Orphans | 12 rooms and 11 instructors with `DepartmentID 5`, which is not a department |
