# Ubuntu / Linux Setup

These steps were written for Ubuntu but work on most Linux distributions and on macOS.

---

## Requirements

| Tool | Version | Check with |
|---|---|---|
| [Go](https://go.dev/dl/) | 1.24.0 or newer | `go version` |
| [Node.js](https://nodejs.org/) (includes npm) | 22.11.0 or newer | `node --version` |
| Git | any recent | `git --version` |
| GNU Make | 4.3 or newer (only for the release build and tests) | `make --version` |

---

## 1. Get the code (both setups need this)

All three repositories must sit **side by side** in one folder:

```bash
mkdir scheduling-system
cd scheduling-system

git clone https://github.com/mrdcvlsc/TuneTableBackend.git
git clone https://github.com/mrdcvlsc/TuneTableFrontend.git
git clone https://github.com/mrdcvlsc/TuneTableTemporaryData.git

(cd TuneTableFrontend && npm install)
```

You should now have:

```
scheduling-system/
├── TuneTableBackend/
├── TuneTableFrontend/
└── TuneTableTemporaryData/
```

---

## 2. Choose a data set

The backend reads and writes its data in `TuneTableBackend/TuneTableTemporaryData/`.
This folder is not in git. Create it with **one** of the options below.

**Option A: sample data** (recommended for trying the system out; it has real departments, rooms, instructors and curricula):

```bash
mkdir -p TuneTableBackend/TuneTableTemporaryData
cp TuneTableTemporaryData/*.json TuneTableBackend/TuneTableTemporaryData/
```

**Option B: empty data** (for a real deployment; it has only the `GEN` and `DEFAULT` departments):

```bash
cp -r TuneTableBackend/scheduling-system-temporary-data-empty TuneTableBackend/TuneTableTemporaryData
```

> [!NOTE]
> Everything you change in the app (rooms, instructors, generated schedules) is saved into this folder.
> To start over, delete it and repeat this step.

---

## 3a. Local development setup (no login, hot reload)

Use this if you want to **work on the code**. The frontend runs on Vite's dev server and talks to the backend on port 3000.

**One-time:** open `TuneTableFrontend/src/js/basics.js` and make sure `base_url` points to your own machine:

```js
const base_url = 'http://localhost:3000'
```

If it still points to an address like `http://192.168.1.20:3000`, the pages will load but every list will be empty.

**Backend terminal:**

```bash
cd scheduling-system/TuneTableBackend
go build -o app

export PORT=3000
export GIN_MODE=debug
export DEV_MODE=
export AUTH=off

./app
```

**Frontend terminal:**

```bash
cd scheduling-system/TuneTableFrontend
npm run dev
```

Open **http://localhost:5173**.

> [!WARNING]
> The backend only accepts browser requests from port **5173**.
> If Vite says it started on 5174 or another port, something else is using 5173. Stop it and run `npm run dev` again.

---

## 3b. Local release setup (single server, login enabled, usable over your LAN)

Use this if you want to **use the system**: one `app` process serves both the website and the API,
and other computers on the same network can open it in their browsers.

```bash
cd scheduling-system/TuneTableBackend

# build the backend
go build -tags netgo -ldflags '-s -w' -o app

# build the frontend in production mode and copy it to ./dist
# (this temporarily sets DEV = false in ../TuneTableFrontend/src/js/basics.js and restores it afterwards)
make frontend_local_release

export GIN_MODE=debug
export DEV_MODE=local_release
export AUTH=enable
export PORT=3000

# Use your OWN random values of at least 32 characters; `openssl rand -hex 16` prints one.
# Generate them once and save them somewhere safe: if SESSION_SECRET changes
# between restarts, everyone is logged out.
export SESSION_SECRET=paste-your-first-32-character-value-here
export MASTER_KEY=paste-your-second-32-character-value-here

./app
```

**First-time account setup:**

1. The terminal prints a line like `Running on 192.168.1.37:3000`. Open that address in a browser.
2. Log in with **Department ID** `1`, **Code** `DEFAULT`, and your `MASTER_KEY` as the password.
   The master key works as the password for *any* existing department. If you chose the sample data (option A),
   there is no `DEFAULT` department; log in to one of its departments (e.g. ID `1`, code `DIT`) instead.
3. Create your real department and **write down its ID, code and password**.
4. If you used the empty data set, delete the `DEFAULT` department. A department can only delete itself, so do this while logged in as `DEFAULT`.
5. Stop the app with <kbd>Ctrl</kbd>+<kbd>C</kbd>, clear the master key, and start the app again:

   ```bash
   export MASTER_KEY=
   ./app
   ```

6. Log in with your new department's own password from now on. Logged-in departments can create more departments.

Other devices on the same network can now open the same address. They don't need anything installed.

> [!TIP]
> If other devices can't connect, check your firewall, e.g. `sudo ufw allow 3000/tcp`.

---

## Optional: use MongoDB instead of the JSON files

Set these before running `./app`. See the [backend README](readme.md#using-mongodb) for what the database must contain.

```bash
export USE_DATABASE=MongoDB
export MONGODB_CONNECTION_STRING="mongodb+srv://user:password@cluster.example.net/"
./app
```

---

## Troubleshooting

See [Troubleshooting](readme.md#troubleshooting) in the backend README.
