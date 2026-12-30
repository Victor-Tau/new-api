# New API Electron Desktop App

This directory contains the Electron wrapper for New API, providing a native desktop application with system tray support for Windows, macOS, and Linux.

## Development builds

For a local build, run `bash build.sh` from this directory with Bun, Go, Node.js, and npm installed. The [build script](./build.sh) builds the web console, embeds it in the gateway, and packages the app for the host platform. See the [development guide](../docs/deployment/local-development.md) for gateway and web checks.

### Windows artifacts on GitHub Actions

After an authorized push, open GitHub Actions. In **Actions → Build Electron App → Run workflow**, select the pushed branch. Confirm the run uses the expected commit, then download the `windows-build` artifact and extract the installer.

The [Electron workflow](../.github/workflows/electron-build.yml) embeds the frontend in the Go binary and produces Windows development artifacts only. The [packaging configuration](./package.json) copies `../new-api.exe` to `bin/new-api.exe` on Windows. The macOS and Linux targets expect `../new-api`.

## Configuration

### Port
Default port is 3000. To change, edit `main.js`:
```javascript
const PORT = 3000; // Change to desired port
```

### PostgreSQL

Before starting the packaged application, create a PostgreSQL database and grant the gateway account permission to create and migrate tables. Set `SQL_DSN` in the environment inherited by the app or in `.env` inside Electron's `userData` directory. If the environment lacks `SQL_DSN` and the file is missing, Electron shows the expected file path. If the file exists, the gateway validates the database configuration at startup.

```dotenv
SQL_DSN=postgresql://user:password@127.0.0.1:5432/new-api
# LOG_SQL_DSN=postgresql://user:password@127.0.0.1:5432/new-api-log
```

Replace the example credentials and restrict access to the file. Both addresses must start with `postgres://` or `postgresql://`. Leave `LOG_SQL_DSN` unset to share the main database, or create a separate PostgreSQL database before configuring it. Environment variables take precedence over the file. Restart the application after changes.

The packaged gateway runs in `userData`, where it reads `.env` and writes logs. Back up PostgreSQL separately. Older installations using a different database require a [data migration](../docs/deployment/deployment.md#从旧版迁移) before upgrading.

In development mode, supply the same database settings to the separately started gateway on port 3000. Electron waits for that gateway and the frontend on port 5173.
