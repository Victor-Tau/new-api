# New API Electron Desktop App

This directory contains the Electron wrapper for New API, providing a native desktop application with system tray support for Windows, macOS, and Linux.

## Remote builds

Push the source branch to GitHub. In **Actions → Build Electron App → Run workflow**, select the pushed branch. Confirm the run uses the expected commit, then download the `windows-build` artifact and extract the installer.

The [Electron workflow](../.github/workflows/electron-build.yml) builds the frontend and embeds it in the Go binary (`new-api`, or `new-api.exe` on Windows) before packaging the app. The current workflow builds Windows development artifacts only. A binary for another platform, such as `new-api-macos`, requires a corresponding GitHub-hosted build job.

All compilation and packaging must run in GitHub Actions. For the standalone gateway and its embedded web console, use the [remote build guide](../docs/deployment/local-development.md).

## Configuration

### Port
Default port is 3000. To change, edit `main.js`:
```javascript
const PORT = 3000; // Change to desired port
```

### Database Location
- **Development**: decided by the Go backend, `one-api.db` in its working directory by default
- **Production**: `data/new-api.db` inside Electron's `userData` directory. The app prints the full path at startup. The parent directory is:
  - macOS: `~/Library/Application Support/`
  - Windows: `%APPDATA%`
  - Linux: `~/.config/`
