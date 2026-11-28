# TuneTable: Subject Scheduling System Using Genetic Algorithms

![build](https://github.com/mrdcvlsc/TuneTableBackend/actions/workflows/build.yml/badge.svg)
![tests](https://github.com/mrdcvlsc/TuneTableBackend/actions/workflows/tests.yml/badge.svg)
![bench](https://github.com/mrdcvlsc/TuneTableBackend/actions/workflows/bench.yml/badge.svg)

TuneTable builds weekly class timetables for a university. Each department enters its curricula, instructors and rooms,
and a **genetic algorithm** produces a timetable for every section, with no instructor, room or section clashes.
You can then adjust it by hand, view it per room or instructor, and print it.

**Start here.** This repository is the backend and the entry point for the whole system:

| Repository | What it is |
|---|---|
| **[TuneTableBackend](https://github.com/mrdcvlsc/TuneTableBackend)** (this one) | Go + [Gin](https://gin-gonic.com/) REST API, the genetic algorithm, storage (JSON files or MongoDB), and the web server for the built frontend |
| [TuneTableFrontend](https://github.com/mrdcvlsc/TuneTableFrontend) | React + MUI web interface, built with Vite |
| [TuneTableTemporaryData](https://github.com/mrdcvlsc/TuneTableTemporaryData) | Sample data (departments, instructors, rooms, curricula) and scripts that validate it |

---

## Contents

- [Quick start (development)](#quick-start-development)
- [Setup guides](#setup-guides)
- [How it works](#how-it-works)
- [HTTP API reference](API.md)
- [Environment variables](#environment-variables)
- [Deploying to the cloud](#deploying-to-the-cloud)
- [Using MongoDB](#using-mongodb)
- [Running the tests](#running-the-tests)
- [Troubleshooting](#troubleshooting)

---

## Quick start (development)

You need **Go 1.24+**, **Node.js 22.11+** and **Git**. These commands are for Linux and macOS.
**On Windows, follow the [Windows guide](WindowsSetup.MD) instead**; it has the same steps for Command Prompt and PowerShell.

```bash
# 1. clone all three repositories side by side
mkdir scheduling-system && cd scheduling-system
git clone https://github.com/mrdcvlsc/TuneTableBackend.git
git clone https://github.com/mrdcvlsc/TuneTableFrontend.git
git clone https://github.com/mrdcvlsc/TuneTableTemporaryData.git

# 2. give the backend the sample data
mkdir -p TuneTableBackend/TuneTableTemporaryData
cp TuneTableTemporaryData/*.json TuneTableBackend/TuneTableTemporaryData/

# 3. install frontend dependencies
cd TuneTableFrontend && npm install && cd ..
```

4. In `TuneTableFrontend/src/js/basics.js`, set `const base_url = 'http://localhost:3000'`.

5. Start the backend (terminal 1):

   ```bash
   cd TuneTableBackend
   go build -o app
   PORT=3000 GIN_MODE=debug AUTH=off ./app
   ```

6. Start the frontend (terminal 2):

   ```bash
   cd TuneTableFrontend
   npm run dev
   ```

7. Open **http://localhost:5173**. Go to **rooms** and choose a department; you should see its rooms listed.

---

## Setup guides

The full step-by-step guides cover both ways of running the system, plus first-time login setup:

- **[Windows 10/11](WindowsSetup.MD)**
- **[Ubuntu / Linux / macOS](UbuntuLinuxSetup.MD)**

| | Development setup | Local release setup |
|---|---|---|
| For | working on the code | actually using it, on one PC or over a LAN |
| Processes | backend (port 3000) + Vite dev server (port 5173) | one backend process serving everything |
| Login | off | on (department accounts) |
| Frontend | hot reload | built once into `TuneTableBackend/dist` |

---

## How it works

### Data model

- A **department** owns **curricula**, **instructors** and **rooms**. Department `0` (`GEN`, General) holds shared resources.
- A **curriculum** (e.g. BSIT) has year levels → semesters → subjects. Each semester of a year level sets how many **sections** (class groups) take it.
- A week has **6 days × 12 hours × 2 slots per hour = 144 half-hour time slots**
  ([`Resources/Const/SchedulingConstants.go`](Resources/Const/SchedulingConstants.go)).
- Each section has a `WeekTimeTable`, and each slot holds a subject, an instructor and a room ([`Schedule/`](Schedule)).

### Schedule generation

1. A department requests a schedule for a semester (`POST /v1/generate_schedule`). The request joins a queue that handles
   one department at a time ([`RouteGlobals/GenerateScheduleTaskQueue.go`](RouteGlobals/GenerateScheduleTaskQueue.go)).
   The frontend checks `/v1/gen_status` to show progress.
2. The algorithm ([`GeneticAlgorithm/`](GeneticAlgorithm)) creates a starting population. One member is the current
   university schedule, repaired if needed. The rest are random clash-free schedules for that department.
3. Each generation applies **crossover** and **random mutation**, then validates and repairs the results.
4. The **fitness function** ([`FitnessFunction.go`](GeneticAlgorithm/FitnessFunction.go)) scores each section's week.
   It rewards a lunch break between 11:00 and 13:00, 10 or fewer class hours a day, short Saturdays and at most 4 class days a week,
   and penalizes classes after 5 pm.
5. Only the requesting department's part of the university schedule is replaced. Other departments' schedules are kept.

After generation, users can move individual subjects (`/v2/available_subject_moves`, `/v2/subject_move`),
validate schedules (`/v2/validate_schedules`), and view or print them per section, room or instructor.
Every route is documented in **[API.md](API.md)**.

### Storage

| Mode | Selected by | Where data lives |
|---|---|---|
| JSON files (default) | `USE_DATABASE` unset | `TuneTableBackend/TuneTableTemporaryData/*.json`, with generated schedules in `univ-sem-1.sched`, `univ-sem-2.sched` and `univ-sem-3.sched` (mid-year), in the [binary format](API.md#binary-schedule-format) |
| MongoDB | `USE_DATABASE=MongoDB` | database `gass` (see [Using MongoDB](#using-mongodb)) |

> [!IMPORTANT]
> In JSON mode the backend finds `TuneTableTemporaryData` by walking **up** from the current directory until it finds `go.mod`.
> Always start the backend **from inside the `TuneTableBackend` folder**.

---

## Environment variables

| Variable | Required | Values | Effect |
|---|---|---|---|
| `PORT` | **yes** | e.g. `3000` | Port to listen on. There is no default. |
| `GIN_MODE` | no | `debug` / `release` | `release` turns on secure cookies (HTTPS only, `SameSite=Strict`, 12 h sessions), turns off CORS and the dev-only routes. |
| `DEV_MODE` | no | empty / `local_release` | `local_release` is for LAN use: plain-HTTP cookies (`SameSite=Lax`, 1 h sessions), no CORS. **Never combine with `GIN_MODE=release`**; the backend panics on startup. |
| `AUTH` | no | `enable` / anything else | `enable` requires department login. Any other value, or unset, turns login off. |
| `SESSION_SECRET` | when `AUTH=enable` | 32+ random characters | Signs session cookies. Changing it logs everyone out. |
| `MASTER_KEY` | first setup only | 32+ random characters | When set, it works as the password for **every** department. Values shorter than 32 characters are silently ignored. **Unset it after creating your department.** |
| `USE_DATABASE` | no | `MongoDB` | Use MongoDB instead of JSON files. |
| `MONGODB_CONNECTION_STRING` | with MongoDB | `mongodb+srv://…` | MongoDB connection string. Note: the backend prints it to the log on startup. |
| `LOG_MODE` | no | `verbose` | Extra logging from the genetic algorithm. |

When neither `GIN_MODE=release` nor `DEV_MODE=local_release` is set, the backend allows CORS requests only from
`http://localhost:5173`, `http://127.0.0.1:5173`, `http://192.168.0.*:5173` and `http://192.168.1.*:5173`.

> [!WARNING]
> `win-64-build/initial-setup.bat` contains a hard-coded `MASTER_KEY` and prints it on startup.
> If you use the prebuilt Windows release, **replace that key with your own** before letting anyone else on your network use it.

---

## Deploying to the cloud

The backend serves both the API and the built frontend, so you deploy **one** web service.

### 1. Build

```bash
# backend
cd TuneTableBackend
go build -tags netgo -ldflags '-s -w' -o app

# frontend: either build it yourself...
make frontend_local_release      # builds ../TuneTableFrontend in production mode into ./dist

# ...or download the latest prebuilt one from the TuneTableFrontend releases (needs the GitHub CLI)
make frontend
```

Deploy `app` together with the `dist/` folder next to it, and start the service with `./app` from that folder.

### 2. Configure

```bash
GIN_MODE=release
AUTH=enable
PORT=<the port your host gives you>
SESSION_SECRET=<32+ random characters>
MASTER_KEY=<32+ random characters>        # remove after first setup
USE_DATABASE=MongoDB
MONGODB_CONNECTION_STRING=<your connection string>
```

Things to know:

- **Use MongoDB.** Many hosts (containers, App Service, Render, etc.) erase the local disk on every restart or redeploy,
  which would delete JSON-file data and generated schedules.
- **Serve over HTTPS.** In release mode, session cookies are `Secure`, so login only works over HTTPS.
  Most hosts terminate HTTPS for you.
- **Same origin only.** Release mode has no CORS. The frontend must be served by this backend (the `dist/` folder),
  not from a separate domain.
- **First login** works the same as in the setup guides: log in with an existing department's ID and code plus `MASTER_KEY`,
  create your department, then remove `MASTER_KEY` and restart.

---

## Using MongoDB

The backend uses the database **`gass`** with the collections `departments`, `curriculums`, `subjects`, `instructors`,
`rooms` and `schedules`. Field names in MongoDB match the JSON files.

You can't log in to an empty database, because login needs an existing department. Seed the `departments` collection first,
for example with [`mongoimport`](https://www.mongodb.com/docs/database-tools/mongoimport/):

```bash
mongoimport --uri "$MONGODB_CONNECTION_STRING" --db gass --collection departments \
  --jsonArray --file scheduling-system-temporary-data-empty/departments.json
```

Then log in as department `1` / `DEFAULT` with your `MASTER_KEY`.

---

## Running the tests

The tests use real data and need **GNU Make**, **Python 3**, **`unzip`**, and the
[TuneTableTemporaryData](https://github.com/mrdcvlsc/TuneTableTemporaryData) repository cloned **next to** this one.
On Windows, run them from **Git Bash**.

```bash
make gh_test_local      # unit tests; recreates TuneTableTemporaryData before each package
make gh_i_test_local    # integration tests
make bench              # benchmarks
```

`make devr_local` rebuilds `TuneTableTemporaryData/` from the sibling data repository without running any tests.

---

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Pages load but every list or dropdown is empty | The frontend is calling the wrong backend address. Set `base_url` in `TuneTableFrontend/src/js/basics.js` to `http://localhost:3000`, and make sure the backend is running. |
| Browser console shows a **CORS** error | Vite is not on port 5173 (another program has it), or you opened the frontend from an address the backend doesn't allow. Free port 5173 and restart `npm run dev`. |
| Backend errors about reading `departments.json` or other JSON files | `TuneTableBackend/TuneTableTemporaryData/` is missing, or you started the backend from another folder. See step 2 of the setup guides. |
| `set PORT=3000` seems to have no effect on Windows | You're in PowerShell. Use Command Prompt, or `$env:PORT = '3000'`. |
| `npm : File ... npm.ps1 cannot be loaded because running scripts is disabled` | PowerShell's execution policy. Use Command Prompt, or run `npm.cmd` instead of `npm`. |
| Backend panics with `those two modes are not allowed to be together` | `GIN_MODE=release` and `DEV_MODE=local_release` are both set. Pick one. |
| Login fails with the master key | `MASTER_KEY` is shorter than 32 characters, or the department ID and code don't match an existing department. |
| Everyone was logged out after a restart | `SESSION_SECRET` changed. Keep it the same between restarts. |
| Other devices on the LAN can't connect | Allow the app (or port 3000) through the firewall, and use the IP the backend prints at startup, not `localhost`. |

---

## Contributing

See [standard.md](standard.md) for naming conventions. [project_uml.puml](project_uml.puml) is a UML diagram of the packages,
generated with [goplantuml](https://github.com/jfeliu007/goplantuml); see the `project_uml.puml` target in the [makefile](makefile).
