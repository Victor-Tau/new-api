# New API Electron Desktop App

The Electron wrapper supports development packaging for Windows, macOS, and Linux. **It cannot start the four services required by New API 1.0.0.** Use the [deployment guide](../docs/deployment/deployment.md#四服务-docker-安装) to install the server and customer frontends separately.

## Development builds

For a local build, run `bash build.sh` from this directory with Bun, Go, Node.js, and npm installed. The [build script](./build.sh) embeds the management console in the Go executable and packages the app for the host platform. See the [development guide](../docs/deployment/local-development.md) for service and web checks.

### Windows artifacts on GitHub Actions

After an authorized push, open GitHub Actions. In **Actions → Build Electron App → Run workflow**, select the pushed branch. Confirm the run uses the expected commit, then download the `windows-build` artifact and extract the installer.

The [Electron workflow](../.github/workflows/electron-build.yml) embeds the frontend in the Go binary and produces Windows development artifacts only. The [packaging configuration](./package.json) copies `../new-api.exe` to `bin/new-api.exe` on Windows. The macOS and Linux targets expect `../new-api`.

## Runtime limits

The [packaged launcher](./main.js) starts one executable without a service argument and waits on port 3000. The [Go entry point](../main.go) requires a service argument or `NEW_API_SERVICE`. Selecting a role starts only that service. Electron does not initialize the databases, provision service certificates, or deploy the customer frontends.

The launcher's `SQL_DSN` prompt belongs to the older single-server setup. **Keep production credentials and existing databases out of the desktop app.** New installations require [separate empty databases](../docs/deployment/deployment.md#业务域分库).

Development mode waits for local servers on ports 3000 and 5173. These checks cover only the two local endpoints.
