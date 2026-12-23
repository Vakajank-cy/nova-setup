// Nova Setup: a modern installer for Windows apps. The app's files, name, icon and colours are
// packed into the end of this program (see ./cmd/pack). It installs for the current user without
// administrator rights, adds Start menu and desktop shortcuts, appears in Windows "Installed apps"
// with an uninstaller, and replaces earlier installs made with the old installers.
//
// Command line:  /S (or /VERYSILENT)  quiet install (no window)    /D=<folder>  install folder
//
//	--uninstall [/S]   remove the app (this is what "Uninstall <App>.exe" runs)
package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"novasetup/kit"
)

//go:embed ui.html
var uiHTML string

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")

	pRegisterClassExW     = user32.NewProc("RegisterClassExW")
	pCreateWindowExW      = user32.NewProc("CreateWindowExW")
	pDefWindowProcW       = user32.NewProc("DefWindowProcW")
	pGetMessageW          = user32.NewProc("GetMessageW")
	pTranslateMessage     = user32.NewProc("TranslateMessage")
	pDispatchMessageW     = user32.NewProc("DispatchMessageW")
	pPostQuitMessage      = user32.NewProc("PostQuitMessage")
	pPostMessageW         = user32.NewProc("PostMessageW")
	pShowWindow           = user32.NewProc("ShowWindow")
	pDestroyWindow        = user32.NewProc("DestroyWindow")
	pSetWindowPos         = user32.NewProc("SetWindowPos")
	pGetDpiForWindow      = user32.NewProc("GetDpiForWindow")
	pGetSystemMetrics     = user32.NewProc("GetSystemMetrics")
	pLoadCursorW          = user32.NewProc("LoadCursorW")
	pLoadIconW            = user32.NewProc("LoadIconW")
	pMessageBoxW          = user32.NewProc("MessageBoxW")
	pSetProcessDpiAware   = user32.NewProc("SetProcessDpiAwarenessContext")
	pSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	pGetModuleHandleW     = kernel32.NewProc("GetModuleHandleW")
	pGetUserDefaultUILang = kernel32.NewProc("GetUserDefaultUILanguage")
	pShellExecuteW        = shell32.NewProc("ShellExecuteW")
	pSHBrowseForFolderW   = shell32.NewProc("SHBrowseForFolderW")
	pSHChangeNotify       = shell32.NewProc("SHChangeNotify")
	pShellExecuteExW      = shell32.NewProc("ShellExecuteExW")
	pSHGetPathFromIDListW = shell32.NewProc("SHGetPathFromIDListW")
	pCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
	pDwmSetWindowAttr     = dwmapi.NewProc("DwmSetWindowAttribute")
)

type wndClassEx struct {
	Size, Style                        uint32
	WndProc                            uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	IconSm                             uintptr
}

type msgT struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
}

const wmRun = 0x8000 + 2

var (
	hwnd    uintptr
	web     *edge.Chromium
	lt      bool
	lang    = "en" // "lt", "en" or "ru"
	cfg     kit.Config
	pay     *kit.Payload
	busy    bool
	queueMu sync.Mutex
	queue   []func()
	install string // the folder the app is installed in
	mode    = "install"
	selfExe string
)

func init() { runtime.LockOSThread() }

func u16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

// L picks the text in the setup's language: Lithuanian, Russian or English.
func L(ltText, en string, ru ...string) string {
	if lt {
		return ltText
	}
	if lang == "ru" && len(ru) > 0 {
		return ru[0]
	}
	return en
}

func msgBox(text string, flags uintptr) int {
	r, _, _ := pMessageBoxW.Call(hwnd, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(cfg.Name+" Setup"))), flags)
	return int(r)
}

func onUI(f func()) {
	queueMu.Lock()
	queue = append(queue, f)
	queueMu.Unlock()
	pPostMessageW.Call(hwnd, wmRun, 0, 0)
}

func js(fn string, args ...any) {
	b, _ := json.Marshal(args)
	code := fmt.Sprintf("window.ui && ui.%s.apply(null, %s)", fn, b)
	onUI(func() {
		if web != nil {
			web.Eval(code)
		}
	})
}

func main() {
	r, _, _ := pGetUserDefaultUILang.Call()
	switch r & 0x3ff {
	case 0x27:
		lang = "lt"
	case 0x19, 0x22, 0x23: // Russian, Ukrainian, Belarusian
		lang = "ru"
	}
	if v := os.Getenv("NOVASETUP_LANG"); v == "lt" || v == "en" || v == "ru" {
		lang = v
	}
	lt = lang == "lt"
	selfExe, _ = os.Executable()
	silent := false
	for _, a := range os.Args[1:] {
		la := strings.ToLower(a)
		switch {
		case la == "/s" || la == "--silent" || la == "-s" || la == "/verysilent" || la == "/silent":
			silent = true
		case la == "--uninstall":
			mode = "uninstall"
		case strings.HasPrefix(a, "/D="):
			install = strings.Trim(a[3:], `"`)
		case strings.HasPrefix(la, "--from="):
			install = strings.Trim(a[7:], `"`)
		}
	}

	if mode == "uninstall" {
		uninstallMain(silent)
		return
	}
	var err error
	pay, err = kit.Open(selfExe)
	if err != nil {
		msgBox(L("Šiame diegimo faile nėra programos.", "There is no app inside this setup file.", "В этом установщике нет программы.")+"\n\n"+err.Error(), 0x10)
		os.Exit(1)
	}
	defer pay.Close()
	cfg = pay.Config
	if install == "" {
		install = defaultDir(cfg)
	}
	if silent {
		if err := doInstall(install, true, false, nil); err != nil {
			// a quiet install that failed must not leave the person with a removed app and no word
			msgBox(L(cfg.Name+" nepavyko atnaujinti.", cfg.Name+" could not be updated.")+"\n\n"+err.Error()+"\n\n"+
				L("Atsidarys diegimo langas, pabandyk dar kartą.", "The setup window will open, please try again.", "Откроется окно установки, попробуй ещё раз."), 0x30)
			showWindow(map[string]any{"mode": "install", "dir": install, "existing": exists(filepath.Join(install, cfg.Exe))})
			os.Exit(1)
		}
		return
	}
	showWindow(map[string]any{"mode": "install", "dir": install, "existing": exists(filepath.Join(install, cfg.Exe))})
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// ---------- installing ----------

type step func(text string, frac float64)

func doInstall(dir string, desktop, quiet bool, report step) (err error) {
	if report == nil {
		report = func(string, float64) {}
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || len(dir) < 4 {
		return errors.New(L("Pasirink tikrą aplanką.", "Choose a real folder.", "Выбери настоящую папку."))
	}
	report(L("Uždaroma "+cfg.Name+"…", "Closing "+cfg.Name+"…", "Закрывается "+cfg.Name+"…"), 0.02)
	closeApp(cfg)
	for _, o := range oldInstalls(cfg) {
		report(L("Šalinama sena versija…", "Removing the old version…", "Удаляется старая версия…"), 0.05)
		removeOld(o)
	}
	// clear the old program files (settings live elsewhere and are kept)
	if exists(filepath.Join(dir, cfg.Exe)) || exists(filepath.Join(dir, ".novasetup.json")) {
		report(L("Ruošiamas aplankas…", "Preparing the folder…", "Готовится папка…"), 0.08)
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	copying := L("Kopijuojami failai…", "Copying files…", "Копируются файлы…")
	last := time.Now()
	if err := pay.Extract(dir, func(done, total int64) {
		if time.Since(last) > 60*time.Millisecond || done == total {
			last = time.Now()
			report(copying, 0.1+0.8*float64(done)/math.Max(1, float64(total)))
		}
	}); err != nil {
		return err
	}
	report(L("Kuriamos nuorodos…", "Creating shortcuts…", "Создаются ярлыки…"), 0.93)
	if err := pay.CopyStub(filepath.Join(dir, uninstallerName(cfg))); err != nil {
		return err
	}
	cb, _ := json.Marshal(cfg)
	_ = os.WriteFile(filepath.Join(dir, ".novasetup.json"), cb, 0o644)
	exe := filepath.Join(dir, cfg.Exe)
	_ = shortcut(startMenuLink(cfg), exe, dir, cfg.Description)
	if removeOldLinks(cfg) {
		desktop = true // the app was on the desktop under its old name
	}
	if desktop {
		_ = shortcut(desktopLink(cfg), exe, dir, cfg.Description)
	} else {
		_ = os.Remove(desktopLink(cfg))
	}
	if err := register(cfg, dir); err != nil {
		return err
	}
	registerTypes(cfg, dir)
	report(L("Baigta", "Done", "Готово"), 1)
	return nil
}

// ---------- removing ----------

func uninstallMain(silent bool) {
	if install == "" {
		install = filepath.Dir(selfExe)
	}
	b, err := os.ReadFile(filepath.Join(install, ".novasetup.json"))
	if err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	if cfg.Name == "" {
		msgBox(L("Nerasta, ką pašalinti.", "Nothing to remove was found.", "Не найдено, что удалять."), 0x10)
		return
	}
	// the uninstaller cannot delete itself: run a copy from the temp folder
	if strings.EqualFold(filepath.Dir(selfExe), filepath.Clean(install)) {
		tmp := filepath.Join(os.TempDir(), "NovaSetup-"+cfg.ID, "uninstall.exe")
		_ = os.MkdirAll(filepath.Dir(tmp), 0o755)
		if copyFile(selfExe, tmp) == nil {
			args := []string{"--uninstall", "--from=" + install}
			if silent {
				args = append(args, "/S")
			}
			if _, err := os.StartProcess(tmp, append([]string{tmp}, args...), &os.ProcAttr{Files: []*os.File{nil, nil, nil}}); err == nil {
				return
			}
		}
	}
	if silent {
		_ = doUninstall(false, nil)
		removeLater(selfExe)
		return
	}
	showWindow(map[string]any{"mode": "uninstall", "dir": install, "hasData": len(cfg.DataDirs) > 0})
	removeLater(selfExe)
}

func copyFile(from, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o755)
}

func doUninstall(removeData bool, report step) error {
	if report == nil {
		report = func(string, float64) {}
	}
	report(L("Uždaroma "+cfg.Name+"…", "Closing "+cfg.Name+"…", "Закрывается "+cfg.Name+"…"), 0.1)
	closeApp(cfg)
	report(L("Šalinami failai…", "Removing files…", "Удаляются файлы…"), 0.4)
	_ = os.Remove(startMenuLink(cfg))
	_ = os.Remove(desktopLink(cfg))
	_ = registry.DeleteKey(registry.CURRENT_USER, uninstallKey+`\`+cfg.ID)
	unregisterTypes(cfg)
	var lastErr error
	for i := 0; i < 5; i++ {
		if lastErr = os.RemoveAll(install); lastErr == nil {
			break
		}
		time.Sleep(600 * time.Millisecond)
	}
	if removeData {
		report(L("Šalinami nustatymai…", "Removing settings…", "Удаляются настройки…"), 0.8)
		for _, d := range cfg.DataDirs {
			if p := expand(d); len(p) > 8 && filepath.IsAbs(p) {
				_ = os.RemoveAll(p)
			}
		}
	}
	report(L("Pašalinta", "Removed", "Удалено"), 1)
	return lastErr
}

// ---------- window ----------

func showWindow(state map[string]any) {
	pSetProcessDpiAware.Call(^uintptr(3)) // per-monitor v2
	inst, _, _ := pGetModuleHandleW.Call(0)
	icon, _, _ := pLoadIconW.Call(inst, 1) // the app icon (resource 1, added by winres)
	cursor, _, _ := pLoadCursorW.Call(0, 32512)
	cls := "NovaSetupWindow"
	wc := wndClassEx{WndProc: syscall.NewCallback(wndProc), Instance: inst, Icon: icon, IconSm: icon, Cursor: cursor, ClassName: u16(cls)}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	title := cfg.Name + " " + L("diegimas", "Setup", "установка")
	if mode == "uninstall" {
		title = L("Pašalinti ", "Remove ", "Удалить ") + cfg.Name
	}
	const style = 0x00C00000 | 0x00080000 | 0x00020000 // caption, system menu, minimize box
	hwnd, _, _ = pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(u16(cls))), uintptr(unsafe.Pointer(u16(title))),
		style, 0x80000000, 0x80000000, 760, 500, 0, 0, inst, 0)
	// size for the screen scale, centred
	dpi, _, _ := pGetDpiForWindow.Call(hwnd)
	if dpi == 0 {
		dpi = 96
	}
	w, h := int(780*dpi/96), int(520*dpi/96)
	sw, _, _ := pGetSystemMetrics.Call(0)
	sh, _, _ := pGetSystemMetrics.Call(1)
	pSetWindowPos.Call(hwnd, 0, uintptr((int(sw)-w)/2), uintptr((int(sh)-h)/2), uintptr(w), uintptr(h), 0x0004)
	dark := uint32(1)
	pDwmSetWindowAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4) // dark title bar
	corner := uint32(2)
	pDwmSetWindowAttr.Call(hwnd, 33, uintptr(unsafe.Pointer(&corner)), 4) // rounded corners (Windows 11)
	capColor := uint32(0x00140f0e)                                        // title bar colour (BGR) like the page
	pDwmSetWindowAttr.Call(hwnd, 35, uintptr(unsafe.Pointer(&capColor)), 4)

	web = edge.NewChromium()
	web.DataPath = filepath.Join(os.TempDir(), "NovaSetup-WebView2")
	web.MessageCallback = onMessage
	if !web.Embed(hwnd) {
		web = nil
		fallback(state)
		return
	}
	web.SetBackgroundColour(14, 15, 20, 255)
	if s, err := web.GetSettings(); err == nil && s != nil {
		_ = s.PutAreDevToolsEnabled(false)
		_ = s.PutAreDefaultContextMenusEnabled(false)
		_ = s.PutIsZoomControlEnabled(false)
		_ = s.PutIsStatusBarEnabled(false)
	}
	boot, _ := json.Marshal(map[string]any{"cfg": cfg, "lang": lang, "state": state})
	page := strings.Replace(uiHTML, "/*BOOT*/null", string(boot), 1)
	web.NavigateToString(page)
	fit()
	pShowWindow.Call(hwnd, 5)
	pSetForegroundWindow.Call(hwnd)
	loop()
}

// fallback: no WebView2 on this PC – ask with plain Windows boxes
func fallback(state map[string]any) {
	if mode == "uninstall" {
		if msgBox(L("Pašalinti ", "Remove ", "Удалить ")+cfg.Name+"?", 0x24) == 6 {
			if err := doUninstall(false, nil); err != nil {
				msgBox(err.Error(), 0x10)
			} else {
				msgBox(cfg.Name+L(" pašalinta.", " was removed.", " удалена."), 0x40)
			}
		}
		os.Exit(0)
	}
	q := fmt.Sprintf(L("Įdiegti %s %s į\n%s ?", "Install %s %s to\n%s ?", "Установить %s %s в\n%s ?"), cfg.Name, cfg.Version, install)
	if msgBox(q, 0x24) != 6 {
		os.Exit(0)
	}
	if err := doInstall(install, true, true, nil); err != nil {
		msgBox(L("Nepavyko įdiegti: ", "Install failed: ", "Не удалось установить: ")+err.Error(), 0x10)
		os.Exit(1)
	}
	launch(filepath.Join(install, cfg.Exe))
	os.Exit(0)
}

func loop() {
	var m msgT
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func fit() {
	if web == nil || web.GetController() == nil {
		return
	}
	if dpi, _, _ := pGetDpiForWindow.Call(hwnd); dpi > 0 {
		if c3 := web.GetController().GetICoreWebView2Controller3(); c3 != nil {
			c3.Vtbl.PutRasterizationScale.Call(uintptr(unsafe.Pointer(c3)), uintptr(math.Float64bits(float64(dpi)/96)))
		}
	}
	web.Resize()
	web.Show()
	web.NotifyParentWindowPositionChanged()
}

func wndProc(h uintptr, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case 0x0005, 0x02E0: // WM_SIZE, WM_DPICHANGED
		fit()
	case 0x0003: // WM_MOVE
		if web != nil {
			web.NotifyParentWindowPositionChanged()
		}
	case 0x0010: // WM_CLOSE
		if busy {
			return 0 // don't stop in the middle of copying
		}
		pDestroyWindow.Call(h)
		return 0
	case 0x0002: // WM_DESTROY
		pPostQuitMessage.Call(0)
		return 0
	case wmRun:
		queueMu.Lock()
		q := queue
		queue = nil
		queueMu.Unlock()
		for _, f := range q {
			f()
		}
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(h, uintptr(msg), wp, lp)
	return r
}

type uiMsg struct {
	Cmd      string `json:"cmd"`
	Dir      string `json:"dir"`
	Desktop  bool   `json:"desktop"`
	Launch   bool   `json:"launch"`
	KeepData bool   `json:"keepData"`
}

func onMessage(raw string, _ *edge.ICoreWebView2, _ *edge.ICoreWebView2WebMessageReceivedEventArgs) {
	var m uiMsg
	if json.Unmarshal([]byte(raw), &m) != nil {
		return
	}
	switch m.Cmd {
	case "browse":
		onUI(func() {
			if d := pickFolder(hwnd, L("Kur įdiegti "+cfg.Name+"?", "Where to install "+cfg.Name+"?", "Куда установить "+cfg.Name+"?")); d != "" {
				if !strings.EqualFold(filepath.Base(d), cfg.Name) {
					d = filepath.Join(d, cfg.Name)
				}
				js("setDir", d)
			}
		})
	case "install":
		if busy {
			return
		}
		busy = true
		install = m.Dir
		go func() {
			err := doInstall(m.Dir, m.Desktop, false, func(t string, f float64) { js("progress", t, f) })
			busy = false
			if err != nil {
				js("failed", err.Error())
				return
			}
			js("done")
			if m.Launch {
				launch(filepath.Join(install, cfg.Exe))
			}
		}()
	case "uninstall":
		if busy {
			return
		}
		busy = true
		go func() {
			err := doUninstall(!m.KeepData, func(t string, f float64) { js("progress", t, f) })
			busy = false
			if err != nil {
				js("failed", err.Error())
				return
			}
			js("done")
		}()
	case "open":
		launch(filepath.Join(install, cfg.Exe))
		onUI(func() { pDestroyWindow.Call(hwnd) })
	case "url":
		if strings.HasPrefix(cfg.URL, "https://") {
			pShellExecuteW.Call(0, uintptr(unsafe.Pointer(u16("open"))), uintptr(unsafe.Pointer(u16(cfg.URL))), 0, 0, 1)
		}
	case "close":
		onUI(func() { pDestroyWindow.Call(hwnd) })
	}
}
