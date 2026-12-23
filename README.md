# Nova Setup

**Nova Setup** is a modern installer for Windows apps. It replaces the old grey "Next → Next → Finish" wizard with one dark, animated window that uses the app's own icon and colours.

- **Install:** one window shows the app's icon, name, version and a short description, with an **Install** button. Under it you can choose the folder, a desktop shortcut and whether to open the app when done.
- **Progress:** a ring around the icon fills up while the files are copied.
- **Done:** a ✓ and an **Open** button.
- **Uninstall:** the same style, with an option to also delete the app's settings.
- **Language:** Lithuanian, English or Russian, following the Windows language.

What it does on the computer:

- Installs **for the current user** in `%LOCALAPPDATA%\Programs\<App>`, so no administrator rights are needed.
- Adds a **Start menu** shortcut and, if you want, a **desktop** shortcut.
- Appears in **Settings → Apps → Installed apps** with its version, publisher, size and an uninstaller.
- Updates in place, and replaces installs made earlier with other installers (NSIS, Inno Setup). Your settings are kept. When an app gets a new name (`old-names`), the shortcuts with the old name are replaced.
- Works quietly from the command line: `App-Setup.exe /S` installs, and `/D=<folder>` chooses the folder. `"Uninstall App.exe" --uninstall /S` removes the app.
- Uses Microsoft Edge WebView2, which comes with Windows 10 and 11. If WebView2 is missing, it falls back to plain Windows message boxes.

## Use it in GitHub Actions

Build your app into a folder first (for example `dist/win-unpacked` from electron-builder `--dir`), then add this step:

```yaml
- uses: Vakajank-cy/nova-setup@main
  with:
    name: Recall
    version: ${{ inputs.tag }}
    dir: dist/win-unpacked
    exe: Recall.exe
    out: Recall-Setup-1.0.2.exe
    icon: assets/icon.png
    id: com.vakajank.recall
    accent: "#7c5cff"
    accent2: "#ff4f8b"
    description: Study helper with flashcards from your notes.
    description-lt: Mokymosi pagalbininkas su kortelėmis iš konspekto.
    url: https://github.com/Vakajank-cy/recall
    data: "%APPDATA%\\Recall"
```

The step must run on a Windows runner (`runs-on: windows-latest`). For all the options, see [action.yml](action.yml).

## Use it by hand

```
go run ./cmd/winres -icon icon.png -name "Recall Setup" -version 1.0.2 -out cmd/setup/rsrc_windows_amd64.syso
GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui" -o stub.exe ./cmd/setup
go run ./cmd/pack -stub stub.exe -dir path/to/app -name Recall -version 1.0.2 -exe Recall.exe -icon icon.png -out Recall-Setup-1.0.2.exe
```

## Signing

Windows warns about unsigned programs ("Windows protected your PC", "Unknown publisher"). The `sign` action signs installers with [SignPath](https://signpath.io). It only runs once you have set up a SignPath project:

```yaml
- uses: Vakajank-cy/nova-setup/sign@main
  if: vars.SIGNPATH_ORGANIZATION_ID != ''
  with:
    files: dist/*.exe
    api-token: ${{ secrets.SIGNPATH_API_TOKEN }}
    organization-id: ${{ vars.SIGNPATH_ORGANIZATION_ID }}
    project-slug: ${{ vars.SIGNPATH_PROJECT_SLUG }}
```

## How it works

An installer is the setup program, followed by the app's files as a zip, then the settings (name, colours, icon) and a small footer. A code signature added later (Authenticode) goes after all of that, and the installer still finds its files. Signing covers the app files too, so nobody can change them without breaking the signature.

| Folder | What it is |
|---|---|
| `cmd/setup` | The installer window (Go + WebView2) |
| `cmd/pack` | Builds an installer from a folder |
| `cmd/winres` | Adds the icon, manifest and version details to the `.exe` |
| `kit` | The file format and unpacking, with tests |

## License

[MIT](LICENSE) © 2026 Vakaris Jonas Jankauskas
