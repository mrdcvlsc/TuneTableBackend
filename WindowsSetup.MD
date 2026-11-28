# Windows 10/11 Setup

> [!IMPORTANT]
> Every command in this guide is for **Command Prompt (`cmd.exe`)**, not PowerShell.
> Windows Terminal opens PowerShell by default. In PowerShell, `set PORT=3000` silently does nothing,
> and `npm` may be blocked by the script execution policy.
> Open Command Prompt with <kbd>Win</kbd>+<kbd>R</kbd> → `cmd` → <kbd>Enter</kbd>,
> or see [Using PowerShell instead](#using-powershell-instead) at the end.

Lines starting with `REM` are comments; you can paste them along with the commands.

---

## Requirements

| Tool | Version | Check with |
|---|---|---|
| [Go](https://go.dev/dl/) | 1.24.0 or newer | `go version` |
| [Node.js](https://nodejs.org/) (includes npm) | 22.11.0 or newer | `node --version` |
| [Git](https://git-scm.com/download/win) | any recent | `git --version` |

---

## 1. Get the code (both setups need this)

All three repositories must sit **side by side** in one folder:

```bat
mkdir scheduling-system
cd scheduling-system

git clone https://github.com/mrdcvlsc/TuneTableBackend.git
git clone https://github.com/mrdcvlsc/TuneTableFrontend.git
git clone https://github.com/mrdcvlsc/TuneTableTemporaryData.git

cd TuneTableFrontend
npm install
cd ..
```

You should now have:

```
scheduling-system\
├── TuneTableBackend\
├── TuneTableFrontend\
└── TuneTableTemporaryData\
```

---

## 2. Choose a data set

The backend reads and writes its data in `TuneTableBackend\TuneTableTemporaryData\`.
This folder is not in git. Create it with **one** of the options below.

**Option A: sample data** (recommended for trying the system out; it has real departments, rooms, instructors and curricula):

```bat
mkdir TuneTableBackend\TuneTableTemporaryData
copy TuneTableTemporaryData\*.json TuneTableBackend\TuneTableTemporaryData\
```

**Option B: empty data** (for a real deployment; it has only the `GEN` and `DEFAULT` departments):

```bat
xcopy TuneTableBackend\scheduling-system-temporary-data-empty TuneTableBackend\TuneTableTemporaryData /E /I
```

> [!NOTE]
> Everything you change in the app (rooms, instructors, generated schedules) is saved into this folder.
> To start over, delete it and repeat this step.

---

## 3a. Local development setup (no login, hot reload)

Use this if you want to **work on the code**. The frontend runs on Vite's dev server and talks to the backend on port 3000.

**One-time:** open `TuneTableFrontend\src\js\basics.js` and make sure `base_url` points to your own machine:

```js
const base_url = 'http://localhost:3000'
```

If it still points to an address like `http://192.168.1.20:3000`, the pages will load but every list will be empty.

**Backend window** (Command Prompt #1):

```bat
cd scheduling-system\TuneTableBackend
go build -o app.exe

set PORT=3000
set GIN_MODE=debug
set DEV_MODE=
set AUTH=off

app.exe
```

**Frontend window** (Command Prompt #2):

```bat
cd scheduling-system\TuneTableFrontend
npm run dev
```

Open **http://localhost:5173**.

> [!WARNING]
> The backend only accepts browser requests from port **5173**.
> If Vite says it started on 5174 or another port, something else is using 5173. Close it and run `npm run dev` again.

---

## 3b. Local release setup (single server, login enabled, usable over your LAN)

Use this if you want to **use the system**: one `app.exe` serves both the website and the API,
and other computers on the same network can open it in their browsers.

**Build the frontend in production mode and copy it into the backend:**

```bat
cd scheduling-system\TuneTableFrontend

REM switch the frontend to production mode (same-origin API calls)
powershell -NoProfile -Command "(Get-Content src\js\basics.js) -replace 'const DEV = true','const DEV = false' | Set-Content src\js\basics.js"

npm run build

REM switch back to development mode so 'git status' stays clean
powershell -NoProfile -Command "(Get-Content src\js\basics.js) -replace 'const DEV = false','const DEV = true' | Set-Content src\js\basics.js"

REM replace any older build inside the backend folder
if exist ..\TuneTableBackend\dist rmdir /S /Q ..\TuneTableBackend\dist
xcopy dist ..\TuneTableBackend\dist /E /I /Y
```

**Build and start the backend:**

```bat
cd ..\TuneTableBackend
go build -tags netgo -ldflags "-s -w" -o app.exe

set GIN_MODE=debug
set DEV_MODE=local_release
set AUTH=enable
set PORT=3000

REM Use your OWN random values of at least 32 characters. Do not reuse these examples.
REM Keep SESSION_SECRET the same every time you start the app, or everyone gets logged out.
set SESSION_SECRET=replace-with-32-or-more-random-characters
set MASTER_KEY=replace-with-another-32-or-more-random-chars

app.exe
```

**First-time account setup:**

1. The terminal prints a line like `Running on 192.168.1.37:3000`. Open that address in a browser.
2. Log in with **Department ID** `1`, **Code** `DEFAULT`, and your `MASTER_KEY` as the password.
   The master key works as the password for *any* existing department. If you chose the sample data (option A),
   there is no `DEFAULT` department; log in to one of its departments (e.g. ID `1`, code `DIT`) instead.
3. Create your real department and **write down its ID, code and password**.
4. If you used the empty data set, delete the `DEFAULT` department. A department can only delete itself, so do this while logged in as `DEFAULT`.
5. Stop the app with <kbd>Ctrl</kbd>+<kbd>C</kbd>, clear the master key, and start the app again:

   ```bat
   set MASTER_KEY=
   app.exe
   ```

6. Log in with your new department's own password from now on. Logged-in departments can create more departments.

Other devices on the same network can now open the same address. They don't need anything installed.

> [!TIP]
> If other devices can't connect, allow `app.exe` through Windows Defender Firewall for **private** networks.

---

## Optional: use MongoDB instead of the JSON files

Set these before running `app.exe`. See the [backend README](readme.md#using-mongodb) for what the database must contain.

```bat
set USE_DATABASE=MongoDB
set MONGODB_CONNECTION_STRING=mongodb+srv://user:password@cluster.example.net/
app.exe
```

---

## Using PowerShell instead

If you prefer PowerShell, translate the commands like this:

| Command Prompt | PowerShell |
|---|---|
| `set PORT=3000` | `$env:PORT = '3000'` |
| `set DEV_MODE=` | `$env:DEV_MODE = ''` |
| `app.exe` | `.\app.exe` |
| `npm run dev` | `npm.cmd run dev` (avoids the execution-policy error) |
| `copy a\*.json b\` | `Copy-Item a\*.json b\` |
| `xcopy src dst /E /I` | `Copy-Item src dst -Recurse` |

---

## Troubleshooting

See [Troubleshooting](readme.md#troubleshooting) in the backend README.
