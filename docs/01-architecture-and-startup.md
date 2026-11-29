# 1. Architecture and start-up

[Back to index](README.md) · Next: [Data model and data structures](02-data-model-and-structures.md)

- [1.1 System context](#11-system-context)
- [1.2 Repository layout](#12-repository-layout)
- [1.3 Layered architecture](#13-layered-architecture)
- [1.4 Package dependency graph](#14-package-dependency-graph)
- [1.5 Design patterns in use](#15-design-patterns-in-use)
- [1.6 Runtime view: goroutines and shared state](#16-runtime-view-goroutines-and-shared-state)
- [1.7 Start-up sequence](#17-start-up-sequence)
- [1.8 Configuration and run modes](#18-configuration-and-run-modes)
- [1.9 Request pipeline](#19-request-pipeline)
- [1.10 Route registry](#110-route-registry)
- [1.11 Concurrency and locking model](#111-concurrency-and-locking-model)
- [1.12 Error-handling and logging conventions](#112-error-handling-and-logging-conventions)

---

## 1.1 System context

TuneTable is three repositories that are cloned side by side:

| Repository | Role at runtime |
|---|---|
| `TuneTableBackend` (this one) | One Go process: REST API, genetic algorithm, persistence, and (in release mode) the web server for the built frontend in `./dist` |
| `TuneTableFrontend` | React + MUI single-page app built with Vite. In development it runs on Vite (`:5173`) and calls `http://localhost:3000`; in release it is built into the backend's `dist/` and calls the same origin (`DEV = false` in `src/js/basics.js`) |
| `TuneTableTemporaryData` | Sample JSON data and Python validators. `make devr_local` / `make devr` copy it into `TuneTableBackend/TuneTableTemporaryData/` for JSON mode and for the tests |

```mermaid
flowchart TB
    U["Department staff<br/>(one account per department)"]
    subgraph dev["Development setup"]
        V["Vite dev server :5173"]
        B1["Backend :3000<br/>GIN_MODE=debug, AUTH=off, CORS on"]
    end
    subgraph rel["Release / LAN setup"]
        B2["Backend :PORT<br/>serves ./dist + API, CORS off"]
    end
    D[("TuneTableTemporaryData/*.json<br/>univ-sem-N.sched")]
    M[("MongoDB 'gass'")]
    DATA["TuneTableTemporaryData repo<br/>(sample data, validators)"]

    U --> V --> B1
    U --> B2
    B1 --> D
    B2 --> D
    B2 --> M
    DATA -- "make devr_local / devr" --> D
```

## 1.2 Repository layout

```text
TuneTableBackend/
├── main.go                 Entry point: picks persistence, initialises globals, configures cookies,
│                           middleware and every route, then listens on $PORT
├── Auth/                   Login / logout / who, cookie session store, per-request permission checks
├── RouteGlobals/           Process-wide state: persistence handles, per-semester schedule cache,
│                           generation queue, generation results, IsGeneratingSchedule flag, re-index mutex
├── Routes/
│   ├── RoutesV1/           Most CRUD handlers, schedule generation entry point and worker,
│   │                       Obtain* schedule loaders, query-parameter validators
│   └── RoutesV2/           Instructor pages, section-level schedule JSON, subject moves, validation,
│                           resource estimate, survey preferences (re-uses RoutesV1 helpers)
├── GeneticAlgorithm/       The scheduler: encoding resource, constructive encoder, GA loop, crossover,
│                           mutation, fitness, horizontal validation, the section iterator, estimates
├── Schedule/               Timetable value types (TimeSlot … UniTimeTables), binary (de)serialisation,
│                           vertical (clash) validation
├── Resources/              Domain types
│   ├── Const/              Week dimensions (6 days × 12 h × 2 slots)
│   ├── Curriculum/         Curriculum, YearLevel, Semester, Subject, section labels, semester names
│   ├── Departments/        Department
│   ├── Instructors/        Instructor + 144-bit availability bitmap
│   └── Rooms/              Room + packed 4-bit per-slot occupancy counters
├── StorageResources/       Repository interfaces + JSON-file and MongoDB implementations (resources)
├── StorageSchedule/        Load/save/delete of semester schedules (.sched files or Mongo `schedules`)
├── Utils/                  Project-root discovery, string matching, binary file I/O, RNG, slice helpers, IP
├── Tests/                  Extra data-structure tests and a Node.js serialization client
├── main_test.go            Integration tests and benchmarks that drive the router with httptest
├── makefile                Build, data download/packing, test orchestration
├── scheduling-system-temporary-data-empty/   Minimal seed (GEN + DEFAULT departments)
├── win-64-build/           Windows launch scripts for the prebuilt release
└── TuneTableTemporaryData/ (git-ignored) JSON data and .sched files used in JSON mode
```

## 1.3 Layered architecture

The code follows a layered design. Dependencies point downward, with three exceptions called out in [1.4](#14-package-dependency-graph).

```mermaid
flowchart TB
    subgraph L1["1. Client"]
        FE["React frontend<br/>fetch with cookies"]
    end
    subgraph L2["2. Transport (main.go)"]
        GIN["gin.Default: Logger + Recovery"]
        STATIC["static.Serve('/', ./dist)"]
        SESS["sessions.Sessions('session_id', cookie store)"]
        CORS["cors.New (dev only)"]
    end
    subgraph L3["3. Handlers"]
        AUTH["Auth<br/>Login, LogOut, Who,<br/>IsAuthSuccess, IsDepartmentAllowed"]
        V1["RoutesV1<br/>CRUD, schedule reads,<br/>generation, Obtain* loaders"]
        V2["RoutesV2<br/>instructors, section JSON,<br/>moves, validate, estimate"]
    end
    subgraph L4["4. Application state (RouteGlobals)"]
        CACHE["Schedule cache [3 semesters]"]
        QUEUE["Generation queue + results map"]
        FLAGS["IsGeneratingSchedule, ReindexUniSchedMutex"]
        PH["ResourcesPersistence,<br/>SchedulePersistence handles"]
    end
    subgraph L5["5. Domain and algorithm"]
        GA["GeneticAlgorithm"]
        SCH["Schedule"]
        RES["Resources: Const, Curriculum,<br/>Departments, Instructors, Rooms"]
    end
    subgraph L6["6. Persistence ports and adapters"]
        SR["StorageResources<br/>readerRepository / writerRepository<br/>JsonReader/Writer, MongodbReader/Writer"]
        SS["StorageSchedule<br/>loadRepository / saveRepository<br/>JsonReader/Writer, MongodbReader/Writer"]
    end
    subgraph L7["7. Stores"]
        FILES[("JSON files + univ-sem-N.sched")]
        MONGO[("MongoDB gass")]
    end
    UT["Utils (cross-cutting)"]

    FE --> GIN --> STATIC --> SESS --> CORS --> L3
    L3 --> L4
    L3 --> L5
    L4 --> L5
    L3 --> L6
    L4 --> L6
    L5 --> L6
    SR --> FILES
    SR --> MONGO
    SS --> FILES
    SS --> MONGO
    L3 -.-> UT
    L5 -.-> UT
    L6 -.-> UT
```

| Layer | Responsibility | Notes |
|---|---|---|
| Transport | HTTP server, static files, sessions, CORS, panic recovery | Configured once in [`main.go`](../main.go). No custom middleware: auth is called inside handlers. |
| Handlers | Parse and validate query/body, check auth, guard against running generation, call storage and the GA, write responses | Each handler is self-contained; there is no service layer between handlers and storage. |
| Application state | Process-wide singletons shared by handlers and the worker | Package-level variables, not dependency-injected. |
| Domain and algorithm | Pure data structures and the scheduler | `GeneticAlgorithm` reads through the persistence ports for defaults (rooms, instructors) but never writes. |
| Persistence | Two port pairs with two adapters each | Selected once at start-up; everything else codes against the interfaces. |

## 1.4 Package dependency graph

Generated from `go list` (internal imports only):

```mermaid
flowchart LR
    main["main"] --> Auth
    main --> RouteGlobals
    main --> RoutesV1["Routes/RoutesV1"]
    main --> RoutesV2["Routes/RoutesV2"]
    main --> StorageResources
    main --> StorageSchedule
    main --> Utils

    RoutesV2 --> RoutesV1
    RoutesV2 --> Auth
    RoutesV2 --> GeneticAlgorithm
    RoutesV2 --> RouteGlobals
    RoutesV2 --> Schedule

    RoutesV1 --> Auth
    RoutesV1 --> GeneticAlgorithm
    RoutesV1 --> RouteGlobals
    RoutesV1 --> Schedule

    Auth --> RouteGlobals
    Auth --> Departments["Resources/Departments"]

    RouteGlobals --> GeneticAlgorithm
    RouteGlobals --> StorageResources
    RouteGlobals --> StorageSchedule
    RouteGlobals --> Schedule

    GeneticAlgorithm --> Schedule
    GeneticAlgorithm --> StorageResources
    GeneticAlgorithm --> Curriculum["Resources/Curriculum"]
    GeneticAlgorithm --> Instructors["Resources/Instructors"]
    GeneticAlgorithm --> Rooms["Resources/Rooms"]

    StorageSchedule --> Schedule
    StorageResources --> Curriculum
    StorageResources --> Instructors
    StorageResources --> Rooms
    StorageResources --> Departments

    Schedule --> Rooms
    Schedule --> Const["Resources/Const"]
    Instructors --> Const
    Rooms --> Const
```

`Utils` is imported by most packages and omitted above for readability.

Three dependencies cut across the layers and are worth knowing before refactoring:

| Edge | Why it exists | Consequence |
|---|---|---|
| `RouteGlobals → GeneticAlgorithm` | `GetDepartSchedGenResult` calls `GeneticAlgorithm.GenerateMapDeptIdToDepartment` to name the department in a message ([`GenerateScheduleTaskQueue.go#L69`](../RouteGlobals/GenerateScheduleTaskQueue.go#L69)) | Global state depends on the algorithm package; `GeneticAlgorithm` can never import `RouteGlobals`. |
| `Auth → RouteGlobals` | `Login` reads departments through `RouteGlobals.ResourcesPersistence` ([`Login.go#L44`](../Auth/Login.go#L44)) | Auth is not usable without the globals being initialised. |
| `RoutesV2 → RoutesV1` | v2 re-uses v1's parameter validators, `Obtain*` loaders and DTOs (`SubjectAssignmentInfo`) | "v1" and "v2" are not alternative API versions; they are two halves of one API. |

## 1.5 Design patterns in use

| Pattern | Where | How it is used |
|---|---|---|
| Repository / ports and adapters | [`StorageResources/Persistence.go`](../StorageResources/Persistence.go), [`StorageSchedule/Persistence.go`](../StorageSchedule/Persistence.go) | `Persistence{ReaderService, WriterService}` and `Persistence{LoadService, SaveService}` hold unexported interfaces; `main.go` plugs in JSON or MongoDB implementations. |
| Global singletons | [`RouteGlobals/`](../RouteGlobals) | Persistence handles, cache, queue, results and flags are package variables shared by handlers and the worker. |
| Cache-aside | `Obtain*` in [`RoutesV1/ObtainUniversitySchedule.go`](../Routes/RoutesV1/ObtainUniversitySchedule.go) | Look in the per-semester cache; on a miss, load from persistence (or build an empty schedule) and most callers then store it in the cache. |
| Producer / single consumer | [`RoutesV1/SchedulePost.go`](../Routes/RoutesV1/SchedulePost.go) | HTTP requests enqueue `(department, semester)`; one worker goroutine drains the queue. |
| Visitor / internal iterator | [`GeneticAlgorithm/IndividualIterator.go`](../GeneticAlgorithm/IndividualIterator.go) | `IterateSectionsWeekSchedule` walks curricula → active year levels → semester → sections and calls callbacks with the running schedule index. Almost every schedule-aware function is written as a callback. |
| Value semantics for cheap deep copies | [`Schedule/`](../Schedule) | `WeekTimeTable` is a fixed-size array, so `copy(dst, src)` on a `UniTimeTables` slice duplicates every slot. The GA relies on this to clone individuals. |
| Bitsets and packed counters | [`InstructorTimeSlotMap.go`](../Resources/Instructors/InstructorTimeSlotMap.go), [`Rooms.go`](../Resources/Rooms/Rooms.go) | 144 availability bits in 3 `uint64`; two 4-bit occupancy counters per byte. |
| Generate-and-repair (feasibility-preserving GA) | [`GeneticAlgorithm/`](../GeneticAlgorithm) | Every operator only makes moves that keep the schedule clash-free; anything left unassigned is re-filled by the constructive encoder. |

## 1.6 Runtime view: goroutines and shared state

```mermaid
flowchart LR
    subgraph proc["Backend process"]
        MAIN["main goroutine<br/>router.Run, accept loop"]
        REQ["one goroutine per HTTP request<br/>(net/http)"]
        WRK["generation worker goroutine<br/>run_schedule_generation_worker<br/>(0 or 1 at a time)"]

        subgraph state["Shared state (RouteGlobals + package vars)"]
            C["schedule_cache<br/>[3]UniTimeTables + RWMutex"]
            Q["departments_schedule_generation_queue<br/>+ rw_queue_mutex"]
            R["department_id_to_sched_gen_last_result<br/>+ rw_map_mutex"]
            F["IsGeneratingSchedule (atomic.Bool)"]
            RX["ReindexUniSchedMutex"]
            RG["request_gen_sched_mutex"]
            SM["storage mutexes<br/>(per JSON file, .sched, Mongo create)"]
        end
    end

    MAIN --> REQ
    REQ -- "enqueue, maybe start" --> Q
    REQ -- "go run_schedule_generation_worker()" --> WRK
    REQ <--> C
    REQ <--> R
    REQ -. "check" .-> F
    REQ -- "structural edits" --> RX
    WRK -- "pop" --> Q
    WRK -- "holds while encoding" --> RX
    WRK -- "status + fitness" --> R
    WRK -- "best of each generation" --> C
    WRK -- "clears when queue empty" --> F
    REQ --> SM
    WRK --> SM
```

There is no background work other than the generation worker. There are no timers, no schedulers, and no connection pools beyond what the MongoDB driver manages.

## 1.7 Start-up sequence

### Package initialisation (before `main`)

| Variable | File | Initial value |
|---|---|---|
| `Auth.SessionStore` | [`Auth/Session.go#L10`](../Auth/Session.go#L10) | `cookie.NewStore([]byte(os.Getenv("SESSION_SECRET")))`. The secret is read **once, at package init**. One key means the cookie is HMAC-signed, not encrypted (see [chapter 5](05-findings-and-risks.md)). |
| Gin mode | gin's own `init` | Read from `GIN_MODE` (`debug` by default). |
| Storage mutexes | [`StorageResources/Persistence.go#L12-L16`](../StorageResources/Persistence.go#L12-L16), [`StorageSchedule/Persistence.go#L9`](../StorageSchedule/Persistence.go#L9) | Zero-value `sync.Mutex`. |
| `RouteGlobals` flags and maps | [`RouteGlobals/Schedules.go#L15-L26`](../RouteGlobals/Schedules.go#L15-L26) | `IsGeneratingSchedule = false`, cache pointer `nil`, results map `nil` (lazily created). |

### `main()` step by step

| Step | Code | What happens |
|---|---|---|
| 1 | [`main.go#L23`](../main.go#L23) | Prints `Starting backend service`. |
| 2 | [`main.go#L25-L71`](../main.go#L25-L71) | **Persistence selection.** `USE_DATABASE=MongoDB` → `NewMongodbClient()` connects with `MONGODB_CONNECTION_STRING` (and logs it), the client is shared by four adapters (`MongodbReader/Writer` for resources and for schedules), and `defer CloseMongodbClient`. Otherwise the stateless `JsonReader/JsonWriter` pairs are used. The chosen adapters are stored in `RouteGlobals.ResourcesPersistence` and `RouteGlobals.SchedulePersistence`. |
| 3 | [`main.go#L77`](../main.go#L77) | `InitializeCachedUniversitySchedule()` allocates the cache struct with three empty semester slots. Without this every `Get/SetCachedUniversitySchedule` call fails or panics. |
| 4 | [`main.go#L78`](../main.go#L78) | `InitDeptSchedGenQueue()` creates the empty queue slice. |
| 5 | [`main.go#L85-L87`](../main.go#L85-L87) | **Mode sanity check**: `GIN_MODE=release` together with `DEV_MODE=local_release` panics. |
| 6 | [`main.go#L89-L106`](../main.go#L89-L106) | **Cookie options**: debug → 20 min, not `Secure`, `SameSite=None`; release → 12 h, `Secure`, `SameSite=Strict`; local release → 1 h, not `Secure`, `SameSite=Lax`. Always `HttpOnly`. |
| 7 | [`main.go#L110-L116`](../main.go#L110-L116) | `gin.Default()` (Logger + Recovery), `MaxMultipartMemory = 5 MiB` (no route uses multipart), `static.Serve("/", ./dist)` then `sessions.Sessions("session_id", store)`. |
| 8 | [`main.go#L118-L127`](../main.go#L118-L127) | **CORS** only when neither release mode is set: origins `localhost:5173`, `127.0.0.1:5173`, `192.168.0.*:5173`, `192.168.1.*:5173`, credentials allowed. |
| 9 | [`main.go#L133-L215`](../main.go#L133-L215) | **Route registration** for `/v1`, `/v2` and the three root auth routes (see [1.10](#110-route-registry)). |
| 10 | [`main.go#L209-L228`](../main.go#L209-L228) | Dev-only routes when `GIN_MODE != release`: `GET /v1/generate_schedule`, `GET /cpu`, `GET /die` (calls `os.Exit(0)`). |
| 11 | [`main.go#L230-L235`](../main.go#L230-L235) | `GET /using_database_persistence` answers `m` or `j`. |
| 12 | [`main.go#L239-L240`](../main.go#L239-L240) | `DisplayOutboundIP` dials UDP `8.8.8.8:80` (no packet is sent) to learn the LAN address and prints it; `router.Run(":" + PORT)` blocks forever. With `PORT` unset the address is `":"`, which Go treats as "pick any free port". |

```mermaid
flowchart TD
    A([Process start]) --> B["package init:<br/>SessionStore from SESSION_SECRET,<br/>gin mode from GIN_MODE"]
    B --> C{"USE_DATABASE == MongoDB?"}
    C -- yes --> D["NewMongodbClient()<br/>connect, log URI"]
    D --> E["Mongo adapters for resources and schedules<br/>(one shared client)"]
    C -- no --> F["JsonReader / JsonWriter adapters"]
    E --> G["RouteGlobals.ResourcesPersistence<br/>RouteGlobals.SchedulePersistence"]
    F --> G
    G --> H["InitializeCachedUniversitySchedule()<br/>InitDeptSchedGenQueue()"]
    H --> I{"GIN_MODE=release AND<br/>DEV_MODE=local_release?"}
    I -- yes --> X([panic])
    I -- no --> J["Cookie options by mode"]
    J --> K["gin.Default + static ./dist + sessions"]
    K --> L{"any release mode?"}
    L -- no --> M["add CORS for :5173 origins"]
    L -- yes --> N["no CORS"]
    M --> O["register /v1, /v2, auth routes"]
    N --> O
    O --> P{"GIN_MODE != release?"}
    P -- yes --> Q["add GET generate_schedule, /cpu, /die"]
    P -- no --> R["skip dev routes"]
    Q --> S["/using_database_persistence"]
    R --> S
    S --> T["print LAN IP, router.Run(:PORT)"]
    T --> U([serving requests])
```

```mermaid
sequenceDiagram
    autonumber
    participant OS as Process
    participant Main as main()
    participant SR as StorageResources
    participant RG as RouteGlobals
    participant Auth as Auth.SessionStore
    participant Gin as gin.Engine
    OS->>Auth: package init reads SESSION_SECRET
    OS->>Main: call main
    alt USE_DATABASE = MongoDB
        Main->>SR: NewMongodbClient()
        SR-->>Main: *mongo.Client
        Main->>RG: set Mongo reader, writer, loader, saver
    else default
        Main->>RG: set Json reader, writer, loader, saver
    end
    Main->>RG: InitializeCachedUniversitySchedule()
    Main->>RG: InitDeptSchedGenQueue()
    Main->>Auth: Options(MaxAge, Secure, HttpOnly, SameSite)
    Main->>Gin: gin.Default(), Use(static), Use(sessions), maybe Use(cors)
    Main->>Gin: GET/POST/PATCH/DELETE route registration
    Main->>Gin: Run(":" + PORT)
    Note over Gin: blocks, one goroutine per request
```

Nothing is loaded eagerly: no data is read at start-up and the schedule cache starts empty. The first request that needs a semester schedule loads it (cache-aside).

### Where the data folder is found

JSON mode never uses a configured path. `Utils.FindProjectRoot()` ([`Utils/find-go-project-root.go`](../Utils/find-go-project-root.go)) walks up from the **current working directory** until it finds a `go.mod`, and the storage code appends `TuneTableTemporaryData/<file>`. The `./dist` folder for static files, by contrast, is resolved relative to the working directory itself. This is why the backend must be started from inside the `TuneTableBackend` folder, and why the tests can run from sub-packages.

## 1.8 Configuration and run modes

| Variable | Read at | Effect |
|---|---|---|
| `PORT` | `main.go#L239-L240` | Listen port. No default (unset → random free port). |
| `GIN_MODE` | gin init, `main.go` | `release`: secure 12 h cookies, `SameSite=Strict`, no CORS, no dev routes, gin release logging. |
| `DEV_MODE` | `main.go` | `local_release`: 1 h cookies, `SameSite=Lax`, no CORS, **dev routes still on** (see API.md warning). Panics together with `GIN_MODE=release`. |
| `AUTH` | every `IsAuthSuccess` / `IsDepartmentAllowed` call | Only the exact value `enable` turns checks on; read on every request, so it cannot be cached per process. |
| `SESSION_SECRET` | package init of `Auth` | Session HMAC key. Empty → session save fails, so login returns `500` when `AUTH=enable`. |
| `MASTER_KEY` | every login | If 32+ characters, it is the **only** accepted password (constant-time compare). |
| `USE_DATABASE` | `main.go` | `MongoDB` selects the Mongo adapters. |
| `MONGODB_CONNECTION_STRING` | `NewMongodbClient` | Mongo URI (printed to the log). |
| `LOG_MODE` | GA code | `verbose` prints per-individual fitness and per-operator mutation statistics. |

```mermaid
flowchart TD
    S([env]) --> A{"GIN_MODE == release?"}
    A -- yes --> B{"DEV_MODE == local_release?"}
    B -- yes --> P([panic at start-up])
    B -- no --> R["Release:<br/>cookie 12 h, Secure, Strict<br/>no CORS, no dev routes"]
    A -- no --> C{"DEV_MODE == local_release?"}
    C -- yes --> LR["Local release (LAN):<br/>cookie 1 h, not Secure, Lax<br/>no CORS, dev routes ON"]
    C -- no --> D["Development:<br/>cookie 20 min, not Secure, SameSite=None<br/>CORS for :5173, dev routes ON"]
    R --> AU{"AUTH == enable?"}
    LR --> AU
    D --> AU
    AU -- yes --> AY["writes need a session;<br/>department ownership enforced"]
    AU -- no --> AN["no checks at all"]
```

> [!NOTE]
> In development mode the cookie is `SameSite=None` without `Secure`. Current browsers reject such cookies, so
> `AUTH=enable` together with the Vite dev server is unlikely to keep a session. The documented development setup uses `AUTH=off`.

## 1.9 Request pipeline

```mermaid
sequenceDiagram
    autonumber
    participant B as Browser
    participant L as gin Logger
    participant RC as gin Recovery
    participant ST as static ./dist
    participant SE as sessions
    participant CO as CORS (dev)
    participant H as Handler
    B->>L: HTTP request
    L->>RC: next
    RC->>ST: next
    alt path is a file in ./dist
        ST-->>B: file, chain aborted
    else API path
        ST->>SE: next
        SE->>CO: load session from cookie session_id
        alt preflight OPTIONS
            CO-->>B: 204 with CORS headers
        else
            CO->>H: next
            H->>H: Auth.IsAuthSuccess / IsDepartmentAllowed (if the route calls them)
            H->>H: parse query + JSON body, run logic
            H-->>B: JSON, binary, or plain text
        end
    end
    Note over RC: a panic inside a handler becomes HTTP 500 with an empty body
```

Authentication is not middleware. Each write handler calls `Auth.IsAuthSuccess(ctx)` and, where ownership matters, `Auth.IsDepartmentAllowed(ctx, departmentID)` ([`Auth/Authenticate.go`](../Auth/Authenticate.go)). Both return `true` immediately unless `AUTH=enable`.

## 1.10 Route registry

Legend: **Login** = `IsAuthSuccess`; **Dept** = `IsDepartmentAllowed` and which department ID it checks; **Gen** = refuses with `403` while `IsGeneratingSchedule` is true; **Lock** = holds `ReindexUniSchedMutex`.

### Root and utility

| Method | Path | Handler | Login | Dept | Gen | Lock |
|---|---|---|---|---|---|---|
| POST | `/auth_gasss_login` | `Auth.Login` | | | | |
| DELETE | `/auth_gasss_logout` | `Auth.LogOut` | needs a session | | | |
| GET | `/who` | `Auth.Who` | | | | |
| GET | `/using_database_persistence` | inline | | | | |
| GET | `/cpu`, `/die` (non-release) | inline | | | | |

### Departments

| Method | Path | Handler | Login | Dept | Gen | Lock |
|---|---|---|---|---|---|---|
| GET | `/v1/all_departments` | `GetAllDepartments` | | | | |
| GET | `/v1/departments` | `GetDepartmentsPaginated` | | | | |
| GET | `/v1/department_data` | `GetCurriculumsDataInDepartment` | | | | |
| POST | `/v1/department_add` | `PostDepartment` | yes | | | |
| PATCH | `/v1/department_update` | `PatchDepartment` | yes | body `DepartmentID` | | |
| DELETE | `/v1/department_remove` | `DeleteDepartment` | yes | query `department_id` (not 0) | yes | yes |

### Rooms, instructors, subjects

| Method | Path | Handler | Login | Dept | Gen | Lock |
|---|---|---|---|---|---|---|
| GET | `/v1/rooms` | `GetDepartmentRooms` | | | | |
| GET | `/v1/room_allocation` | `GetRoomSubjectAssignment` | | | | |
| POST | `/v1/room_add` | `PostRoom` | yes | body `DepartmentID` | | |
| PATCH | `/v1/room_update` | `PatchRoom` | yes | **stored** room's department | only if department changes | only if department changes |
| DELETE | `/v1/room_remove` | `DeleteRoom` | yes | stored room's department | yes | yes |
| GET | `/v2/instructors` | `RoutesV2.GetDepartmentInstructors` | | | | |
| GET | `/v2/instructor_basic` | `RoutesV2.GetInstructorBasic` | | | | |
| GET | `/v2/instructor_resources` | `RoutesV2.GetInstructorResource` | | | | |
| POST | `/v1/instructor_add` | `PostInstructor` | yes | body `DepartmentID` | | |
| PATCH | `/v1/instructor_update` | `PatchInstructor` | yes | **stored** instructor's department | only if department changes | only if department changes |
| DELETE | `/v1/instructor_remove` | `DeleteInstructor` | yes | stored instructor's department | yes | yes |
| GET | `/v1/subjects` | `GetSubjects` | | | | |
| POST | `/v1/subject_add` | `PostSubject` | yes | | | |
| PATCH | `/v1/subject_update` | `PatchSubject` | yes | | | |
| DELETE | `/v1/subject_remove` | `DeleteSubject` | yes | | yes | yes |

### Curricula

| Method | Path | Handler | Login | Dept | Gen | Lock |
|---|---|---|---|---|---|---|
| GET | `/v1/curriculum_list` | `GetDepartmentCurriculumList` | | | | |
| GET | `/v1/curriculum_load` | `GetCurriculum` | | | | |
| POST | `/v1/curriculum_add` | `PostCurriculum` | yes | body `DepartmentID` | yes | yes |
| PATCH | `/v1/curriculum_update` | `PatchCurriculum` | yes | stored curriculum's department (skipped if the ID is unknown) | yes | yes |
| DELETE | `/v1/curriculum_remove` | `DeleteCurriculum` | yes | stored curriculum's department | yes | yes |

### Schedules

| Method | Path | Handler | Login | Dept | Gen | Lock |
|---|---|---|---|---|---|---|
| GET | `/v1/const` | `GetConst` | | | | |
| GET | `/v1/gen_status` | `GetGenStatus` | | | | |
| GET | `/v1/dept_gen_result` | `GetDeptartmentGenerationResult` | | | | |
| GET | `/v2/estimate_resources` | `RoutesV2.GetEstimates` | | | | |
| POST | `/v1/generate_schedule` (and GET in non-release) | `RequestGenerateSchedule` | yes | query `department_id` | | `request_gen_sched_mutex` |
| GET | `/v1/university_schedule` | `GetUniversitySchedule` | | | | |
| POST | `/v1/university_schedule` | `PostUniversitySchedule` (comparison test) | yes | | | |
| GET | `/v1/class_schedule` | `GetClassSchedule` | | | | |
| GET | `/v2/class_json_schedule` | `RoutesV2.GetJsonClassSchedule` | | | | |
| GET | `/v2/validate_schedules` | `RoutesV2.GetValidateSchedules` | | | | |
| POST | `/v2/available_subject_moves` | `RoutesV2.GetSubjectAvailableTimeSlotMoves` | | | yes | |
| POST | `/v2/subject_move` | `RoutesV2.PostSubjectTimeSlotMove` | yes | query `department_id` | yes | yes |
| DELETE | `/v2/clear_class_schedule` | `RoutesV2.DeleteClearClassSchedule` | yes | query `department_id` | yes | yes |
| DELETE | `/v1/clear_department_schedules` | `DeleteClearDepartmentSchedule` | yes | query `department_id` | yes | yes |
| GET | `/v1/delete_all_generated_university_schedules_for_all_semester_a_complete_reset` | `DeleteAllUniversitySchedules` | yes | | yes | yes |
| POST | `/v2/add_schedule_preference` | `RoutesV2.PostWeekTimeTableSurvery` | yes | | | |

No `GET` route calls `IsAuthSuccess`, so with `AUTH=enable` reads are still open to anyone who can reach the server.
`RoutesV1.GetJsonClassSchedule` (`ScheduleGet.go#L35`) is defined but not registered; `/v2/class_json_schedule` replaced it.

## 1.11 Concurrency and locking model

| Primitive | Declared in | Guards | Taken by |
|---|---|---|---|
| `IsGeneratingSchedule atomic.Bool` | [`RouteGlobals/Schedules.go#L15`](../RouteGlobals/Schedules.go#L15) | "a worker is running" | Set by `RequestGenerateSchedule`, cleared by the worker; read by write routes to fail fast with `403`, and by `/v1/gen_status`. |
| `request_gen_sched_mutex` | [`RoutesV1/SchedulePost.go#L27`](../Routes/RoutesV1/SchedulePost.go#L27) | enqueue + start vs "queue empty, stop" | `RequestGenerateSchedule`, `run_schedule_generation_worker`. Prevents a request from being queued just as the worker exits. |
| `ReindexUniSchedMutex` | [`RouteGlobals/Schedules.go#L17`](../RouteGlobals/Schedules.go#L17) | the content and length of stored semester schedules | Held for the **whole** `encode_schedule` run, and by every route that re-indexes or edits schedules. |
| `scheduleCache.rw_mutex` | [`RouteGlobals/Schedules.go#L21-L24`](../RouteGlobals/Schedules.go#L21-L24) | the three cached slice headers | `Get/SetCachedUniversitySchedule`. It does **not** protect the slots inside a cached slice. |
| `rw_queue_mutex` | [`GenerateScheduleTaskQueue.go#L90`](../RouteGlobals/GenerateScheduleTaskQueue.go#L90) | the queue slice | push, pop, is-empty |
| `rw_map_mutex` | [`GenerateScheduleTaskQueue.go#L32`](../RouteGlobals/GenerateScheduleTaskQueue.go#L32) | generation results map | set and get result |
| `SubjectMutex`, `CurriculumsMutex`, `DepartmentMutex`, `InstructorMutex`, `RoomMutex` | [`StorageResources/Persistence.go#L12-L16`](../StorageResources/Persistence.go#L12-L16) | read-modify-write of one JSON file | JSON adapter only |
| `UniSchedPersistenceMutex` | [`StorageSchedule/Persistence.go#L9`](../StorageSchedule/Persistence.go#L9) | `.sched` file read/write/delete | JSON schedule adapter only |
| `MongodbWriter.mutex` | [`StorageResources/MongodbWriter.go`](../StorageResources/MongodbWriter.go) | "find max ID, insert max+1" | Mongo `Create*` only |

Lock order is always `ReindexUniSchedMutex` → cache lock → storage lock. The worker releases `request_gen_sched_mutex` before it takes `ReindexUniSchedMutex`, so the two are never held together and there is no deadlock cycle.

The fail-fast `IsGeneratingSchedule` check is advisory: a write route that passes the check just before a generation starts still owns `ReindexUniSchedMutex`, so the worker waits for it. The flag only stops new edits from piling up behind a running generation.

What is **not** synchronised:

- The contents of cached schedules. Handlers receive the cached slice by reference and some edit it in place (`subject_move`, both clear routes) while `GET` handlers read it without a lock.
- JSON `UpdateSubject` rewrites `curriculums.json` while holding only `SubjectMutex`.
- MongoDB ID allocation is safe within one process only; there is no unique index, so two backend instances on one database could create duplicate IDs.
- The cache never expires. Two backend instances sharing one MongoDB database would each serve their own stale copy.

## 1.12 Error-handling and logging conventions

| Situation | Behaviour |
|---|---|
| Bad query parameter | `400` with a plain-text message from the `IsValid*` helpers ([`ParameterValidation.go`](../Routes/RoutesV1/ParameterValidation.go)). The handler returns immediately. |
| Storage error | Usually `500` plain text; some writes report storage failures as `400`. |
| Panic inside a request handler | gin `Recovery` logs the stack trace and answers `500` with an empty body. The process survives. |
| Panic inside the generation worker | Recovered by `encode_schedule_recovering`: the stack trace is logged, the request being processed (or, if none was taken yet, every queued request) gets `internal server error`, and the worker keeps running. Before the V1/V2 fixes it ended the process (see chapter 5). |
| Read failure at the start of `encode_schedule` | `log.Fatal` → the process exits ([`SchedulePost.go#L197`](../Routes/RoutesV1/SchedulePost.go#L197), `#L228`, `#L259`). |
| Generation outcome | Never returned to the original request; stored as a `SchedGenResult` that clients poll. |

Logging uses the standard `log` and `fmt` packages with free-form, bracketed tags such as `encode_schedule: [retrying]`. There are no log levels apart from `LOG_MODE=verbose`. Several handlers print request bodies with `Utils.PrettyPrint`, including login forms (see chapter 5).
